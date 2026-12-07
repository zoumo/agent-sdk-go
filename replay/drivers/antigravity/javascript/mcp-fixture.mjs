import { randomBytes } from 'node:crypto';
import { realpathSync, writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';

const protocolVersion = '2026-07-28';
const protocolMeta = 'io.modelcontextprotocol/protocolVersion';

function requestedVersion(request) {
    return request.params?._meta?.[protocolMeta] ?? request.params?.protocolVersion;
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

export function mcpFixture(auditPath, transport, protocolMode = 'dual') {
    const tokenCase = Boolean(transport);
    const modernOnly = protocolMode === 'modern';
    const marker = tokenCase ? 'REPLAY_' + randomBytes(16).toString('hex') : 'saffron 327';
    const tool = tokenCase ? 'replay_token' : 'read_marker';
    const properties = tokenCase ? {} : { nonce: { type: 'string' } };
    const evidence = {
        protocolVersion,
        transport,
        firstMethod: undefined,
        firstProtocolVersion: undefined,
        callProtocolVersion: undefined,
        marker,
    };
    return (request, headers = {}) => {
        const { id, method, params } = request;
        if (id === undefined) return undefined;
        const version = requestedVersion(request);
        const modern = version === protocolVersion;
        if (tokenCase && transport === 'http' && modern && !modernHeaders(request, headers)) {
            throw new Error('invalid modern MCP headers');
        }
        if (tokenCase && evidence.firstMethod === undefined) {
            evidence.firstMethod = method;
            evidence.firstProtocolVersion = version;
        }

        const response = { jsonrpc: '2.0', id };
        const complete = modern ? { resultType: 'complete' } : {};
        switch (method) {
        case 'server/discover':
            if (!tokenCase || !modern) {
                response.error = { code: -32601, message: 'server/discover requires the modern replay-token fixture' };
                break;
            }
            response.result = {
                ...complete,
                supportedVersions: [protocolVersion],
                capabilities: { tools: {} },
                ttlMs: 0,
                cacheScope: 'public',
                _meta: { 'io.modelcontextprotocol/serverInfo': { name: 'fixture', version: '1' } },
            };
            break;
        case 'initialize':
            if (modernOnly || params.protocolVersion === protocolVersion) {
                response.error = {
                    code: -32022,
                    message: 'Unsupported protocol version',
                    data: { requested: params.protocolVersion, supported: [protocolVersion] },
                };
                break;
            }
            response.result = {
                protocolVersion: params.protocolVersion,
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
            if (tokenCase && transport === 'stdio') {
                writeFileSync(auditPath + '.ready', 'tools/list\n', { mode: 0o600 });
            }
            response.result = {
                ...complete,
                tools: [{
                    name: tool,
                    description: tokenCase ? 'Read the token for this execution.'
                        : 'Read the synthetic marker for the supplied nonce.',
                    inputSchema: {
                        type: 'object',
                        properties,
                        required: Object.keys(properties),
                        additionalProperties: false,
                    },
                }],
                ...(modern ? { ttlMs: 0 } : {}),
            };
            break;
        case 'tools/call': {
            if (modernOnly && !modern) {
                response.error = {
                    code: -32022,
                    message: 'Unsupported protocol version',
                    data: { requested: version ?? null, supported: [protocolVersion] },
                };
                break;
            }
            const { name, arguments: args = {} } = params;
            const validArgs = tokenCase ? Object.keys(args).length === 0
                : args.nonce === 'orchid-7' && Object.keys(args).length === 1;
            if (name !== tool || !validArgs) {
                response.error = { code: -32602, message: 'Unexpected fixture tool or arguments' };
                break;
            }
            if (tokenCase) evidence.callProtocolVersion = modern ? version : undefined;
            const call = { jsonrpc: request.jsonrpc, id, method, params: { name, arguments: args } };
            const receipt = JSON.stringify({
                request: call,
                marker,
                ...(tokenCase ? { transport } : {}),
                ...(tokenCase && modern ? { evidence: { ...evidence } } : {}),
            });
            response.result = {
                ...complete,
                content: [{ type: 'text', text: receipt }],
            };
            // A second call fails instead of replacing the first exchange.
            writeFileSync(auditPath, JSON.stringify({
                request,
                response,
                ...(tokenCase ? { evidence: { ...evidence } } : {}),
            }) + '\n', { flag: 'wx', mode: 0o600 });
            break;
        }
        case 'ping':
            response.result = complete;
            break;
        default:
            response.error = { code: -32601, message: 'Unexpected fixture method' };
        }
        return response;
    };
}

if (process.argv[1] && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
    const [auditPath, mode, protocolMode] = process.argv.slice(2);
    const handle = mcpFixture(auditPath, mode === 'replay-token' ? 'stdio' : undefined, protocolMode);
    const input = createInterface({ input: process.stdin, crlfDelay: Infinity });
    for await (const line of input) {
        const response = handle(JSON.parse(line));
        if (response) process.stdout.write(JSON.stringify(response) + '\n');
    }
}
