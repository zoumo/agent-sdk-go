import { writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';

const [auditPath] = process.argv.slice(2);
const input = createInterface({ input: process.stdin, crlfDelay: Infinity });

for await (const line of input) {
    const request = JSON.parse(line);
    const { id, method, params } = request;
    if (id === undefined) continue;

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
        response.result = { tools: [{
            name: 'read_marker',
            description: 'Read the synthetic marker for the supplied nonce.',
            inputSchema: {
                type: 'object',
                properties: { nonce: { type: 'string' } },
                required: ['nonce'],
                additionalProperties: false,
            },
        }] };
        break;
    case 'tools/call': {
        const { name, arguments: args } = params;
        if (name !== 'read_marker' || args?.nonce !== 'orchid-7' || Object.keys(args).length !== 1) {
            response.error = { code: -32602, message: 'Unexpected fixture tool or nonce' };
            break;
        }
        // The model only sees the MCP identity and synthetic input. Keep
        // AGY's execution paths and progress metadata in the private audit.
        const call = { jsonrpc: request.jsonrpc, id, method, params: { name, arguments: args } };
        const receipt = JSON.stringify({ request: call, marker: 'saffron 327' });
        response.result = { content: [{ type: 'text', text: receipt }] };
        writeFileSync(auditPath, JSON.stringify({ request, response }) + '\n', { flag: 'wx', mode: 0o600 });
        break;
    }
    case 'ping':
        response.result = {};
        break;
    default:
        response.error = { code: -32601, message: 'Unexpected fixture method' };
    }
    process.stdout.write(JSON.stringify(response) + '\n');
}
