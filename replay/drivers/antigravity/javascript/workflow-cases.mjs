import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { RPCError } from './peer.mjs';

export const workflowCases = {
    'SDK-CASE-005': { profile: 'active-input', promptCount: 2, run: steer },
    'SDK-CASE-006': { profile: 'fixture-tools', promptCount: 1, run: files },
    'SDK-CASE-031': { profile: 'session-close', promptCount: 1, run: closeSession },
};

async function steer({ peer, id, plan, report, check }) {
    const events = report.inputEvents = [];
    let active = false;
    let second;
    const submit = (index) => {
        const prompt = [{ type: 'text', text: plan.prompts[index - 1] }];
        const written = Promise.withResolvers();
        const reply = peer.request('session/prompt', { sessionId: id, prompt }, {
            onSend() {
                if (index === 1) active = true;
            },
            onWritten(requestId) {
                events.push({ type: 'submit', index, requestId });
                written.resolve();
            },
            onResponse() {
                if (index === 1) active = false;
            },
        }).catch(error => {
            if (!(error instanceof RPCError)) throw error;
        });
        return Promise.all([reply, written.promise]);
    };
    const stopObserving = peer.observeUpdates(({ sessionId, update }) => {
        check(sessionId === id, 'unexpected update session identity');
        const text = update.content?.type === 'text' ? update.content.text : undefined;
        if (!second && active && update.sessionUpdate === 'agent_message_chunk' && text?.trim()) {
            events.push({ type: 'progress', kind: update.sessionUpdate });
            second = submit(2);
            second.catch(() => {});
        }
    });
    try {
        // Drain replies so strict replay can consume them. A native scheduling
        // outcome is outside this case's send assertion.
        await submit(1);
        check(second, 'first prompt terminated before observable progress');
        await second;
    } finally {
        stopObserving();
    }
}

async function files({ peer, id, plan, runtime, report, expect, check }) {
    const workspace = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    const source = 'read-marker.txt';
    const target = 'written-marker.txt';
    const contents = plan.scenario.files?.[source];
    const marker = contents?.trim();
    check(marker && !plan.prompts[0].includes(marker), 'file marker is missing or disclosed in the prompt');
    const readPath = join(workspace, source);
    const writePath = join(workspace, target);
    const events = report.toolEvents = [];
    const started = new Map();
    const completed = new Set();
    const isWrite = tool => tool.name === 'write_file' && tool.kind === 'edit'
        && (tool.rawInput ?? tool.args)?.Path === writePath && (tool.rawInput ?? tool.args)?.Content === contents;
    const turn = await peer.prompt(id, plan.prompts[0], {
        decision: 'allow_once',
        checkPermission(tool) {
            check(completed.has('read_file') && started.get(tool.toolCallId) === 'write_file'
                && isWrite(tool), 'unexpected file permission request');
        },
        onToolUpdate(update) {
            const { sessionUpdate, toolCallId, name, kind, status, rawOutput, content } = update;
            const input = update.rawInput ?? update.args;
            events.push({ phase: sessionUpdate, toolCallId, name, kind, status, input, output: rawOutput, content });
            if (sessionUpdate === 'tool_call') {
                check(toolCallId && !started.has(toolCallId) && status === 'in_progress', 'invalid file tool start');
                check(started.size === 0
                    ? name === 'read_file' && kind === 'read' && input?.Path === readPath
                    : started.size === 1 && completed.has('read_file') && isWrite(update), 'unexpected file tool call');
                started.set(toolCallId, name);
            } else {
                const startedName = started.get(toolCallId);
                check(startedName && (!name || startedName === name) && !completed.has(startedName), 'unmatched file tool update');
                if (status === 'pending' || status === 'in_progress') return;
                const output = typeof rawOutput === 'string' ? rawOutput : '';
                const resultMatches = startedName === 'read_file' ? output.includes(marker) : output.trim() !== ''
                    || content?.some(block => block.type === 'diff' && block.path === writePath && block.newText === contents);
                check(status === 'completed' && resultMatches, 'file tool result missing or incomplete');
                completed.add(startedName);
            }
        },
    });
    check(completed.has('read_file') && completed.has('write_file'), 'missing file tool completion');
    if (!runtime.replay) {
        check(readFileSync(join(runtime.workspace, target), 'utf8') === contents, 'written file did not retain the marker');
    }
    expect(turn, 'end_turn', marker);
}

async function closeSession({ peer, id, plan, runtime, report, expect, check }) {
    expect(await peer.prompt(id, plan.prompts[0]), 'end_turn', 'Ready');
    const closed = await peer.request('session/close', { sessionId: id });
    check(closed && typeof closed === 'object' && !Array.isArray(closed), 'missing native session close acknowledgement');
    report.sessionClose = { acknowledged: true };
    const rejected = await peer.prompt(id, plan.prompts[0]).then(() => null, error => error.code);
    check(rejected === -32602 || rejected === -32002, 'native peer did not reject the stale session prompt');
    report.sessionClose.stalePromptErrorCode = rejected;
    const exit = await peer.close();
    report.peerExit = { process: runtime.replay ? 'replay-peer' : 'recording-proxy', ...exit };
    const localRejection = await peer.request('session/prompt', {
        sessionId: id, prompt: [{ type: 'text', text: plan.prompts[0] }],
    }).then(() => null, error => error.message);
    check(localRejection === 'ACP peer is closed', 'driver accepted a prompt after closing its peer');
    report.sessionClose.localPromptRejected = true;
}
