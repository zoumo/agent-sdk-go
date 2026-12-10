import { constants, copyFileSync, existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { isDeepStrictEqual } from 'node:util';

const marker = 'saffron 327';
const nonce = 'orchid-7';

export function fixtureTool(update, name) {
    return update?.name === 'mcp_fixture_' + name || update?.name === 'call_mcp_tool';
}

export function fixtureCall(update, name, args) {
    if (!fixtureTool(update, name)) return false;
    const input = update.rawInput ?? update.args ?? {};
    if (update.name === 'call_mcp_tool') {
        return input.ServerName === 'fixture' && input.ToolName === name && isDeepStrictEqual(input.Arguments, args);
    }
    const { toolSummary, ...actual } = input;
    return isDeepStrictEqual(actual, args);
}

export const mcpProfiles = {
    'SDK-CASE-007': 'fixture-tools',
    'SDK-CASE-039': 'mcp-tool-approval',
};

function check(condition, description) {
    if (!condition) throw new Error(description);
}

export function applicationMCP(runtime, cwd) {
    const file = '.replay-mcp-fixture.mjs';
    const audit = '.replay-mcp-audit.json';
    const auditPath = join(runtime.workspace, audit);
    return {
        auditPath,
        install() {
            if (runtime.replay) return;
            check(!existsSync(auditPath), 'MCP fixture audit already exists');
            copyFileSync(new URL('./mcp-fixture.mjs', import.meta.url), join(runtime.workspace, file), constants.COPYFILE_EXCL);
        },
        server: { name: 'fixture', command: 'node', args: [join(cwd, file), join(cwd, audit)], env: [] },
    };
}

export async function runApplicationMCP(peer, id, plan, runtime, fixture, report, expect) {
    const approvalRequired = plan.caseId === 'SDK-CASE-039';
    report.applicationToolPath = 'MCPServers';
    let textAfterResult = '';
    const turn = await peer.prompt(id, plan.prompts[0], {
        decision: 'allow_once',
        onPermission: ({ id: requestId, params, choice }) => {
            const call = params.toolCall;
            check(params.sessionId === id && fixtureCall(call, 'read_marker', { nonce }) && call.toolCallId,
                'permission does not identify the root MCP fixture call');
            check(runtime.replay || !existsSync(fixture.auditPath), 'MCP call reached the application before approval');
            report.approval = { requestId, sessionId: params.sessionId, toolCallId: call.toolCallId, optionId: choice.optionId };
        },
        onText: (text, tools) => {
            if ([...tools.values()].some(tool => fixtureCall(tool, 'read_marker', { nonce }) && tool.status === 'completed')) {
                textAfterResult += text;
            }
        },
    });
    check(turn.tools.size === 1, 'expected exactly one ACP tool call');
    const [toolId, tool] = turn.tools.entries().next().value;
    check(typeof toolId === 'string' && toolId !== '' && fixtureCall(tool, 'read_marker', { nonce })
        && tool.status === 'completed', 'ACP MCP fixture call did not complete');
    check((!approvalRequired || report.approval) && (!report.approval || report.approval.toolCallId === toolId),
        'missing or mismatched root MCP approval');
    const receipt = JSON.parse(tool.rawOutput);
    const { request } = receipt;
    check((typeof request?.id === 'string' && request.id !== '' || Number.isSafeInteger(request?.id))
        && isDeepStrictEqual(receipt, {
            request: { jsonrpc: '2.0', id: request.id, method: 'tools/call', params: { name: 'read_marker', arguments: { nonce } } },
            marker,
        }),
        'ACP tool output does not carry the expected MCP tools/call receipt');
    const content = { type: 'text', text: tool.rawOutput };
    check(tool.content?.some(block => block.type === 'content' && isDeepStrictEqual(block.content, content)),
        'ACP tool result content omitted the MCP receipt');
    if (!runtime.replay) {
        const audit = JSON.parse(readFileSync(fixture.auditPath, 'utf8'));
        const { jsonrpc, id: mcpId, method, params } = audit.request;
        const { name, arguments: args, _meta: meta } = params;
        const modern = meta?.['io.modelcontextprotocol/protocolVersion'] === '2026-07-28';
        const response = { jsonrpc: '2.0', id: request.id,
            result: { ...(modern && { resultType: 'complete' }), content: [content] } };
        check(isDeepStrictEqual({ jsonrpc, id: mcpId, method, params: { name, arguments: args } }, request)
            && isDeepStrictEqual(audit.response, response), 'MCP fixture exchange does not match the ACP tool result');
        if (approvalRequired) {
            check(meta?.['antigravity.google/conversation_id'] === id
                && meta['antigravity.google/root_conversation_id'] === id, 'MCP fixture call did not belong to the root session');
            report.mcpRootVerified = true;
        }
        report.mcpExchange = { request, response };
    }
    report.mcpRequest = request;
    report.toolCallId = toolId;
    expect(turn, 'end_turn');
    check(textAfterResult.trim() === marker, 'assistant did not return the marker after the tool result');
    if (approvalRequired) {
        const followup = await peer.prompt(id, plan.prompts[1]);
        check(followup.tools.size === 0, 'follow-up unexpectedly used tools');
        expect(followup, 'end_turn', marker);
    }
}
