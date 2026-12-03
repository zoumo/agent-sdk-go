"""Single-tool MCP fixture for Codex stdio and Streamable HTTP admission."""

import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

transport, token, calls, *ready = sys.argv[1:]


def respond(request):
    if "id" not in request:
        return None
    method = request.get("method")
    params = request.get("params") or {}
    response = {"jsonrpc": "2.0", "id": request["id"]}
    if method == "initialize":
        response["result"] = {
            "protocolVersion": params["protocolVersion"],
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "admission_fixture", "version": "1"},
        }
    elif method == "tools/list":
        response["result"] = {"tools": [{
            "name": "replay_token",
            "description": "Return the synthetic token for this execution.",
            "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
            "annotations": {"readOnlyHint": True},
        }]}
    elif method == "tools/call" and params.get("name") == "replay_token" and params.get("arguments") in ({}, None):
        with open(calls, "a", encoding="utf-8") as receipt:
            receipt.write(token + "\n")
        response["result"] = {"content": [{"type": "text", "text": token}]}
    elif method == "ping":
        response["result"] = {}
    else:
        response["error"] = {"code": -32601, "message": "Unexpected fixture request"}
    return response


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_error(405)

    def do_POST(self):
        if self.path != "/mcp":
            self.send_error(404)
            return
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 65536:
                raise ValueError("invalid request size")
            response = respond(json.loads(self.rfile.read(size)))
        except (ValueError, KeyError, TypeError, AttributeError):
            self.send_error(400)
            return
        if response is None:
            self.send_response(202)
            self.end_headers()
            return
        body = json.dumps(response).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


if transport == "stdio":
    for line in sys.stdin:
        result = respond(json.loads(line))
        if result is not None:
            print(json.dumps(result), flush=True)
elif transport == "http":
    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        address = Path(ready[0])
        staged = address.with_suffix(".pending")
        staged.write_text(f"http://127.0.0.1:{server.server_port}/mcp", encoding="utf-8")
        staged.replace(address)
        server.serve_forever()
else:
    raise ValueError("unknown transport")
