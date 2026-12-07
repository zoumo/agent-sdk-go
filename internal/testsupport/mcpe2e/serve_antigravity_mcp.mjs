import { createServer } from 'node:http';
import { pathToFileURL } from 'node:url';

const [fixturePath, auditPath, protocolMode = 'dual'] = process.argv.slice(2);
const { mcpFixture } = await import(pathToFileURL(fixturePath));
const handle = mcpFixture(auditPath, 'http', protocolMode);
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
        if (result === undefined) {
            response.writeHead(202).end();
        } else {
            response.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result));
        }
    } catch {
        response.writeHead(400).end();
    }
});
server.listen(0, '127.0.0.1', () => {
    process.stdout.write(`http://127.0.0.1:${server.address().port}/mcp\n`);
});
process.once('SIGTERM', () => {
    server.close();
    server.closeAllConnections();
});
