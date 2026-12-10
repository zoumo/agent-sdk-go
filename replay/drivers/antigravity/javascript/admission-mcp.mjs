import { constants, copyFileSync, createReadStream, existsSync, readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { isDeepStrictEqual } from 'node:util';
import { setTimeout as delay } from 'node:timers/promises';
import { mcpFixture } from './mcp-fixture.mjs';
import { fixtureCall, fixtureTool } from './mcp.mjs';

function check(condition, description) {
    if (!condition) throw new Error(description);
}

async function recordedHTTPURL(raw) {
    const input = createInterface({ input: createReadStream(join(raw, 'raw.jsonl')), crlfDelay: Infinity });
    let address;
    for await (const line of input) {
        const { direction, wire } = JSON.parse(line);
        if (direction !== 'c2s' || wire.method !== 'session/new') continue;
        const servers = wire.params.mcpServers;
        check(!address && servers?.length === 1 && servers[0].name === 'fixture' && servers[0].type === 'http',
            'expected one recorded HTTP fixture configuration');
        address = servers[0].url;
    }
    check(/^http:\/\/127\.0\.0\.1:[1-9][0-9]{0,4}\/mcp$/.test(address), 'invalid recorded loopback fixture URL');
    return address;
}

async function listenHTTP(audit) {
    const handle = mcpFixture(audit, 'http');
    const server = createServer(async (request, response) => {
        if (request.url !== '/mcp' || request.method !== 'POST') {
            response.writeHead(request.url === '/mcp' ? 405 : 404).end();
            return;
        }
        try {
            let body = '';
            for await (const chunk of request) {
                body += chunk;
                if (body.length > 16384) throw new Error('oversized fixture request');
            }
            const result = handle(JSON.parse(body), request.headers);
            if (result === undefined) response.writeHead(202).end();
            else response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(result));
        } catch {
            response.writeHead(400).end();
        }
    });
    await new Promise((done, reject) => {
        server.once('error', reject);
        server.listen(0, '127.0.0.1', done);
    });
    return {
        url: 'http://127.0.0.1:' + server.address().port + '/mcp',
        close: () => new Promise((done, reject) => {
            server.close(error => error ? reject(error) : done());
            server.closeAllConnections();
        }),
    };
}

export async function admissionMCP(runtime, cwd, transport) {
    const auditFile = '.replay-mcp-audit.json';
    const audit = join(runtime.workspace, auditFile);
    if (transport === 'stdio') {
        const file = '.replay-mcp-fixture.mjs';
        return {
            transport, audit,
            install() {
                if (!runtime.replay) copyFileSync(new URL('./mcp-fixture.mjs', import.meta.url),
                    join(runtime.workspace, file), constants.COPYFILE_EXCL);
            },
            server: { name: 'fixture', command: 'node', args: [join(cwd, file), join(cwd, auditFile), 'replay-token'], env: [] },
        };
    }
    // Strict replay checks the original ACP request without reconnecting to MCP.
    const http = runtime.replay ? { url: await recordedHTTPURL(runtime.raw) } : await listenHTTP(audit);
    return { transport, audit, server: { name: 'fixture', type: 'http', url: http.url, headers: [] }, close: http.close };
}

export async function runAdmissionMCP(peer, sessionId, prompt, replay, fixture, report, expect) {
    if (!replay && fixture.transport === 'stdio') {
        const deadline = Date.now() + 10000;
        while (!existsSync(fixture.audit + '.ready') && Date.now() < deadline) await delay(25);
        check(existsSync(fixture.audit + '.ready'), 'stdio fixture did not receive tools/list');
    }
    let answer = '';
    let started;
    let toolResult;
    const turn = await peer.prompt(sessionId, prompt, {
        decision: 'allow_once',
        checkPermission(call) {
            check(fixtureCall(call, 'replay_token', {}) && call.toolCallId === started,
                'permission did not identify the fixture tool');
        },
        onToolUpdate(update) {
            if (update.sessionUpdate === 'tool_call') {
                check(!started && update.toolCallId && fixtureTool(update, 'replay_token'), 'expected one fixture tool call');
                started = update.toolCallId;
            } else if (update.status === 'completed') {
                check(started && update.toolCallId === started && !toolResult, 'unexpected completed fixture tool');
                toolResult = update;
            }
        },
        onText(text) {
            if (toolResult) answer += text;
        },
    });
    check(turn.tools.size === 1 && toolResult, 'fixture execution omitted its tool call or result');
    const actual = turn.tools.get(started);
    check(fixtureCall(actual, 'replay_token', {}), 'ACP result did not identify the fixture call');
    const receipt = JSON.parse(actual.rawOutput);
    const { request, marker, transport, evidence } = receipt;
    const modern = evidence !== undefined;
    if (modern) {
        check(evidence.protocolVersion === '2026-07-28' && evidence.transport === transport
            && evidence.marker === marker && typeof evidence.firstMethod === 'string'
            && evidence.firstMethod !== '' && evidence.firstMethod !== 'initialize'
            && evidence.firstProtocolVersion === '2026-07-28'
            && evidence.callProtocolVersion === '2026-07-28',
        'invalid modern MCP receipt evidence');
    } else if (!replay) {
        throw new Error('live MCP fixture did not record modern protocol evidence');
    }
    check(transport === fixture.transport && /^REPLAY_[0-9a-f]{32}$/.test(marker) && !prompt.includes(marker)
        && (typeof request?.id === 'string' && request.id !== '' || Number.isSafeInteger(request?.id))
        && isDeepStrictEqual(request, {
            jsonrpc: '2.0', id: request.id, method: 'tools/call', params: { name: 'replay_token', arguments: {} },
        }), 'invalid fixture tools/call receipt');
    const content = { type: 'text', text: actual.rawOutput };
    check(actual.content?.some(block => block.type === 'content' && isDeepStrictEqual(block.content, content)),
        'ACP result omitted the matching fixture receipt');
    if (!replay) {
        const audit = JSON.parse(readFileSync(fixture.audit, 'utf8'));
        const { jsonrpc, id, method, params } = audit.request;
        const expected = modern
            ? { jsonrpc, id, result: { resultType: 'complete', content: [content] } }
            : { jsonrpc, id, result: { content: [content] } };
        check(isDeepStrictEqual(request, { jsonrpc, id, method, params: { name: params.name, arguments: params.arguments ?? {} } })
            && isDeepStrictEqual(audit.response, expected)
            && (!modern || isDeepStrictEqual(audit.evidence, evidence)),
            'MCP fixture exchange does not match the ACP tool result');
        report.mcpExchange = { request, response: audit.response };
    }
    expect(turn, 'end_turn');
    check(answer.includes(marker), 'assistant did not return the token after the result');
    report.mcp = { transport, toolCallId: started, request, marker, ...(modern ? { evidence } : {}) };
}
