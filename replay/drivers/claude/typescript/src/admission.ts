import { randomUUID } from 'node:crypto';
import { realpathSync } from 'node:fs';
import { isAbsolute, join } from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import type { Options, Query, SDKResultMessage, SDKUserMessage } from '@anthropic-ai/claude-agent-sdk';
import { readWire, requirePeerClose, Untriggered } from './evidence.js';
import { idle } from './interaction-wire.js';
import { recordInputs, runHistoryPeer, type HistoryRun } from './history-session.js';
import { object, readObject, type DriverRuntime, type JsonObject } from './runtime.js';
import { getSettings, getStatus } from './sdk.js';
import { blocks, control, fields, one, ordered, reply, rootFrames, type Frames } from './wire.js';

const admissionProfiles = new Map([
    ['SDK-CASE-043', 'main-history-read'],
    ['SDK-CASE-044', 'ordinary-resume'],
    ['SDK-CASE-045', 'additional-system-prompt'],
    ['SDK-CASE-046', 'mcp-stdio'],
    ['SDK-CASE-047', 'mcp-streamable-http'],
    ['SDK-CASE-065', 'execution-failure'],
]);

type PeerRun = Awaited<ReturnType<typeof runHistoryPeer>>;

export function supportsAdmissionCase(caseId: unknown): boolean {
    return typeof caseId === 'string' && admissionProfiles.has(caseId);
}

export async function runAdmissionCase(plan: JsonObject, runtime: DriverRuntime, report: JsonObject): Promise<void> {
    const caseId = String(plan.caseId);
    const profile = admissionProfiles.get(caseId);
    const scenario = object(plan.scenario);
    const resume = profile === 'ordinary-resume' || profile === 'additional-system-prompt';
    const mcp = profile === 'mcp-stdio' || profile === 'mcp-streamable-http';
    const prompts = scenario.prompts;
    if (!profile || plan.driverProfile !== profile || scenario.driverProfile !== profile
        || !Array.isArray(prompts) || prompts.length !== (mcp || profile === 'execution-failure' ? 1 : 2)
        || prompts.some(prompt => typeof prompt !== 'string' || !prompt.trim())
        || !isDeepStrictEqual(prompts, plan.prompts)
        || !isDeepStrictEqual(scenario.recordingConnections ?? (profile === 'execution-failure' ? ['main'] : undefined),
            resume ? ['main', 'probe'] : ['main'])
        || Boolean(runtime.probe) !== resume) {
        throw new Error('invalid Claude admission case projection');
    }
    const parameters = object(scenario.parameters ?? {});
    process.env.CLAUDE_CONFIG_DIR = runtime.config;
    delete process.env.CLAUDE_CODE_PROJECT_DIR_NAME;
    const sdk = await import('@anthropic-ai/claude-agent-sdk');
    const run: HistoryRun = { runtime, sdk, report, receipts: report.receipts as JsonObject[] };

    if (profile === 'execution-failure') {
        await executionFailure(run, prompts);
    } else if (profile === 'main-history-read') {
        await readMainHistory(run, prompts);
    } else if (resume) {
        await resumeSession(run, prompts, profile === 'additional-system-prompt' ? object(parameters.additionalSystemPrompt) : undefined);
    } else {
        const transport = profile === 'mcp-stdio' ? 'stdio' : 'http';
        if (parameters.mcpTransport !== transport || parameters.mcpTool !== 'replay_token') {
            throw new Error('external MCP configuration differs from the Claude admission binding');
        }
        await useExternalMCP(run, transport, prompts[0]);
    }
}

async function executionFailure(run: HistoryRun, prompts: string[]): Promise<void> {
    const { runtime } = run;
    const recorded = runtime.replay ? readWire(runtime.raw) : undefined;
    // The spare is launched before claim. Its process cwd can differ from the claimed cwd.
    const cwd = recorded ? fields(one(control(recorded, 'c2s', 'claim_session'), 'claim').wire.request).cwd
        : realpathSync(runtime.workspace);
    const submission = recorded ? one(rootFrames(recorded, 'c2s', 'user'), 'root input').wire.uuid : randomUUID();
    if (typeof cwd !== 'string' || !isAbsolute(cwd) || typeof submission !== 'string' || !submission) {
        throw new Error('missing Claude execution workspace or input identity');
    }
    const observed: Frames = [];
    let terminal: JsonObject | undefined;
    const main = await runHistoryPeer(run, 'main', {
        waitAfterResult: true,
        observe(event) {
            const wire = fields(event);
            observed.push({ index: observed.length, direction: 's2c', wire });
            if (event.type === 'result') {
                if (terminal) {
                    throw new Untriggered('extra Claude result');
                }
                terminal = wire;
            }
            if (!terminal || !idle(wire, terminal.session_id)) {
                return false;
            }
            failureEvidence(observed, String(terminal.session_id), submission, cwd, -1);
            run.report.failureIdle = true;
            return true;
        },
        prompts, maxTurnsClaimCwd: cwd, options: { maxTurns: 1 },
        userMessage: (content): SDKUserMessage => ({ type: 'user', session_id: '', parent_tool_use_id: null,
            uuid: submission as ReturnType<typeof randomUUID>, priority: 'next', shouldQuery: true,
            message: { role: 'user', content } }),
    });
    requirePeerClose(runtime, main.captured, true);
    recordInputs(run, main);
    const { frames, sessionId, inputs } = boundTurns(main, prompts);
    if (nativeFlag(main.captured.raw, '--max-turns') !== '1' || inputs[0].wire.uuid !== submission
        || frames.filter(f => f.direction === 'c2s' && f.wire.type === 'user').length !== 1
        || control(frames, 'c2s', 'interrupt').length) {
        throw new Untriggered('unexpected launch, submission or interrupt');
    }
    const evidence = failureEvidence(frames, sessionId, submission, cwd, inputs[0].index);
    run.receipts.push({ 'execution-failure': evidence });
}

function failureEvidence(frames: Frames, sessionId: string, submission: string, cwd: string, input: number) {
    const terminal = one(frames.filter(f => f.direction === 's2c' && f.wire.type === 'result'), 'result');
    const result = terminal.wire;
    const running = one(frames.filter(({ wire, direction }) => direction === 's2c' && wire.type === 'system'
        && wire.subtype === 'session_state_changed' && wire.state === 'running'
        && wire.parent_tool_use_id == null && wire.session_id === sessionId), 'running');
    const ended = frames.find(f => f.direction === 's2c' && f.index > terminal.index && idle(f.wire, sessionId));
    const assistants = rootFrames(frames, 's2c', 'assistant');
    const calls = assistants.flatMap(frame => blocks(frame.wire)
        .filter(block => block.type === 'tool_use').map(block => ({ frame, block })));
    const call = calls[0];
    const messageId = fields(call?.frame.wire.message).id;
    // Claude may attach the submission only to the first thinking block.
    const bound = call && assistants.some(({ wire, index }) => index > running.index && index <= call.frame.index
        && wire.user_message_uuid === submission && fields(wire.message).id === messageId);
    const toolUseId = call?.block.id;
    const file = fields(call?.block.input).file_path;
    const reads = rootFrames(frames, 's2c', 'user').flatMap(frame => blocks(frame.wire)
        .filter(block => block.type === 'tool_result').map(block => ({ frame, block })));
    const read = reads[0];
    if (!ended || result.parent_tool_use_id != null || result.session_id !== sessionId
        || calls.length !== 1 || call.block.name !== 'Read' || typeof toolUseId !== 'string' || !toolUseId
        || (file !== join(cwd, 'sample.txt') && file !== 'sample.txt') || !bound
        || typeof messageId !== 'string' || !messageId
        || assistants.some(({ wire }) => wire.session_id !== sessionId || wire.agent_id != null
            || (wire.user_message_uuid !== undefined && wire.user_message_uuid !== submission))
        || call.frame.wire.session_id !== sessionId || reads.length !== 1 || read.frame.wire.session_id !== sessionId
        || read.block.tool_use_id !== toolUseId || read.block.is_error === true
        || !projectedText(read.block.content)?.includes('turquoise')
        || !ordered(input, running.index, call.frame.index, read.frame.index, terminal.index, ended.index)
        || result.agent_id != null || (result.origin != null && fields(result.origin).kind !== 'human')
        || result.user_message_uuid !== submission || !isDeepStrictEqual(result.user_message_uuids, [submission])
        || !result.uuid || result.is_error !== true || result.subtype !== 'error_max_turns'
        || result.terminal_reason !== 'max_turns') {
        throw new Untriggered('expected one completed root Read followed by its max_turns failure');
    }
    return { submission, sessionId, toolUseId, resultId: result.uuid,
        subtype: result.subtype, terminalReason: result.terminal_reason, isError: result.is_error };
}

function resultText(result: SDKResultMessage): string {
    if (result.subtype !== 'success' || result.is_error || typeof result.result !== 'string') {
        throw new Untriggered('Claude did not return a successful root result');
    }
    return result.result.trim();
}

function projectedText(content: unknown): string | undefined {
    if (typeof content === 'string') {
        return content;
    }
    if (Array.isArray(content) && content.every(block => fields(block).type === 'text' && typeof fields(block).text === 'string')) {
        return content.map(block => fields(block).text).join('');
    }
    return undefined;
}

function boundTurns(peer: PeerRun, prompts: string[]) {
    const sessionId = peer.results[0].session_id;
    const frames = readWire(peer.captured.raw);
    const inputs = rootFrames(frames, 'c2s', 'user');
    const results = rootFrames(frames, 's2c', 'result');
    if (inputs.length !== prompts.length || results.length !== prompts.length || inputs.some(({ wire, index }, i) =>
        projectedText(fields(wire.message).content) !== prompts[i] || fields(wire.message).role !== 'user'
        || !['', 'default', sessionId].includes(String(wire.session_id))
        || !ordered(results[i - 1]?.index ?? -1, index, results[i].index)
        || results[i].wire.session_id !== sessionId || results[i].wire.uuid !== peer.results[i].uuid)) {
        throw new Untriggered('native Claude inputs and results do not match the observed SDK turns');
    }
    return { sessionId, frames, inputs, results };
}

async function readMainHistory(run: HistoryRun, prompts: string[]): Promise<void> {
    const main = await runHistoryPeer(run, 'main', { prompts });
    recordInputs(run, main);
    const { sessionId } = boundTurns(main, prompts);
    const answers = main.results.map(resultText);
    if (answers[0] === answers[1] || prompts[0] === prompts[1]
        || answers.some((answer, i) => prompts[i] !== `Reply with only ${answer}. Use no tools.`)) {
        throw new Untriggered('043 requires two distinct completed input and reply pairs');
    }
    // runHistoryPeer has joined the only process before entering this read.
    const messages = await run.sdk.getSessionMessages(sessionId, { dir: run.runtime.workspace });
    const expected = prompts.flatMap((prompt, i) => [
        { role: 'user', text: prompt }, { role: 'assistant', text: answers[i] },
    ]);
    // Claude may save a thinking block separately before the same reply's text.
    // Preserve all native rows in the receipt and compare the ordered text turns.
    const turns = messages.filter((message, i) => {
        const { id, content } = fields(message.message);
        const next = messages[i + 1];
        return !(message.type === 'assistant' && next?.type === 'assistant'
            && typeof id === 'string' && id.length > 0 && fields(next.message).id === id
            && Array.isArray(content) && content.length > 0 && content.every(block => fields(block).type === 'thinking'));
    });
    if (new Set(messages.map(message => message.uuid)).size !== messages.length
        || messages.some(message => !message.uuid || message.session_id !== sessionId || message.parent_tool_use_id != null
            || fields(message.message).role !== message.type)
        || turns.length !== expected.length || turns.some((message, i) => message.type !== expected[i].role
            || projectedText(fields(message.message).content)?.trim() !== expected[i].text)) {
        throw new Untriggered('saved Claude main history differs from the two observed turns or their native order');
    }
    run.receipts.push({ 'saved-main-history': { sessionId, messages, readInputs: 0 } });
}

function nativeManifest(raw: string): JsonObject {
    return object(readObject(join(raw, 'manifest.json')).native);
}

function nativeFlag(raw: string, name: string): string | undefined {
    const args = nativeManifest(raw).args;
    if (!Array.isArray(args) || args.some(value => typeof value !== 'string')) {
        throw new Error('Claude native capture omits its launch arguments');
    }
    const values = args.flatMap((arg: string, index) => arg === name ? [args[index + 1]]
        : arg.startsWith(name + '=') ? [arg.slice(name.length + 1)] : []);
    if (values.length > 1 || (values.length === 1 && (typeof values[0] !== 'string' || !values[0]))) {
        throw new Error(`invalid Claude launch value for ${name}`);
    }
    return values[0];
}

function instructionOptions(append: string): Options['systemPrompt'] {
    return { type: 'preset', preset: 'claude_code', append, snapshot: false };
}

function checkInstruction(turn: ReturnType<typeof boundTurns>, result: SDKResultMessage, instruction: unknown) {
    const marker = typeof instruction === 'string' ? /^Reply with only ([A-Z][A-Z0-9_]+)\.$/.exec(instruction)?.[1] : undefined;
    const initialize = one(control(turn.frames, 'c2s', 'initialize'), 'initialize request');
    const request = fields(initialize.wire.request);
    if (!marker || request.appendSystemPrompt !== instruction || request.systemPromptSnapshot !== false
        || initialize.index >= turn.inputs[0].index || resultText(result) !== marker) {
        throw new Untriggered('Claude append instruction or result differs from the bound phase');
    }
    return { appendSystemPrompt: instruction, marker, nativeInitializeOrdinal: initialize.index + 1 };
}

function checkManualReview(initialize: JsonObject, settings: JsonObject): void {
    const sandbox = fields(fields(settings.effective).sandbox);
    if (initialize.current_permission_mode !== 'default' || sandbox.enabled !== true
        || sandbox.failIfUnavailable !== true || sandbox.allowUnsandboxedCommands !== false) {
        throw new Untriggered('Claude Resume did not confirm manual review and the required sandbox');
    }
}

function checkStatusIdentity(status: JsonObject, id: string, cwd: string): void {
    const sections = Array.isArray(status.sections) ? status.sections : [];
    const rows = sections.flatMap(section => {
        const value = fields(section).rows;
        return Array.isArray(value) ? value.map(fields) : [];
    });
    const ids = rows.filter(row => row.label === 'Session ID');
    const cwds = rows.filter(row => row.label === 'cwd');
    if (ids.length !== 1 || ids[0].value !== id || cwds.length !== 1 || cwds[0].value !== cwd) {
        throw new Untriggered('Claude Resume status did not confirm the original session ID and working directory');
    }
}

function resumeEvidence(runtime: DriverRuntime, sessionId: string) {
    const raw = join(runtime.raw, '..', 'remote-probe', 'raw');
    const cwd = runtime.replay ? nativeManifest(raw).cwd : realpathSync(runtime.workspace);
    // Verify through the same native prompt identity written during recording.
    // The rest of the envelope is the one the Go adapter uses after Resume.
    const uuid = runtime.replay ? one(rootFrames(readWire(raw), 'c2s', 'user'), 'resume input').wire.uuid : randomUUID();
    if (typeof cwd !== 'string' || !isAbsolute(cwd) || typeof uuid !== 'string'
        || !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(uuid)) {
        throw new Error('Claude Resume requires a canonical launch directory and a native prompt UUID');
    }
    return {
        async beforeInput(query: Query) {
            const initialize = fields(await query.initializationResult());
            checkManualReview(initialize, await getSettings(query));
            checkStatusIdentity(await getStatus(query), sessionId, cwd);
        },
        userMessage: (prompt: string): SDKUserMessage => ({ type: 'user', session_id: '',
            uuid: uuid as ReturnType<typeof randomUUID>, priority: 'next',
            shouldQuery: true, parent_tool_use_id: null, message: { role: 'user', content: prompt } }),
        check(turn: ReturnType<typeof boundTurns>) {
            const initialize = one(control(turn.frames, 'c2s', 'initialize'), 'initialize request');
            const settings = one(control(turn.frames, 'c2s', 'get_settings'), 'get_settings request');
            const status = one(control(turn.frames, 'c2s', 'get_status'), 'get_status request');
            const [initialized, configured, identified] = [initialize, settings, status].map(request => reply(turn.frames, request));
            if ([initialized, configured, identified].some(result => result.response.subtype !== 'success')
                || !ordered(initialize.index, initialized.index, settings.index, configured.index, status.index,
                    identified.index, turn.inputs[0].index)
                || turn.inputs[0].wire.uuid !== uuid || turn.inputs[0].wire.session_id !== ''
                || turn.inputs[0].wire.priority !== 'next' || turn.inputs[0].wire.shouldQuery !== true) {
                throw new Untriggered('Claude Resume input did not follow its correlated permission and identity checks');
            }
            checkManualReview(fields(initialized.response.response), fields(configured.response.response));
            checkStatusIdentity(fields(identified.response.response), sessionId, cwd);
            return { sessionId, cwd, permissionMode: 'default', nativeStatusOrdinal: status.index + 1 };
        },
    };
}

async function resumeSession(run: HistoryRun, prompts: string[], instruction?: JsonObject): Promise<void> {
    const open = instruction?.open;
    const resume = instruction?.resume;
    if (instruction && (typeof open !== 'string' || typeof resume !== 'string' || !open || !resume || open === resume)) {
        throw new Error('045 requires distinct Open and Resume instructions');
    }
    const main = await runHistoryPeer(run, 'main', {
        prompts: prompts.slice(0, 1), options: { systemPrompt: typeof open === 'string' ? instructionOptions(open) : undefined },
    });
    const first = boundTurns(main, prompts.slice(0, 1));
    if (nativeFlag(main.captured.raw, '--resume') !== undefined) {
        throw new Untriggered('Claude main connection did not Open a fresh session');
    }
    const evidence = resumeEvidence(run.runtime, first.sessionId);
    const probe = await runHistoryPeer(run, 'probe', {
        prompts: prompts.slice(1),
        beforeInput: evidence.beforeInput, userMessage: evidence.userMessage,
        options: { resume: first.sessionId, permissionMode: 'default',
            systemPrompt: typeof resume === 'string' ? instructionOptions(resume) : undefined },
    });
    const second = boundTurns(probe, prompts.slice(1));
    if (probe.captured.executionId !== main.captured.executionId || probe.captured.materialId !== main.captured.materialId
        || probe.captured.fixtureId !== main.captured.fixtureId || second.sessionId !== first.sessionId
        || nativeFlag(probe.captured.raw, '--resume') !== first.sessionId) {
        throw new Untriggered('ordinary Claude Resume did not continue its own saved native session');
    }
    run.report.inputs = main.inputs + probe.inputs;
    run.report.results = main.results.length + probe.results.length;
    run.receipts.push({ 'ordinary-resume': { ...evidence.check(second), main: main.results[0], resumed: probe.results[0] } });
    if (instruction) {
        run.receipts.push({ 'open-instruction': checkInstruction(first, main.results[0], open) },
            { 'resume-instruction': checkInstruction(second, probe.results[0], resume) });
    } else {
        const code = /^Remember the code ([a-z0-9-]+)\. /.exec(prompts[0])?.[1];
        if (!code || prompts[1].includes(code) || !['Ready', 'Ready.'].includes(resultText(main.results[0]))
            || resultText(probe.results[0]) !== code) {
            throw new Untriggered('Claude Resume result did not recover the bound first-turn code');
        }
    }
}

function externalServer(raw: string, transport: 'stdio' | 'http') {
    const config = nativeFlag(raw, '--mcp-config');
    if (!config) {
        throw new Untriggered('Claude native launch did not configure the external MCP server');
    }
    const servers = object(object(JSON.parse(config)).mcpServers);
    const server = object(servers.fixture);
    if (Object.keys(servers).length !== 1 || server.type !== transport) {
        throw new Untriggered('Claude external MCP launch used the wrong transport');
    }
    if (transport === 'stdio') {
        if (typeof server.command !== 'string' || !server.command || !Array.isArray(server.args)
            || server.args.some(arg => typeof arg !== 'string')) {
            throw new Untriggered('Claude did not launch the controlled stdio MCP command');
        }
    } else {
        const address = String(server.url);
        const url = new URL(address);
        if (!address.startsWith(`http://127.0.0.1:${url.port}/`) || !url.port || url.search || url.hash) {
            throw new Untriggered('Claude MCP HTTP endpoint was not an isolated loopback service');
        }
    }
    return server;
}

function checkMCPEvidence(service: JsonObject, transport: 'stdio' | 'http', marker: string) {
    const evidence = object(service.evidence);
    if (evidence.protocolVersion !== '2026-07-28' || evidence.transport !== transport || evidence.marker !== marker
        || typeof evidence.firstMethod !== 'string' || !evidence.firstMethod || evidence.firstMethod === 'initialize'
        || evidence.firstProtocolVersion !== '2026-07-28' || evidence.callProtocolVersion !== '2026-07-28') {
        throw new Untriggered('Claude external MCP service did not record modern protocol evidence');
    }
    return evidence;
}

async function useExternalMCP(run: HistoryRun, transport: 'stdio' | 'http', prompt: string): Promise<void> {
    const main = await runHistoryPeer(run, 'main', { prompts: [prompt] });
    recordInputs(run, main);
    const { sessionId, frames, inputs, results } = boundTurns(main, [prompt]);
    const server = externalServer(main.captured.raw, transport);
    const service = readObject(join(main.captured.capture, 'claude-mcp.json'));
    const toolName = 'mcp__fixture__replay_token';
    const toolCalls = rootFrames(frames, 's2c', 'assistant').flatMap(frame => blocks(frame.wire)
        .filter(block => block.type === 'tool_use').map(block => ({ frame, block })));
    const call = toolCalls[0];
    const id = call?.block.id;
    if (toolCalls.length !== 1 || call.block.name !== toolName || typeof id !== 'string' || !id
        || call.frame.wire.session_id !== sessionId || !isDeepStrictEqual(call.block.input, {})) {
        throw new Untriggered('Claude did not make exactly the bound root MCP tool call');
    }
    const toolResults = rootFrames(frames, 's2c', 'user').flatMap(frame => blocks(frame.wire)
        .filter(block => block.type === 'tool_result' && block.tool_use_id === id).map(block => ({ frame, block })));
    const toolResult = toolResults[0];
    const marker = /\bREPLAY_MCP_[a-f0-9]{32}\b/.exec(projectedText(toolResult?.block.content) ?? '')?.[0];
    const evidence = service.evidence === undefined ? undefined : checkMCPEvidence(service, transport, marker ?? '');
    if (!run.runtime.replay && !evidence) {
        throw new Untriggered('live Claude external MCP service omitted modern protocol evidence');
    }
    const observed = (type: string, uuid: unknown) => typeof uuid === 'string' && !!uuid
        && main.events.some(event => event.type === type && 'uuid' in event && event.uuid === uuid && event.session_id === sessionId);
    if (toolResults.length !== 1 || !marker || toolResult.block.is_error === true || toolResult.frame.wire.session_id !== sessionId
        || !ordered(inputs[0].index, call.frame.index, toolResult.frame.index, results[0].index)
        || !observed('assistant', call.frame.wire.uuid) || !observed('user', toolResult.frame.wire.uuid)
        || service.transport !== transport || service.tool !== 'replay_token' || service.marker !== marker
        || !isDeepStrictEqual(service.server, server) || prompt.includes(marker) || !resultText(main.results[0]).includes(marker)) {
        throw new Untriggered('Claude did not observe the external MCP result and report its marker in the same turn');
    }
    run.receipts.push({ 'external-mcp': { transport, sessionId, toolName, toolUseId: id, marker,
        ...(evidence ? { evidence } : {}) } });
}
