const { randomBytes } = require('node:crypto');
const { appendFileSync } = require('node:fs');
const { createServer } = require('node:http');
const { createInterface } = require('node:readline');

const [transport, receipt] = process.argv.slice(2);
const marker = 'REPLAY_MCP_' + randomBytes(16).toString('hex');
const tool = 'replay_token';

function reply(request) {
    if (!('id' in request)) return;
    const response = { jsonrpc: '2.0', id: request.id };
    switch (request.method) {
        case 'initialize':
            response.result = { protocolVersion: request.params.protocolVersion, capabilities: { tools: {} },
                serverInfo: { name: 'fixture', version: '1' } };
            break;
        case 'tools/list':
            response.result = { tools: [{ name: tool, description: 'Return the synthetic token for this test.',
                inputSchema: { type: 'object', properties: {}, additionalProperties: false } }] };
            break;
        case 'tools/call':
            if (request.params?.name === tool && Object.keys(request.params.arguments ?? {}).length === 0) {
                appendFileSync(receipt, JSON.stringify({ transport, tool, marker }) + '\n', { mode: 0o600 });
                response.result = { content: [{ type: 'text', text: marker }] };
            } else {
                response.error = { code: -32602, message: 'Unexpected fixture tool or arguments' };
            }
            break;
        case 'ping':
            response.result = {};
            break;
        default:
            response.error = { code: -32601, message: 'Unexpected fixture method' };
    }
    return response;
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
            const result = reply(JSON.parse(body));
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
