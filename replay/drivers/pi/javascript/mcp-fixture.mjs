import { writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';

export function fixtureReply(request, token, called) {
    const { id, method, params } = request;
    if (id === undefined) return;
    const reply = { jsonrpc: '2.0', id };
    switch (method) {
    case 'initialize':
        reply.result = {
            protocolVersion: params.protocolVersion,
            capabilities: { tools: {} },
            serverInfo: { name: 'pi-replay-fixture', version: '1' },
        };
        break;
    case 'tools/list':
        reply.result = { tools: [{
            name: 'replay_token',
            description: 'Return the token for this replay fixture.',
            inputSchema: { type: 'object', properties: {}, additionalProperties: false },
        }] };
        break;
    case 'tools/call':
        if (params?.name !== 'replay_token' || Object.keys(params.arguments ?? {}).length !== 0) {
            reply.error = { code: -32602, message: 'Unexpected fixture tool or arguments' };
        } else {
            called();
            reply.result = { content: [{ type: 'text', text: token }] };
        }
        break;
    case 'ping':
        reply.result = {};
        break;
    default:
        reply.error = { code: -32601, message: 'Unexpected fixture method' };
    }
    return reply;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const [token, audit] = process.argv.slice(2);
    for await (const line of createInterface({ input: process.stdin, crlfDelay: Infinity })) {
        const reply = fixtureReply(JSON.parse(line), token, () => {
            writeFileSync(audit, JSON.stringify({ transport: 'stdio', token }), { flag: 'wx', mode: 0o600 });
        });
        if (reply) process.stdout.write(JSON.stringify(reply) + '\n');
    }
}
