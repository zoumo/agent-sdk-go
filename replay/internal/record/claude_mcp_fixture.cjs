const { randomBytes } = require('node:crypto');
const { appendFileSync } = require('node:fs');
const { createServer } = require('node:http');
const { createInterface } = require('node:readline');

const protocolVersion = '2026-07-28';
const protocolMeta = 'io.modelcontextprotocol/protocolVersion';
const [transport, receipt, protocolMode = 'dual'] = process.argv.slice(2);
const modernOnly = protocolMode === 'modern';
const marker = 'REPLAY_MCP_' + randomBytes(16).toString('hex');
const tool = 'replay_token';
const evidence = {
    protocolVersion,
    transport,
    firstMethod: undefined,
    firstProtocolVersion: undefined,
    callProtocolVersion: undefined,
    marker,
};

function requestedVersion(request) {
    return request.params?._meta?.[protocolMeta] ?? request.params?.protocolVersion;
}

function resultType(request) {
    return requestedVersion(request) === protocolVersion ? { resultType: 'complete' } : {};
}

function reply(request) {
    if (!('id' in request)) return;
    const response = { jsonrpc: '2.0', id: request.id };
    const version = requestedVersion(request);
    const modern = version === protocolVersion;
    if (evidence.firstMethod === undefined) {
        evidence.firstMethod = request.method;
        evidence.firstProtocolVersion = requestedVersion(request);
    }
    switch (request.method) {
        case 'server/discover':
            if (requestedVersion(request) !== protocolVersion) {
                response.error = { code: -32600, message: 'server/discover requires ' + protocolVersion };
                break;
            }
            response.result = {
                resultType: 'complete',
                supportedVersions: [protocolVersion],
                capabilities: { tools: {} },
                ttlMs: 0,
                cacheScope: 'public',
                _meta: { 'io.modelcontextprotocol/serverInfo': { name: 'fixture', version: '1' } },
            };
            break;
        case 'initialize':
            if (modernOnly || request.params?.protocolVersion === protocolVersion) {
                response.error = {
                    code: -32022,
                    message: 'Unsupported protocol version',
                    data: { requested: request.params?.protocolVersion, supported: [protocolVersion] },
                };
                break;
            }
            response.result = {
                protocolVersion: request.params.protocolVersion,
                capabilities: { tools: {} },
                serverInfo: { name: 'fixture', version: '1' },
            };
            break;
        case 'tools/list':
            if (modernOnly && !modern) {
                response.error = {
                    code: -32022,
                    message: 'Unsupported protocol version',
                    data: { requested: version ?? null, supported: [protocolVersion] },
                };
                break;
            }
            response.result = {
                ...resultType(request),
                tools: [{
                    name: tool,
                    description: 'Return the synthetic token for this test.',
                    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
                }],
                ...(resultType(request).resultType ? { ttlMs: 0 } : {}),
            };
            break;
        case 'tools/call':
            if (modernOnly && !modern) {
                response.error = {
                    code: -32022,
                    message: 'Unsupported protocol version',
                    data: { requested: version ?? null, supported: [protocolVersion] },
                };
                break;
            }
            if (request.params?.name === tool && Object.keys(request.params.arguments ?? {}).length === 0) {
                evidence.callProtocolVersion = requestedVersion(request);
                appendFileSync(receipt, JSON.stringify({
                    transport,
                    tool,
                    marker,
                    ...(evidence.callProtocolVersion ? { evidence: { ...evidence } } : {}),
                }) + '\n', { mode: 0o600 });
                response.result = { ...resultType(request), content: [{ type: 'text', text: marker }] };
            } else {
                response.error = { code: -32602, message: 'Unexpected fixture tool or arguments' };
            }
            break;
        case 'ping':
            response.result = resultType(request);
            break;
        default:
            response.error = { code: -32601, message: 'Unexpected fixture method' };
    }
    return response;
}

function modernHeaders(request, headers) {
    const version = headers['mcp-protocol-version'];
    const method = headers['mcp-method'];
    const name = headers['mcp-name'];
    const contentType = headers['content-type'] ?? '';
    const accept = headers.accept ?? '';
    return version === protocolVersion && method === request.method &&
        (request.method !== 'tools/call' || name === request.params?.name) &&
        contentType.startsWith('application/json') &&
        accept.includes('application/json') && accept.includes('text/event-stream');
}

if (transport === 'stdio') {
    createInterface({ input: process.stdin }).on('line', line => {
        const response = reply(JSON.parse(line));
        if (response) process.stdout.write(JSON.stringify(response) + '\n');
    });
} else if (transport === 'http') {
    const server = createServer(async (request, response) => {
        if (request.url !== '/mcp') {
            response.writeHead(404).end();
            return;
        }
        if (request.method !== 'POST') {
            response.writeHead(405, { Allow: 'POST' }).end();
            return;
        }
        try {
            let body = '';
            for await (const chunk of request) {
                body += chunk;
                if (body.length > 16384) {
                    response.writeHead(413).end();
                    return;
                }
            }
            const parsed = JSON.parse(body);
            if (requestedVersion(parsed) === protocolVersion && !modernHeaders(parsed, request.headers)) {
                response.writeHead(400, { 'Content-Type': 'application/json' }).end(JSON.stringify({
                    jsonrpc: '2.0',
                    id: parsed.id,
                    error: { code: -32600, message: 'Invalid modern MCP headers' },
                }));
                return;
            }
            const result = reply(parsed);
            if (result) response.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result));
            else response.writeHead(202).end();
        } catch {
            response.writeHead(400).end();
        }
    });
    process.once('SIGTERM', () => {
        server.close();
        server.closeAllConnections();
    });
    server.listen(0, '127.0.0.1', () => {
        process.stdout.write(`http://127.0.0.1:${server.address().port}/mcp\n`);
    });
} else {
    throw new Error('Unknown Claude MCP fixture transport');
}
