import { lstatSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

export const fileApprovalCases = {
    'SDK-CASE-008': 'approval',
    'SDK-CASE-009': 'approval',
};

export async function runFileApproval(caseId, peer, sessionId, prompt, runtime, report) {
    const allow = caseId === 'SDK-CASE-009';
    const decision = allow ? 'allow_once' : 'reject_once';
    const filename = allow ? 'approved.txt' : 'denied.txt';
    const content = allow ? 'SYNTHETIC_APPROVED' : 'denied';
    const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    const target = join(cwd, filename);
    const disk = () => lstatSync(target, { throwIfNoEntry: false });
    if (!runtime.replay && disk()) throw new Error('file approval target already exists');

    const matchesWrite = tool => {
        const input = tool?.rawInput ?? tool?.args;
        return tool?.name === 'write_file' && tool.kind === 'edit'
            && typeof input?.Path === 'string' && resolve(cwd, input.Path) === target
            && input.Content === content && input.Overwrite === false;
    };
    let approval;
    const turn = await peer.prompt(sessionId, prompt, {
        decision,
        onPermission({ id, params: { toolCall }, choice: option }) {
            if (!toolCall?.toolCallId || toolCall.status !== 'pending' || !matchesWrite(toolCall)) {
                throw new Error('unexpected native file approval tool, path or content');
            }
            if (!runtime.replay && disk()) throw new Error('file exists before answering its approval');
            approval = { requestId: id, toolCallId: toolCall.toolCallId, optionId: option.optionId, decision };
        },
    });
    report.turns.push({ stopReason: turn.stopReason, text: turn.text });
    if (!turn.answered || !approval || turn.tools.size !== 1) {
        throw new Error('expected one native file approval and tool result');
    }
    const tool = turn.tools.get(approval.toolCallId);
    const terminal = allow ? ['completed'] : ['failed', 'declined'];
    if (!matchesWrite(tool) || !terminal.includes(tool.status)) {
        throw new Error('original file approval tool did not reach the expected terminal status');
    }
    if (!allow && tool.status === 'failed'
        && (typeof tool.rawOutput !== 'string' || !tool.rawOutput.includes('user denied permission'))) {
        throw new Error('file tool did not report the permission denial');
    }
    const diff = tool.content?.find(block => block.type === 'diff' && typeof block.path === 'string'
        && resolve(cwd, block.path) === target && block.newText === content);
    if (allow && !diff) throw new Error('approved file tool did not return the expected diff');
    report.fileApproval = { ...approval, filename, toolStatus: tool.status, diff };
    if (!runtime.replay) {
        const stat = disk();
        if (allow) {
            if (!stat?.isFile() || !readFileSync(target).equals(Buffer.from(content))) {
                throw new Error('approved file bytes differ from the requested content');
            }
            report.fileApproval.disk = { existsBeforeDecision: false, exists: true, content };
        } else {
            if (stat) throw new Error('rejected file exists');
            report.fileApproval.disk = { existsBeforeDecision: false, exists: false };
        }
    }
    if (turn.stopReason !== 'end_turn') throw new Error('file approval prompt did not end normally');
}
