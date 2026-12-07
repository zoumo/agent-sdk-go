import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { pathToFileURL } from "node:url";

const directory = mkdtempSync(join(tmpdir(), "pi-extension-test-"));
const extension = pathToFileURL(join(directory, "session.ts"));
after(() => rmSync(directory, { recursive: true, force: true }));
copyFileSync(new URL("./session.ts", import.meta.url), extension);
writeFileSync(join(directory, "session.json"), "{}");

function stub(source) {
	return { url: `data:text/javascript,${encodeURIComponent(source)}`, shortCircuit: true };
}

registerHooks({
	resolve(specifier, context, nextResolve) {
		if (specifier === "@earendil-works/pi-coding-agent") {
			const version = new URL(context.parentURL).searchParams.get("version");
			return stub(`export const VERSION = ${JSON.stringify(version)}; export function createBashToolDefinition() {}`);
		}
		if (specifier === "typebox") return stub("export const Type = {};");
		return nextResolve(specifier, context);
	},
});

for (const [version, expected] of [
	["0.99.99", false],
	["1.5.99", false],
	["1.6.0-rc.1", false],
	["1.6.0", true],
	["1.6.0+07.build", true],
	["1.6.10", true],
	["1.8.0", true],
	["1.10.0", true],
	["2.0.0-rc.1", true],
	["10.0.0", true],
	["1.8", false],
	["1.08.0", false],
	["1.8.0-rc.01", false],
	["1.8.0+", false],
	["latest", false],
]) {
	test(`Pi version ${version} ${expected ? "registers ready" : "is rejected"}`, async () => {
		const url = new URL(extension);
		url.searchParams.set("version", version);
		const { default: initialize } = await import(url);
		const registered = [];
		const pi = {
			getActiveTools: () => [],
			on(event, run) {
				assert.equal(event, "session_start");
				run();
			},
			registerCommand(name) {
				registered.push(name);
			},
		};
		if (expected) {
			initialize(pi);
			assert.deepEqual(registered, ["agent-sdk-session-ready"]);
		} else {
			assert.throws(() => initialize(pi), {
				message: `The SDK session extension requires Pi >= 1.6.0, got ${JSON.stringify(version)}`,
			});
			assert.deepEqual(registered, []);
		}
	});
}

test("MCP registrations preserve the modern protocol and resolved credentials", async () => {
	const mcpServers = [
		{
			name: "local",
			config: { type: "stdio", protocol: "2026-07-28", command: "fixture-mcp", args: ["--stdio"], env: { VALUE: "literal-$$value" } },
		},
		{
			name: "remote",
			config: {
				type: "http", protocol: "2026-07-28", url: "https://example.invalid/mcp",
				headers: { "X-Probe": "fixture", "X-Token": "${FIXTURE_TOKEN}" },
			},
		},
	];
	writeFileSync(join(directory, "session.json"), JSON.stringify({ mcpServers }));
	const url = new URL(extension);
	url.searchParams.set("version", "1.8.0");
	url.searchParams.set("mcp", "modern");
	const { default: initialize } = await import(url);
	const registered = [];
	const pi = {
		getActiveTools: () => [],
		on(event, run) {
			assert.equal(event, "session_start");
			run();
		},
		registerCommand() {},
		registerMcpServer(name, config) {
			registered.push({ name, config });
		},
	};
	initialize(pi);
	assert.deepEqual(registered, mcpServers);
});
