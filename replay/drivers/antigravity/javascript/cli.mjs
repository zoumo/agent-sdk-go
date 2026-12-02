#!/usr/bin/env node

import { existsSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';
import { contentAndFormProfiles, runContentAndForms } from './content-and-forms.mjs';
import { applicationMCP, mcpProfiles, runApplicationMCP } from './mcp.mjs';
import { Peer } from './peer.mjs';
import { workflowCases } from './workflow-cases.mjs';
import { modelConfigCase, modelConfigOptions, runModelConfig } from './model-config.mjs';

const sdk = { package: 'agent-client-protocol', version: '1.35.0', revision: '6b84c6da9430a1e4aba9c87c0b45f8b43a6aea9a' };
const profiles = {
    ...contentAndFormProfiles,
    ...mcpProfiles,
    'SDK-CASE-001': 'continuation',
    'SDK-CASE-011': 'approval',
    'SDK-CASE-010': 'approval',
    'SDK-CASE-013': 'questions',
    'SDK-CASE-030': 'interrupt',
};

function read(path) {
    return JSON.parse(readFileSync(path, 'utf8'));
}

function check(condition, description) {
    if (!condition) throw new Error(description);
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
    const promptCount = workflow?.promptCount ?? configCase?.expected.length ?? ({ continuation: 3, interrupt: 2, 'mcp-tool-approval': 2 }[profile] ?? 1);
    check(Array.isArray(plan.prompts) && plan.prompts.length === promptCount
        && plan.prompts.every(prompt => typeof prompt === 'string' && prompt !== ''), 'invalid Antigravity prompts');
    check(typeof plan.model === 'string' && plan.model !== '', 'prepare with a native Antigravity --model');
    if (configCase) modelConfigOptions(plan, configCase);
    for (const peer of [runtime.peer, ...(profile === 'continuation' ? [runtime.peer?.probe] : [])]) {
        check(typeof peer?.command === 'string' && isAbsolute(peer.command) && Array.isArray(peer.args ?? [])
            && (peer.args ?? []).every(arg => typeof arg === 'string'), 'invalid Antigravity peer');
    }
}

async function withSession(runtime, command, model, resume, run, fixture) {
    const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    const peer = new Peer(command, runtime.workspace);
    try {
        const hello = await peer.request('initialize', { protocolVersion: 1, clientCapabilities: { elicitation: { form: {} } } });
        check(hello.protocolVersion === 1, 'unsupported peer ACP version');
        check(hello.authMethods?.some(method => method.id === 'gemini-api-key'), 'Gemini API key authentication is unavailable');
        await peer.request('authenticate', { methodId: 'gemini-api-key' });
        fixture?.install();
        const attached = await peer.request(resume ? 'session/resume' : 'session/new',
            { cwd, mcpServers: fixture ? [fixture.server] : [], ...(resume ? { sessionId: resume } : {}) });
        const id = attached.sessionId || resume;
        check(typeof id === 'string' && id !== '' && (!resume || id === resume), 'wrong ACP session identity');
        await peer.request('session/set_mode', { sessionId: id, modeId: 'default' });
        if (model) {
            const configured = await peer.request('session/set_config_option', { sessionId: id, configId: 'model', value: model });
            check(configured.configOptions?.some(option => option.id === 'model' && option.currentValue === model), 'peer did not select the requested model');
        }
        return await run(peer, id, attached);
    } finally {
        await peer.close();
    }
}

async function flow(plan, runtime, report) {
    const configCase = modelConfigCase(plan.caseId);
    if (configCase) {
        return withSession(runtime, runtime.peer, '', '', (peer, id, attached) =>
            runModelConfig(plan, configCase, report, peer, id, attached));
    }
    const [first, followup, resumed] = plan.prompts;
    const fixture = mcpProfiles[plan.caseId]
        ? applicationMCP(runtime, runtime.replay ? runtime.recordedWorkspace : runtime.workspace) : undefined;
    const expect = (turn, reason, text) => {
        check(turn.stopReason === reason, 'unexpected prompt stop reason');
        const actual = turn.text.trim();
        const continuationAck = plan.caseId === 'SDK-CASE-001' && actual === `${text}.`;
        check(text === undefined || actual === text || continuationAck, 'unexpected assistant text');
        report.turns.push({ stopReason: turn.stopReason, text: turn.text });
    };
    const sessionId = await withSession(runtime, runtime.peer, plan.model, '', async (peer, id) => {
        if (Object.hasOwn(contentAndFormProfiles, plan.caseId)) {
            await runContentAndForms(peer, id, plan, report);
            return id;
        }
        const workflow = workflowCases[plan.caseId];
        if (workflow) {
            await workflow.run({ peer, id, plan, runtime, report, expect, check });
            return id;
        }
        switch (plan.caseId) {
        case 'SDK-CASE-007':
        case 'SDK-CASE-039':
            await runApplicationMCP(peer, id, plan, runtime, fixture, report, expect);
            break;
        case 'SDK-CASE-001':
            expect(await peer.prompt(id, first), 'end_turn', 'Ready');
            expect(await peer.prompt(id, followup), 'end_turn', 'Done');
            break;
        case 'SDK-CASE-011':
        case 'SDK-CASE-010': {
            const allow = plan.caseId === 'SDK-CASE-010';
            const decision = allow ? 'allow_once' : 'reject_once';
            const turn = await peer.prompt(id, first, { decision });
            expect(turn, 'end_turn', allow ? 'APPROVED' : undefined);
            check(turn.answered && turn.tools.size === 1, 'permission request or tool result missing');
            const [tool] = turn.tools.values();
            check(allow ? tool.status === 'completed' : ['declined', 'failed'].includes(tool.status), 'wrong terminal permission tool status');
            if (!runtime.replay) {
                const marker = join(runtime.workspace, allow ? 'approved.txt' : 'denied.txt');
                check(allow ? readFileSync(marker, 'utf8') === 'SYNTHETIC_APPROVED' : !existsSync(marker), 'permission decision did not take effect');
            }
            report.decision = decision;
            report.toolStatuses = [...turn.tools.values()].map(tool => tool.status);
            break;
        }
        case 'SDK-CASE-013': {
            const turn = await peer.prompt(id, first, { answer: 'Green' });
            expect(turn, 'end_turn', 'Green');
            check(turn.answered, 'form request missing');
            report.formAnswer = 'Green';
            break;
        }
        case 'SDK-CASE-030': {
            const turn = await peer.prompt(id, first, { cancel: true });
            expect(turn, 'cancelled');
            check(turn.cancelled && turn.text !== '' && !turn.text.includes('20.'), 'prompt was not cancelled before completion');
            expect(await peer.prompt(id, followup), 'end_turn', 'AFTER_CANCEL_OK');
            break;
        }
        }
        return id;
    }, fixture);
    report.sessionId = sessionId;
    if (plan.driverProfile === 'continuation') {
        await withSession(runtime, runtime.peer.probe, plan.model, sessionId, async (peer, id) => {
            const turn = await peer.prompt(id, resumed);
            check(turn.text.trim().split(/\s+/).at(-1) === 'ACP-REPLAY-ORCHID', 'resumed prompt did not retain the label');
            expect(turn, 'end_turn');
        });
        report.resumedSessionId = sessionId;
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
