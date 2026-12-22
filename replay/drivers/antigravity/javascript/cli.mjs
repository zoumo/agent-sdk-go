#!/usr/bin/env node

import { existsSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';
import { contentAndFormProfiles, runContentAndForms } from './content-and-forms.mjs';
import { applicationMCP, fixtureCall, mcpProfiles, runApplicationMCP } from './mcp.mjs';
import { admissionMCP, runAdmissionMCP } from './admission-mcp.mjs';
import { fileApprovalCases, runFileApproval } from './file-approvals.mjs';
import { runHeldFileApproval } from './held-file-approval.mjs';
import { Peer } from './peer.mjs';
import { workflowCases } from './workflow-cases.mjs';
import { modelConfigCase, modelConfigOptions, runModelConfig } from './model-config.mjs';

const sdk = { package: 'agent-client-protocol', version: '1.35.0', revision: '6b84c6da9430a1e4aba9c87c0b45f8b43a6aea9a' };
const profiles = {
    ...contentAndFormProfiles,
    ...mcpProfiles,
    ...fileApprovalCases,
    'SDK-CASE-001': 'continuation',
    'SDK-CASE-011': 'approval',
    'SDK-CASE-010': 'approval',
    'SDK-CASE-012': 'deferred-approval',
    'SDK-CASE-013': 'questions',
    'SDK-CASE-030': 'interrupt',
    'SDK-CASE-040': 'mcp-tool-approval',
    'SDK-CASE-043': 'main-history-read',
    'SDK-CASE-044': 'ordinary-resume',
    'SDK-CASE-045': 'additional-system-prompt',
    'SDK-CASE-046': 'mcp-stdio',
    'SDK-CASE-047': 'mcp-streamable-http',
};

const resumeEffort = 'medium';
const officialLoginAuthMode = 'official-login';
const officialLoginModel = 'gemini-helium';

const probePromptCounts = {
    continuation: 3,
    'main-history-read': 2,
    'ordinary-resume': 2,
    'additional-system-prompt': 2,
};

function read(path) {
    return JSON.parse(readFileSync(path, 'utf8'));
}

function check(condition, description) {
    if (!condition) throw new Error(description);
}

function validateAuthMode(request, plan) {
    if (!Object.hasOwn(plan, 'authMode')) return;
    check(plan.authMode === officialLoginAuthMode, 'unsupported Antigravity authMode');
    check(request.case === 'SDK-CASE-044', 'Antigravity official login is only supported for SDK-CASE-044');
    check(plan.model === officialLoginModel, 'Antigravity official login requires model gemini-helium');
}

function validate(request, plan, runtime) {
    check(runtime.schemaVersion === 1 && typeof runtime.replay === 'boolean', 'unsupported runtime schema');
    for (const field of ['root', 'workspace', 'home', 'config', 'raw', 'tmp', 'output']) {
        check(typeof runtime[field] === 'string' && isAbsolute(runtime[field]), 'invalid runtime ' + field);
    }
    check(!runtime.replay || runtime.recordedWorkspace === '/replay/workspace', 'invalid recorded workspace');
    const workflow = workflowCases[request.case];
    const configCase = modelConfigCase(request.case);
    const profile = workflow?.profile ?? configCase?.profile ?? profiles[request.case];
    check(profile && profile === plan.driverProfile && plan.provider === 'antigravity'
        && plan.caseId === request.case && plan.scenario?.caseId === request.case
        && plan.scenario.mode === 'live-selected-path', 'unsupported or mismatched Antigravity case');
    const normalPromptCount = request.case === 'SDK-CASE-039' ? 2 : (probePromptCounts[profile] ?? (profile === 'interrupt' ? 2 : 1));
    const promptCount = workflow?.promptCount ?? configCase?.expected.length ?? normalPromptCount;
    check(Array.isArray(plan.prompts) && plan.prompts.length === promptCount
        && plan.prompts.every(prompt => typeof prompt === 'string' && prompt !== ''), 'invalid Antigravity prompts');
    check(typeof plan.model === 'string' && plan.model !== '', 'prepare with a native Antigravity --model');
    validateAuthMode(request, plan);
    if (configCase) modelConfigOptions(plan, configCase);
    if (request.case === 'SDK-CASE-044' && runtime.replay && Object.hasOwn(plan, 'reasoningEffort')) {
        check(plan.reasoningEffort === resumeEffort, 'unsupported Antigravity 044 recorded effort');
    }
    const needsProbe = Object.hasOwn(probePromptCounts, profile) || plan.childHistoryConnection === 'probe';
    for (const peer of [runtime.peer, ...(needsProbe ? [runtime.peer?.probe] : [])]) {
        check(typeof peer?.command === 'string' && isAbsolute(peer.command) && Array.isArray(peer.args ?? [])
            && (peer.args ?? []).every(arg => typeof arg === 'string'), 'invalid Antigravity peer');
    }
}

async function withPeer(runtime, command, capabilities, run, authMode) {
    const peer = new Peer(command, runtime.workspace);
    try {
        const hello = await peer.request('initialize', { protocolVersion: 1, ...(capabilities && { clientCapabilities: capabilities }) });
        check(hello.protocolVersion === 1, 'unsupported peer ACP version');
        if (authMode !== officialLoginAuthMode) {
            check(hello.authMethods?.some(method => method.id === 'gemini-api-key'), 'Gemini API key authentication is unavailable');
            await peer.request('authenticate', { methodId: 'gemini-api-key' });
        }
        return await run(peer, hello);
    } finally {
        await peer.close();
    }
}

async function withSession(runtime, command, model, resume, run, { mcpServers = [], systemPrompt, beforeOpen, authMode } = {}) {
    const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    return withPeer(runtime, command, { elicitation: { form: {} } }, async (peer, hello) => {
        // Recording binds the workspace to the active execution as the peer starts.
        beforeOpen?.();
        const metadata = systemPrompt ? { _meta: { antigravity: { systemPrompt: { append: systemPrompt } } } } : {};
        const attached = await peer.request(resume ? 'session/resume' : 'session/new',
            { cwd, mcpServers, ...(resume ? { sessionId: resume } : {}), ...metadata });
        const id = attached.sessionId ?? resume;
        check(typeof id === 'string' && id !== '' && (!resume || id === resume), 'wrong ACP session identity');
        await peer.request('session/set_mode', { sessionId: id, modeId: 'default' });
        if (model) {
            const configured = await peer.request('session/set_config_option', { sessionId: id, configId: 'model', value: model });
            check(configured.configOptions?.some(option => option.id === 'model' && option.currentValue === model), 'peer did not select the requested model');
        }
        return await run(peer, id, attached, hello);
    }, authMode);
}

async function readMainHistory(runtime, sessionId, prompts, replies, authMode) {
    return withPeer(runtime, runtime.peer.probe, undefined, async (peer, hello) => {
        check((hello.agentCapabilities?.loadSession ?? hello.agentCapabilities?.load_session) === true,
            'peer did not advertise session/load');
        const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
        const updates = (await peer.load(sessionId, cwd))
            .filter(update => ['user_message_chunk', 'agent_message_chunk'].includes(update.sessionUpdate));
        const messages = [];
        for (const { sessionUpdate, content } of updates) {
            check(content?.type === 'text' && typeof content.text === 'string', 'unexpected main history content');
            const role = sessionUpdate === 'user_message_chunk' ? 'user' : 'assistant';
            const previous = messages.at(-1);
            if (previous?.role === role) previous.text += content.text;
            else messages.push({ role, text: content.text });
        }
        check(messages.length === prompts.length * 2, 'incomplete or out-of-order main history');
        prompts.forEach((prompt, index) => {
            const [user, assistant] = messages.slice(index * 2, index * 2 + 2);
            check(user.role === 'user' && user.text === prompt
                && assistant.role === 'assistant' && assistant.text.trim() === replies[index],
                'saved main history differs at turn ' + (index + 1));
        });
        return { sessionId, messages, probeSubmittedInput: false };
    }, authMode);
}

const childMCPMarker = 'MCP_CHILD_APPROVAL_MARKER';
const childToolIdentity = /^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}):([^:]+)$/;

async function childMCPApproval(peer, sessionId, prompt) {
    const validatePermission = tool => {
        const identity = childToolIdentity.exec(tool?.toolCallId);
        check(fixtureCall(tool, 'read_marker', {}) && identity && identity[1] !== sessionId,
            'permission request has no child MCP tool identity');
    };
    const turn = await peer.prompt(sessionId, prompt, { decision: 'allow_once', validatePermission });
    check(turn.stopReason === 'end_turn' && turn.permission, 'child MCP approval did not complete');
    const { requestId, toolCall, optionId } = turn.permission;
    const [, childSessionId, childToolCallId] = childToolIdentity.exec(toolCall.toolCallId);
    const spawn = [...turn.tools.values()].filter(tool => tool.name === 'invoke_subagent' && tool.status === 'completed');
    check(spawn.length === 1, 'expected one native child invocation');
    const complete = turn.tools.get(toolCall.toolCallId);
    check(complete?.status === 'completed' && complete.rawOutput === childMCPMarker, 'approved child MCP result missing');

    return { turn, proof: { requestId, optionId, childSessionId, childToolCallId, toolCallId: toolCall.toolCallId,
        parentToolCallId: spawn[0].toolCallId, result: childMCPMarker } };
}

async function checkChildHistory(peer, sessionId, cwd, { childSessionId, childToolCallId }) {
    const child = await peer.load(childSessionId, cwd);
    const nativeCall = child.find(update => update.toolCallId === childToolCallId);
    check(fixtureCall(nativeCall, 'read_marker', {}) && nativeCall.status === 'completed' && nativeCall.rawOutput === childMCPMarker,
        'saved child session does not confirm the native tool identity and result');
    check(child.some(update => update.name === 'send_message' && update.status === 'completed'
        && update.rawInput?.Recipient === sessionId),
        'saved child session does not confirm delivery to the root');
}

async function flow(plan, runtime, report) {
    const { authMode } = plan;
    const configCase = modelConfigCase(plan.caseId);
    if (configCase) {
        return withSession(runtime, runtime.peer, '', '', (peer, id, attached) =>
            runModelConfig(plan, configCase, report, peer, id, attached), { authMode });
    }
    const [first, followup, resumed] = plan.prompts;
    const fixture = mcpProfiles[plan.caseId]
        ? applicationMCP(runtime, runtime.replay ? runtime.recordedWorkspace : runtime.workspace) : undefined;
    const expect = (turn, reason, text) => {
        check(turn.stopReason === reason, 'unexpected prompt stop reason');
        const actual = turn.text.trim();
        const readyAck = plan.caseId === 'SDK-CASE-044' && text === 'Ready';
        const continuationAck = (plan.caseId === 'SDK-CASE-001' || readyAck) && actual === `${text}.`;
        check(text === undefined || actual === text || continuationAck, 'unexpected assistant text');
        report.turns.push({ stopReason: turn.stopReason, text: turn.text });
    };
    const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    if (plan.caseId === 'SDK-CASE-046' || plan.caseId === 'SDK-CASE-047') {
        const transport = plan.caseId === 'SDK-CASE-046' ? 'stdio' : 'http';
        const tokenFixture = await admissionMCP(runtime, cwd, transport);
        try {
            report.sessionId = await withSession(runtime, runtime.peer, plan.model, '', async (peer, id) => {
                await runAdmissionMCP(peer, id, first, runtime.replay, tokenFixture, report, expect);
                return id;
            }, { mcpServers: [tokenFixture.server], beforeOpen: tokenFixture.install, authMode });
        } finally {
            await tokenFixture.close?.();
        }
        return;
    }
    const instructions = plan.scenario.parameters?.additionalSystemPrompt;
    if (plan.caseId === 'SDK-CASE-045') {
        check(typeof instructions?.open === 'string' && instructions.open &&
            typeof instructions.resume === 'string' && instructions.resume && instructions.open !== instructions.resume,
            'expected distinct Open and Resume instructions');
        check(!first.includes('CEDAR_OPEN_045') && !followup.includes('CEDAR_OPEN_045')
            && !followup.includes('WILLOW_RESUME_045'), 'prompt discloses a system instruction marker');
    }
    const servers = plan.caseId === 'SDK-CASE-040'
        ? [{ name: 'fixture', command: 'node', args: [join(cwd, 'approval-fixture.mjs')], env: [] }]
        : [];
    const sessionId = await withSession(runtime, runtime.peer, plan.model, '', async (peer, id, _attached, hello) => {
        if (Object.hasOwn(contentAndFormProfiles, plan.caseId)) {
            await runContentAndForms(peer, id, plan, report, hello);
            return id;
        }
        const workflow = workflowCases[plan.caseId];
        if (workflow) {
            await workflow.run({ peer, id, plan, runtime, report, expect, check });
            return id;
        }
        if (Object.hasOwn(fileApprovalCases, plan.caseId)) {
            await runFileApproval(plan.caseId, peer, id, first, runtime, report);
            return id;
        }
        switch (plan.caseId) {
        case 'SDK-CASE-007':
        case 'SDK-CASE-039':
            await runApplicationMCP(peer, id, plan, runtime, fixture, report, expect);
            break;
        case 'SDK-CASE-043':
            expect(await peer.prompt(id, first), 'end_turn', 'quartz');
            expect(await peer.prompt(id, followup), 'end_turn', 'indigo');
            break;
        case 'SDK-CASE-044':
            expect(await peer.prompt(id, first), 'end_turn', 'Ready');
            break;
        case 'SDK-CASE-045':
            expect(await peer.prompt(id, first), 'end_turn', 'CEDAR_OPEN_045');
            report.openInstruction = { sessionId: id, instruction: instructions.open, turn: 0 };
            break;
        case 'SDK-CASE-001':
            expect(await peer.prompt(id, first), 'end_turn', 'Ready');
            expect(await peer.prompt(id, followup), 'end_turn', 'Done');
            break;
        case 'SDK-CASE-011':
        case 'SDK-CASE-010': {
            const allow = plan.caseId === 'SDK-CASE-010';
            const decision = allow ? 'allow_once' : 'reject_once';
            const marker = plan.scenario.parameters?.markerContent;
            const target = allow ? 'approved.txt' : 'denied.txt';
            const expectedCommand = "printf 'ACP_CMD_%s' 'APPROVED_06'";
            const turn = await peer.prompt(id, first, {
                decision,
                checkPermission(tool) {
                    const command = (tool.rawInput ?? tool.args)?.CommandLine;
                    check(tool.kind === 'execute' && tool.name === 'run_command' && tool.toolCallId
                        && (marker ? command === expectedCommand : command?.includes(target)),
                    'permission request does not identify the expected command');
                },
            });
            expect(turn, 'end_turn', allow ? (marker ?? 'APPROVED') : undefined);
            check(turn.answered && turn.permission && turn.tools.size === 1, 'permission request or tool result missing');
            const { requestId, optionId, toolCall } = turn.permission;
            const tool = turn.tools.get(toolCall.toolCallId);
            check(tool?.name === 'run_command' && tool.kind === 'execute', 'unmatched command result');
            if (allow) {
                check(tool.status === 'completed' && tool.rawOutput?.exit_code === 0,
                    'approved command did not exit successfully');
                check(!marker || (!first.includes(marker) && tool.rawOutput.output?.includes(marker)),
                    'approved command result did not contain the undisclosed marker');
            } else {
                check(['declined', 'failed'].includes(tool.status) && typeof tool.rawOutput === 'string'
                    && tool.rawOutput.includes('user denied permission to run command'),
                'command result did not confirm user denial');
            }
            if (!runtime.replay && !marker) {
                const file = join(runtime.workspace, target);
                check(allow ? readFileSync(file, 'utf8') === 'SYNTHETIC_APPROVED' : !existsSync(file), 'permission decision did not take effect');
            }
            report.commandApproval = { requestId, optionId, decision, sessionId: id, toolCallId: toolCall.toolCallId,
                command: (toolCall.rawInput ?? toolCall.args).CommandLine, cwd, status: tool.status, result: tool.rawOutput };
            break;
        }
        case 'SDK-CASE-012':
            await runHeldFileApproval(peer, id, first, runtime, report);
            break;
        case 'SDK-CASE-013': {
            const turn = await peer.prompt(id, first, { answer: 'Green' });
            expect(turn, 'end_turn', 'Green');
            check(turn.answered, 'form request missing');
            report.formAnswer = 'Green';
            break;
        }
        case 'SDK-CASE-040': {
            const { turn, proof } = await childMCPApproval(peer, id, first);
            if (plan.childHistoryConnection !== 'probe') {
                await checkChildHistory(peer, id, cwd, proof);
            }
            expect(turn, 'end_turn');
            report.childMCPApproval = proof;
            break;
        }
        case 'SDK-CASE-030': {
            const turn = await peer.prompt(id, first, { cancel: true });
            expect(turn, 'cancelled');
            check(turn.cancelled && turn.text !== '' && !turn.text.includes('20.'), 'prompt was not cancelled before completion');
            report.interrupt = { progress: turn.text, stopReason: turn.stopReason, turn: 0 };
            expect(await peer.prompt(id, followup), 'end_turn', 'AFTER_CANCEL_OK');
            break;
        }
        }
        return id;
    }, { mcpServers: fixture ? [fixture.server] : servers, systemPrompt: instructions?.open, beforeOpen: fixture?.install, authMode });
    report.sessionId = sessionId;
    if (plan.caseId === 'SDK-CASE-040' && plan.childHistoryConnection === 'probe') {
        await withPeer(runtime, runtime.peer.probe, undefined, async (peer, hello) => {
            check((hello.agentCapabilities?.loadSession ?? hello.agentCapabilities?.load_session) === true,
                'peer did not advertise session/load');
            await checkChildHistory(peer, sessionId, cwd, report.childMCPApproval);
        }, authMode);
    } else if (plan.driverProfile === 'continuation') {
        await withSession(runtime, runtime.peer.probe, plan.model, sessionId, async (peer, id) => {
            const turn = await peer.prompt(id, resumed);
            check(turn.text.trim().split(/\s+/).at(-1) === 'ACP-REPLAY-ORCHID', 'resumed prompt did not retain the label');
            expect(turn, 'end_turn');
        }, { authMode });
        report.resumedSessionId = sessionId;
    } else if (plan.caseId === 'SDK-CASE-043') {
        report.mainHistory = await readMainHistory(runtime, sessionId, plan.prompts, ['quartz', 'indigo'], authMode);
    } else if (plan.caseId === 'SDK-CASE-044' || plan.caseId === 'SDK-CASE-045') {
        const expected = plan.caseId === 'SDK-CASE-044' ? 'marble-river-617' : 'WILLOW_RESUME_045';
        check(!followup.includes(expected), 'resume prompt discloses the expected marker');
        await withSession(runtime, runtime.peer.probe, plan.model, sessionId, async (peer, id) => {
            if (plan.caseId === 'SDK-CASE-044' && (!runtime.replay || plan.reasoningEffort === resumeEffort)) {
                const configured = await peer.request('session/set_config_option',
                    { sessionId: id, configId: 'thought_level', value: resumeEffort });
                const readback = configId => configured.configOptions?.find(option => option.id === configId)?.currentValue;
                check(readback('model') === plan.model && readback('thought_level') === resumeEffort,
                    'Antigravity resume effort receipt does not match the requested model and effort');
                report.resumedConfiguration = { sessionId: id, model: readback('model'), effort: readback('thought_level') };
            }
            expect(await peer.prompt(id, followup), 'end_turn', expected);
            report.resumedSessionId = id;
            if (instructions) report.resumeInstruction = { sessionId: id, instruction: instructions.resume, turn: 1 };
        }, { systemPrompt: instructions?.resume, authMode });
    }
}

async function main(requestPath) {
    const request = read(requestPath);
    check(typeof request.materials === 'string' && isAbsolute(request.materials)
        && typeof request.runtime === 'string' && isAbsolute(request.runtime), 'invalid request paths');
    const plan = read(join(request.materials, 'case.json'));
    const runtime = read(request.runtime);
    validate(request, plan, runtime);
    const report = { provider: plan.provider, caseId: request.case, storyId: plan.storyId, officialSDK: sdk, turns: [], gaps: [] };
    let status = 'passed';
    let message = '';
    try {
        await flow(plan, runtime, report);
    } catch (error) {
        status = 'failed';
        message = error.message;
        report.gaps.push(message);
    }
    Object.assign(report, { status, branchStatus: status, captureStatus: status === 'passed' ? 'complete' : 'failed' });
    const write = (name, value) => writeFileSync(join(runtime.output, name), JSON.stringify(value, null, 2) + '\n', { flag: 'wx', mode: 0o600 });
    write(runtime.replay ? 'replay-report.json' : 'report.json', report);
    write('result.json.tmp', { status, message, sdk });
    renameSync(join(runtime.output, 'result.json.tmp'), join(runtime.output, 'result.json'));
}

try {
    check(process.argv.length === 4 && process.argv[2] === '--request', 'usage: agent-sdk-testify-antigravity --request FILE');
    await main(process.argv[3]);
} catch (error) {
    process.stderr.write(error.message + '\n');
    process.exitCode = 2;
}
