import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const cli = fileURLToPath(new URL('./cli.mjs', import.meta.url));
const sessionId = 'test-resume-session';
const model = 'gemini-4-neon';
const caseId = 'SDK-CASE-044';
const prompts = ['Remember marble-river-617. Say Ready.', 'Recall the code.'];

const strictPeer = String.raw`
import assert from 'node:assert/strict';
import { existsSync, writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';

const { steps, mainExited, resume } = JSON.parse(process.argv[1]);
if (resume) assert.ok(existsSync(mainExited), 'resume began before the main peer exited');
const write = frame => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...frame }) + '\n');
let index = 0;
for await (const line of createInterface({ input: process.stdin })) {
    const { id, jsonrpc, method, params } = JSON.parse(line);
    const [expectedMethod, expectedParams, result, text] = steps[index++];
    assert.deepEqual({ id, jsonrpc, method, params },
        { id: index, jsonrpc: '2.0', method: expectedMethod, params: expectedParams });
    if (text) write({ method: 'session/update', params: { sessionId: params.sessionId,
        update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
    write({ id, result });
}
assert.equal(index, steps.length, 'peer closed before consuming every expected frame');
if (!resume) writeFileSync(mainExited, '');
`;

function exercise(t, options) {
    const { replay, declared, expectedEffort, readback, continued } = options;
    const root = mkdtempSync(join(tmpdir(), 'antigravity-resume-'));
    t.after(() => rmSync(root, { recursive: true, force: true }));
    const workspace = join(root, 'workspace');
    mkdirSync(workspace);
    const selectedCase = options.caseId ?? caseId;
    const selectedProfile = options.profile ?? 'ordinary-resume';
    const selectedModel = options.model ?? model;
    const officialLogin = options.authMode === 'official-login';
    const cwd = replay ? '/replay/workspace' : workspace;
    const modelOption = { id: 'model', currentValue: selectedModel };
    const setup = [
        ['initialize', { protocolVersion: 1, clientCapabilities: { elicitation: { form: {} } } },
            { protocolVersion: 1, authMethods: [{ id: officialLogin ? 'oauth-personal' : 'gemini-api-key' }] }],
        ...(officialLogin ? [] : [['authenticate', { methodId: 'gemini-api-key' }, {}]]),
    ];
    const configure = [
        ['session/set_mode', { sessionId, modeId: 'default' }, {}],
        ['session/set_config_option', { sessionId, configId: 'model', value: selectedModel },
            { configOptions: [modelOption] }],
    ];
    const turn = (i, text) => ['session/prompt', { sessionId, prompt: [{ type: 'text', text: prompts[i] }] },
        { stopReason: 'end_turn' }, text];
    const main = [
        ...setup, ['session/new', { cwd, mcpServers: [] }, { sessionId }],
        ...configure, turn(0, 'Ready'),
    ];
    const probe = [
        ...setup, ['session/resume', { cwd, mcpServers: [], sessionId }, {}], ...configure,
    ];
    if (expectedEffort) {
        probe.push(['session/set_config_option', { sessionId, configId: 'thought_level', value: 'medium' },
            { configOptions: readback }]);
    }
    if (continued) probe.push(turn(1, 'marble-river-617'));
    const peer = (steps, resume) => ({ command: process.execPath, args: ['--input-type=module', '-e', strictPeer,
        JSON.stringify({ steps, mainExited: join(root, 'main-exited'), resume })] });
    const put = (name, value) => writeFileSync(join(root, name), JSON.stringify(value));
    put('case.json', {
        provider: 'antigravity', caseId: selectedCase, storyId: 'SDK-US-001', driverProfile: selectedProfile, prompts, model: selectedModel,
        scenario: { caseId: selectedCase, mode: 'live-selected-path' }, ...(declared && { reasoningEffort: 'medium' }),
        ...(Object.hasOwn(options, 'authMode') && { authMode: options.authMode }),
    });
    put('runtime.json', { schemaVersion: 1, replay, workspace, recordedWorkspace: cwd,
        root, home: root, config: root, raw: root, tmp: root, output: root,
        peer: { ...peer(main, false), probe: peer(probe, true) } });
    put('request.json', { case: selectedCase, materials: root, runtime: join(root, 'runtime.json') });
    execFileSync(process.execPath, [cli, '--request', join(root, 'request.json')], { timeout: 15_000 });
    return JSON.parse(readFileSync(join(root, replay ? 'replay-report.json' : 'report.json'), 'utf8'));
}

const effortReadback = [
    { id: 'model', currentValue: model },
    { id: 'thought_level', currentValue: 'medium' },
];

test('044 record and new strict replay set and read back resume effort before prompting', t => {
    for (const replay of [false, true]) {
        const report = exercise(t, { replay, declared: replay, expectedEffort: true, readback: effortReadback, continued: true });
        assert.equal(report.status, 'passed');
        assert.equal(report.resumedSessionId, sessionId);
        assert.deepEqual(report.resumedConfiguration, { sessionId, model, effort: 'medium' });
        assert.equal(report.turns.length, 2);
    }
});

test('044 official-login record and strict replay skip authentication on both connections', t => {
    const heliumReadback = [
        { id: 'model', currentValue: 'gemini-helium' },
        { id: 'thought_level', currentValue: 'medium' },
    ];
    for (const replay of [false, true]) {
        const report = exercise(t, { replay, declared: replay, expectedEffort: true, readback: heliumReadback,
            continued: true, authMode: 'official-login', model: 'gemini-helium' });
        assert.equal(report.status, 'passed');
        assert.equal(report.resumedSessionId, sessionId);
        assert.deepEqual(report.resumedConfiguration, { sessionId, model: 'gemini-helium', effort: 'medium' });
        assert.equal(report.turns.length, 2);
    }
});

test('044 historical strict replay retains API-key authentication for another model', t => {
    const report = exercise(t, { replay: true, continued: true, model: 'legacy-model' });
    assert.equal(report.status, 'passed');
    assert.equal(report.resumedSessionId, sessionId);
    assert.equal(report.resumedConfiguration, undefined);
    assert.equal(report.turns.length, 2);
});

test('044 mismatched effort or model readback prevents the resumed prompt', t => {
    for (const readback of [
        effortReadback.slice(0, 1),
        [effortReadback[0], { id: 'thought_level', currentValue: 'low' }],
        [{ id: 'model', currentValue: 'other-model' }, effortReadback[1]],
    ]) {
        const report = exercise(t, { replay: true, declared: true, expectedEffort: true, readback, continued: false });
        assert.equal(report.status, 'failed');
        assert.match(report.gaps[0], /resume effort receipt/);
        assert.equal(report.turns.length, 1);
    }
});

test('official-login rejects other cases, other models and unknown authentication modes', t => {
    assert.throws(() => exercise(t, { replay: false, authMode: 'interactive' }), error => {
        assert.match(String(error.stderr), /unsupported Antigravity authMode/);
        return true;
    });
    assert.throws(() => exercise(t, { replay: false, caseId: 'SDK-CASE-043', profile: 'main-history-read',
        authMode: 'official-login' }), error => {
        assert.match(String(error.stderr), /official login is only supported for SDK-CASE-044/);
        return true;
    });
    for (const replay of [false, true]) {
        assert.throws(() => exercise(t, { replay, authMode: 'official-login', model: 'legacy-model' }), error => {
            assert.match(String(error.stderr), /official login requires model gemini-helium/);
            return true;
        });
    }
});
