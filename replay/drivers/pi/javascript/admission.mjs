import { spawn } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { basename, dirname, isAbsolute, join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { isDeepStrictEqual } from 'node:util';
import { currentCapture, readJSON } from './evidence.mjs';
import { Client, piSDK, verifiedExtension } from './extension.mjs';
import { fixtureReply } from './mcp-fixture.mjs';

const oldCases = new Set(['005', '006', '031']);
const newCases = new Set(['043', '044', '045', '046', '047', '065']);
const mcpTool = 'mcp__fixture__replay_token';
const failureMarker = 'fixture065_model_rejected';
const steer = { streamingBehavior: 'steer' };
const text = content => typeof content === 'string' ? content :
    content?.filter(block => block.type === 'text').map(block => block.text).join('') ?? '';

function launchOption(args, flag) {
    const index = args?.indexOf(flag) ?? -1;
    return index < 0 ? undefined : args[index + 1];
}

function ensure(ok, message) {
    if (!ok) throw new Error(message);
}

export function supportsAdmission(plan, runtime, code) {
    return newCases.has(code) || (oldCases.has(code) && (!runtime.replay || plan.piAdmission === true));
}

async function connection(peer, run) {
    ensure(isAbsolute(peer?.command ?? ''), 'Pi admission lacks its supervised connection');
    const child = spawn(peer.command, peer.args ?? [], { stdio: ['pipe', 'pipe', 'inherit'] });
    const completion = once(child, 'close').then(([status]) => status, error => error);
    const output = createInterface({ input: child.stdout, crlfDelay: Infinity });
    const client = new Client(child, output);
    try {
        const outcome = await run(client);
        child.stdin.end();
        while (await client.next()) {
            // Retain every frame through EOF for strict capture comparison.
        }
        const status = await completion;
        if (status instanceof Error) throw status;
        ensure(status === 0, 'supervised Pi connection did not exit successfully');
        return { ...outcome, wires: client.wires };
    } finally {
        if (!child.stdin.writableEnded) child.stdin.end();
        try { await client.drain(); } finally {
            output.close();
            await completion;
        }
    }
}

function captured(plan, runtime, code, observations) {
    for (const [id, observed] of Object.entries(observations)) {
        const evidence = currentCapture(runtime, id);
        const frames = readFileSync(join(evidence.raw, 'raw.jsonl'), 'utf8').trimEnd().split('\n').map(line => JSON.parse(line));
        ensure(isDeepStrictEqual(frames.filter(row => row.direction === 's2c').map(row => row.wire), observed.wires),
            'Pi response frames differ from the sealed capture for ' + id);
        const receipt = evidence.receipt;
        ensure(receipt.clientEOF && receipt.cleanupComplete && (runtime.replay
            ? receipt.fullConsumption && receipt.nativeLaunched === false
            : receipt.captureStatus === 'complete' && receipt.reaped && receipt.nativeExitCode === 0),
        'Pi connection did not close and fully settle: ' + id);
        const native = readJSON(join(evidence.raw, 'manifest.json')).native;
        ensure(native?.version === piSDK(plan, runtime).version &&
            (!runtime.replay || native.sha256 === plan.cliSHA256), 'Pi native launch identity differs: ' + id);
        if (code === '044' && observed.effort) {
            ensure(launchOption(native.args, '--model') === plan.model &&
                launchOption(native.args, '--thinking') === observed.effort, 'Pi launch omitted the selected model or effort: ' + id);
        }
        if (code === '044' || code === '045') {
            const anchor = native.args.indexOf('--session');
            if (id === 'probe') {
                ensure(anchor !== -1 && basename(native.args[anchor + 1]) === basename(observations.main.state.sessionFile),
                    'Pi probe did not launch the exact saved session');
            } else {
                ensure(anchor === -1, 'Pi main unexpectedly resumed a session');
            }
        }
        if (code === '045') {
            const stage = id === 'main' ? 'open' : 'resume';
            const file = native.args[native.args.indexOf('--append-system-prompt') + 1];
            const expected = plan.scenario.parameters.additionalSystemPrompt[stage];
            ensure(native.args.includes('--append-system-prompt') && isAbsolute(file ?? '') &&
                basename(file) === 'pi-system-prompt-' + stage + '.txt' && expected,
                'Pi omitted the phase-specific appended instruction');
            if (!runtime.replay) {
                ensure(file === join(dirname(runtime.tmp), basename(file)) &&
                    readFileSync(file, 'utf8') === expected, 'Pi recorded a different appended instruction');
            }
        }
        if (observed.sent) {
            const start = frames.findIndex(({ direction, wire }) =>
                direction === 's2c' && wire.type === 'message_update' && wire.assistantMessageEvent?.type === 'text_delta');
            const messages = frames.flatMap(({ direction, wire }, index) => direction === 'c2s' && wire.type === 'prompt'
                ? [{ message: wire.message, index }] : []);
            const end = frames.findIndex(({ direction, wire }) => direction === 's2c' && wire.type === 'agent_settled');
            ensure(messages.length === 2 && start > messages[0].index &&
                messages[1].message === observed.sent && messages[1].index > start &&
                (end === -1 || messages[1].index < end), 'Pi did not send the complete second input during progress');
        }
    }
}

async function checkLaunchEffort(client, state, model, effort) {
    if (!effort) return;
    // The Go SDK reads state again after attaching when effort is explicit.
    const { data } = await client.command('get_state');
    ensure(data?.sessionId === state.sessionId && data.thinkingLevel === effort &&
        data.model && data.model.provider + '/' + data.model.id === model,
        'Pi did not apply the selected model and effort to the attached session');
}

async function activeSend(client, prompts) {
    const first = await client.prompt(prompts[0], 'started', steer);
    await client.wait(wire => wire.type === 'message_update' && wire.assistantMessageEvent?.type === 'text_delta', first.start);
    const id = String(++client.serial);
    await client.send({ type: 'prompt', id, message: prompts[1], ...steer });
    // Consume the correlated reply so strict replay has no unfinished command.
    await client.wait(wire => wire.type === 'response' && wire.command === 'prompt' && wire.id === id, first.start);
    return { turns: [], sent: prompts[1] };
}

async function runTurn(client, prompt) {
    const { start } = await client.prompt(prompt, 'started', steer);
    const terminal = await client.settled(start);
    return { reply: terminal.reply, events: client.wires.slice(start, terminal.index + 1) };
}

function isModelFailure(message) {
    const prefix = '400: ';
    if (typeof message !== 'string' || !message.startsWith(prefix)) return false;
    try {
        const error = JSON.parse(message.slice(prefix.length));
        return error?.message === failureMarker &&
            error.type === 'invalid_request_error' && error.code === 'invalid_request';
    } catch {
        return false;
    }
}

export function assertFailedTurn(events, settled, prompt) {
    const stages = events.filter(wire => ['agent_start', 'turn_start', 'message_end', 'turn_end', 'agent_end',
        'tool_execution_start', 'tool_execution_end'].includes(wire.type) &&
        !(wire.type === 'message_end' && wire.message?.role === 'system'));
    ensure(settled.aborted === false && isDeepStrictEqual(stages.map(wire => wire.type),
        ['agent_start', 'turn_start', 'message_end', 'message_end', 'turn_end', 'agent_end']),
        'Pi did not settle one uninterrupted failed main turn');
    const user = stages[2].message;
    ensure(user?.role === 'user' && text(user.content) === prompt, 'Pi failed turn has different input');
    for (const message of [stages[3].message, stages[4].message, stages[5].messages?.at(-1)]) {
        ensure(message?.role === 'assistant' && message.stopReason === 'error' &&
            message.model === 'group/free-worker' && message.provider === 'fixture065' &&
            isModelFailure(message.errorMessage), 'Pi terminal lacks the native model error');
    }
}

function assertFiles(turn, workspace, replay, content) {
    const calls = turn.events.filter(wire => wire.type === 'tool_execution_start');
    const results = turn.events.filter(wire => wire.type === 'tool_execution_end');
    ensure(calls.length === 2 && results.length === 2 && calls[0].toolName === 'read' &&
        calls[0].args?.path === 'numbers.txt' && calls[1].toolName === 'write' &&
        calls[1].args?.path === 'summary.txt' && calls[1].args?.content === content &&
        new Set(calls.map(call => call.toolCallId)).size === 2 && calls.every(call =>
            call.toolCallId && results.some(result => result.toolName === call.toolName &&
                result.toolCallId === call.toolCallId && result.isError === false)), 'Pi file calls and results differ');
    const output = call => text(results.find(result => call.toolCallId === result.toolCallId).result?.content).trim();
    ensure(output(calls[0]) === '7\n11' && output(calls[1]) === 'Successfully wrote to summary.txt',
        'Pi file tool results differ from the expected read and write output');
    if (!replay) ensure(readFileSync(join(workspace, 'summary.txt'), 'utf8') === content,
        'Pi did not write the expected summary');
    return { calls: calls.map(call => call.toolCallId), results: results.map(result => result.toolCallId) };
}

function historyPath(plan, runtime, state) {
    const file = basename(state.sessionFile ?? '');
    ensure(file.endsWith('_' + state.sessionId + '.jsonl'), 'Pi did not report a saved session filename');
    if (!runtime.replay) return join(runtime.config, 'sessions', 'admission', file);
    const matches = plan.historyBindings?.filter(item => item.role === 'runtime' &&
        item.sessionId === state.sessionId && item.nativeTarget === 'config/sessions/admission/' + file);
    ensure(matches?.length === 1 && matches[0].source === 'history/runtime/' + matches[0].nativeTarget,
        'Pi saved session is not bound to the recording');
    const path = join(dirname(runtime.raw), matches[0].source);
    ensure(createHash('sha256').update(readFileSync(path)).digest('hex') === matches[0].sha256,
        'Pi saved session history hash differs');
    return path;
}

function savedMessages(SessionManager, path, id) {
    const saved = SessionManager.open(path, dirname(path));
    ensure(saved.getHeader()?.id === id, 'Pi saved session identity changed');
    return saved.getEntries().flatMap(entry => entry.type === 'message' &&
        ['user', 'assistant'].includes(entry.message?.role)
        ? [[entry.message.role, text(entry.message.content)]] : []);
}

async function stageMCP(runtime, transport) {
    const token = 'replay-' + randomBytes(16).toString('hex');
    const dir = dirname(runtime.tmp);
    const audit = join(dir, 'pi-mcp-call.json');
    let server;
    let config;
    try {
        if (transport === 'stdio') {
            config = { type: transport, command: process.execPath,
                args: [fileURLToPath(new URL('./mcp-fixture.mjs', import.meta.url)), token, audit] };
        } else {
            server = createServer(async (req, res) => {
                try {
                    if (req.url !== '/mcp' || req.method !== 'POST') {
                        res.writeHead(405).end();
                        return;
                    }
                    let body = '';
                    for await (const chunk of req) {
                        body += chunk;
                        if (body.length > 65536) throw new Error('MCP fixture request too large');
                    }
                    const reply = fixtureReply(JSON.parse(body), token, () => {
                        writeFileSync(audit, JSON.stringify({ transport, token }), { flag: 'wx', mode: 0o600 });
                    });
                    if (reply) res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(reply));
                    else res.writeHead(202).end();
                } catch {
                    res.writeHead(400).end();
                }
            });
            await new Promise((resolve, reject) => {
                server.once('error', reject);
                server.listen(0, '127.0.0.1', resolve);
            });
            config = { type: transport, url: 'http://127.0.0.1:' + server.address().port + '/mcp' };
        }
        writeFileSync(join(dir, 'pi-extension', 'session.json'),
            JSON.stringify({ mcpServers: [{ name: 'fixture', config }] }), { flag: 'wx', mode: 0o600 });
        return { audit, token, server };
    } catch (error) {
        server?.close();
        throw error;
    }
}

function assertMCP(turn, prompt, fixture, transport) {
    const calls = turn.events.filter(wire => wire.type === 'tool_execution_start');
    const results = turn.events.filter(wire => wire.type === 'tool_execution_end');
    const external = calls.filter(call => call.toolName === mcpTool);
    const toolResults = results.filter(result => result.toolName === mcpTool);
    ensure(external.length === 1 && toolResults.length === 1 && external[0].toolCallId &&
        toolResults[0].toolCallId === external[0].toolCallId && toolResults[0].isError === false,
        'Pi did not complete the matched external MCP call');
    const wrappers = calls.filter(call => call.toolName === 'codemode');
    ensure(calls.length === 1 + wrappers.length && results.every(result =>
        result.toolName === mcpTool || result.toolName === 'codemode'),
        'Pi used an unrelated tool');
    // Pi's default MCP exposure can run the external call inside codemode.
    // In that case the child tool ID is scoped to the enclosing wrapper ID.
    if (wrappers.length) ensure(wrappers.some(wrapper => wrapper.toolCallId &&
        external[0].toolCallId.startsWith(wrapper.toolCallId + '/')),
        'Pi did not associate the external tool call with its codemode execution');
    const token = text(toolResults[0].result?.content).trim();
    ensure(/^replay-[a-f0-9]{32}$/.test(token) && !prompt.includes(token) && turn.reply.includes(token),
        'Pi did not use the external MCP result');
    if (fixture) ensure(token === fixture.token && isDeepStrictEqual(readJSON(fixture.audit), { transport, token }),
        'the selected MCP server did not return the observed token');
    return { transport, tool: mcpTool, call: external[0].toolCallId, token };
}

export async function probeAdmission(plan, runtime, code, sdk) {
    const { SessionManager } = await import(pathToFileURL(sdk).href);
    const transport = { '046': 'stdio', '047': 'http' }[code];
    const twoInputs = ['005', '043', '044', '045'].includes(code);
    ensure(plan.prompts.length === (twoInputs ? 2 : 1) && plan.prompts.every(prompt => prompt.trim()),
        'Pi admission has missing or empty input');
    if (code === '044' || code === '045') {
        ensure(isAbsolute(runtime.peer.probe?.command ?? '') && isAbsolute(runtime.agentResults.probe ?? ''),
            'Pi continuation requires the declared probe connection');
    }
    const sdkIdentity = transport ? verifiedExtension(plan, runtime) :
        { ...piSDK(plan, runtime), client: 'native-stdio' };
    const fixture = transport && !runtime.replay ? await stageMCP(runtime, transport) : undefined;
    // Native preparation adds max to fresh 044 launches and seals it in the
    // material plan. Older captures have no explicit effort or second query.
    const effort = code === '044' ? (runtime.replay ? launchOption(plan.args, '--thinking') : 'max') : undefined;
    try {
        const main = await connection(runtime.peer, async client => {
            const { data: state } = await client.command('get_state');
            ensure(state?.sessionId, 'Pi did not report a native session ID');
            if (code === '065') {
                ensure(state.model?.id === 'group/free-worker' && state.model.provider === 'fixture065' &&
                    plan.model === 'group/free-worker' && plan.prompts[0] === 'Reply only TEST065.',
                    'Pi failure plan differs from the loopback model or prompt');
                const { start } = await client.prompt(plan.prompts[0], 'started', steer);
                const { index } = await client.wait(wire => wire.type === 'agent_settled', start);
                return { state, turns: [], failureWindow: { start, index } };
            }
            await checkLaunchEffort(client, state, plan.model, effort);
            if (transport) {
                const { data } = await client.command('get_commands');
                const path = runtime.replay ? plan.args?.find(arg => basename(arg) === 'session.ts') : join(dirname(runtime.tmp), 'pi-extension', 'session.ts');
                ensure(data?.commands?.some(command => command.name === 'agent-sdk-session-ready' &&
                    command.source === 'extension' && command.sourceInfo?.path === path), 'Pi did not load the staged MCP extension');
            }
            if (code === '005') return { state, ...await activeSend(client, plan.prompts) };
            const turns = [];
            for (const prompt of code === '043' ? plan.prompts : plan.prompts.slice(0, 1)) {
                turns.push(await runTurn(client, prompt));
            }
            return { state, turns, effort };
        });
        if (code === '065') {
            const { start, index } = main.failureWindow;
            ensure(index === main.wires.length - 1,
                'Pi emitted frames after the failed main turn settled');
            assertFailedTurn(main.wires.slice(start, index), main.wires[index], plan.prompts[0]);
            main.turns.push({ reply: '', failure: { sessionId: main.state.sessionId, marker: failureMarker, stopReason: 'error' } });
        }
        const phases = { main };
        const facts = {};
        const turns = [...main.turns];
        if (code === '005') facts.activeInput = { text: main.sent, afterProgress: true };
        if (code === '006') facts.files = assertFiles(turns[0], runtime.workspace, runtime.replay, plan.scenario.parameters?.fileContent ?? 'total=18\n');
        if (code === '043' || code === '044' || code === '045') {
            const messages = savedMessages(SessionManager, historyPath(plan, runtime, main.state), main.state.sessionId);
            const expected = main.turns.flatMap((turn, index) => [['user', plan.prompts[index]], ['assistant', turn.reply]]);
            ensure(code === '043' ? isDeepStrictEqual(messages, expected) :
                isDeepStrictEqual(messages.slice(0, expected.length), expected), 'Pi saved main messages differ in content or order');
            if (code === '043') {
                ensure(turns.every((turn, index) => turn.reply.trim() === ['quartz', 'indigo'][index]),
                    'Pi saved replies differ from the two stimuli');
                facts.savedHistory = { sessionId: main.state.sessionId, messages, readAfterClose: true };
            }
        }
        if (code === '044' || code === '045') {
            if (!runtime.replay) writeFileSync(join(dirname(runtime.tmp), 'pi-resume.json'),
                JSON.stringify({ SessionID: main.state.sessionId, File: basename(main.state.sessionFile),
                    SHA256: createHash('sha256').update(readFileSync(historyPath(plan, runtime, main.state))).digest('hex') }), { flag: 'wx', mode: 0o600 });
            phases.probe = await connection(runtime.peer.probe, async client => {
                const { data } = await client.command('get_state');
                ensure(data?.sessionId === main.state.sessionId, 'Pi resumed a different native session');
                await checkLaunchEffort(client, data, plan.model, effort);
                return { turns: [await runTurn(client, plan.prompts[1])], effort };
            });
            turns.push(...phases.probe.turns);
            if (code === '044') {
                ensure(['Ready', 'Ready.'].includes(turns[0].reply.trim()) && turns[1].reply.trim() === 'marble-river-617'
                    && !plan.prompts[1].includes('marble-river-617'), 'Pi ordinary Resume did not independently recall the first input');
                facts.resume = { sessionId: main.state.sessionId, continued: true };
            } else {
                ensure(turns[0].reply.trim() === 'CEDAR_OPEN_045' && turns[1].reply.trim() === 'WILLOW_RESUME_045'
                    && !plan.prompts[0].includes('CEDAR_OPEN_045') && !plan.prompts[1].includes('WILLOW_RESUME_045'),
                    'Pi did not independently follow the appended instruction for each phase');
                facts.additionalSystemPrompt = { open: turns[0].reply.trim(), resume: turns[1].reply.trim(), sessionId: main.state.sessionId };
            }
        }
        if (code === '065') facts.executionFailure = turns[0].failure;
        if (transport) facts.mcp = assertMCP(turns[0], plan.prompts[0], fixture, transport);
        captured(plan, runtime, code, phases);
        if (code === '031') facts.sessionClose = { interactionClosed: true, processClosed: true };
        return { sdk: sdkIdentity, sessionId: main.state.sessionId, facts, turns: turns.map(turn => ({ reply: turn.reply })),
            inputs: plan.prompts.length, events: Object.values(phases).reduce((n, phase) => n + phase.wires.length, 0),
            requests: code === '006' ? 2 : transport ? 1 : 0 };
    } finally {
        if (fixture?.server) {
            const closed = new Promise((resolve, reject) => fixture.server.close(error => error ? reject(error) : resolve()));
            fixture.server.closeAllConnections();
            await closed;
        }
    }
}
