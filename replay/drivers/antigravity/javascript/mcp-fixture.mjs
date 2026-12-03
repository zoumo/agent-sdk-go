import { randomBytes } from 'node:crypto';
import { realpathSync, writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';

export function mcpFixture(auditPath, transport) {
    const tokenCase = Boolean(transport);
    const marker = tokenCase ? 'REPLAY_' + randomBytes(16).toString('hex') : 'saffron 327';
    const tool = tokenCase ? 'replay_token' : 'read_marker';
    const properties = tokenCase ? {} : { nonce: { type: 'string' } };
    return request => {
        const { id, method, params } = request;
        if (id === undefined) return undefined;

        const response = { jsonrpc: '2.0', id };
        switch (method) {
        case 'initialize':
            response.result = {
                protocolVersion: params.protocolVersion,
                capabilities: { tools: {} },
                serverInfo: { name: 'fixture', version: '1' },
            };
            break;
        case 'tools/list':
            if (transport === 'stdio') writeFileSync(auditPath + '.ready', 'tools/list\n', { mode: 0o600 });
            response.result = { tools: [{
                name: tool,
                description: tokenCase ? 'Read the token for this execution.' : 'Read the synthetic marker for the supplied nonce.',
                inputSchema: {
                    type: 'object',
                    properties,
                    required: Object.keys(properties),
                    additionalProperties: false,
                },
            }] };
            break;
        case 'tools/call': {
            const { name, arguments: args = {} } = params;
            const validArgs = tokenCase ? Object.keys(args).length === 0
                : args.nonce === 'orchid-7' && Object.keys(args).length === 1;
            if (name !== tool || !validArgs) {
                response.error = { code: -32602, message: 'Unexpected fixture tool or arguments' };
                break;
            }
            const call = { jsonrpc: request.jsonrpc, id, method, params: { name, arguments: args } };
            const receipt = JSON.stringify({ request: call, marker, ...(tokenCase ? { transport } : {}) });
            response.result = { content: [{ type: 'text', text: receipt }] };
            // A second call fails instead of replacing the first exchange.
            writeFileSync(auditPath, JSON.stringify({ request, response }) + '\n', { flag: 'wx', mode: 0o600 });
            break;
        }
        case 'ping':
            response.result = {};
            break;
        default:
            response.error = { code: -32601, message: 'Unexpected fixture method' };
        }
        return response;
    };
}

if (process.argv[1] && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
    const [auditPath, mode] = process.argv.slice(2);
    const handle = mcpFixture(auditPath, mode === 'replay-token' ? 'stdio' : undefined);
    const input = createInterface({ input: process.stdin, crlfDelay: Infinity });
    for await (const line of input) {
        const response = handle(JSON.parse(line));
        if (response) process.stdout.write(JSON.stringify(response) + '\n');
    }
}
