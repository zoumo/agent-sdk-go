import { join, resolve } from 'node:path';

const optionId = 'thought_level';

function currentValue(options) {
    return options?.find(option => option.id === optionId)?.currentValue;
}

export async function runHeldFileApproval(peer, sessionId, prompt, runtime, report) {
    const cwd = runtime.replay ? runtime.recordedWorkspace : runtime.workspace;
    const expected = join(cwd, 'numbers.txt');
    const event = Promise.withResolvers();
    let approval;
    let observed;
    const setEffort = async value => {
        const reply = await peer.request('session/set_config_option', { sessionId, configId: optionId, value });
        if (currentValue(reply.configOptions) !== value) throw new Error('peer did not acknowledge the effort setting ' + value);
        return currentValue(reply.configOptions);
    };
    const readsFixture = tool => {
        const input = tool?.rawInput ?? tool?.args;
        return tool?.name === 'read_file' && tool.kind === 'read'
            && typeof input?.Path === 'string' && resolve(cwd, input.Path) === expected;
    };
    const turn = await peer.prompt(sessionId, prompt, {
        decision: 'allow_once',
        onUpdate(update) {
            if (approval && update.sessionUpdate === 'config_option_update' && currentValue(update.configOptions) === 'high') {
                event.resolve({ sessionUpdate: update.sessionUpdate, id: optionId, currentValue: 'high' });
            }
        },
        async onPermission({ id, params: { toolCall }, choice: option }) {
            if (!toolCall?.toolCallId || toolCall.status !== 'pending' || !readsFixture(toolCall)) {
                throw new Error('unexpected native file read approval');
            }
            approval = { requestId: id, toolCallId: toolCall.toolCallId, optionId: option.optionId };
            await setEffort('high');

            let timer;
            try {
                const deadline = new Promise((_resolve, reject) => {
                    timer = setTimeout(() => reject(new Error('native effort event did not arrive while the approval was pending')), 10000);
                });
                observed = await Promise.race([event.promise, deadline]);
            } finally {
                clearTimeout(timer);
            }
            // Send a new request after observing the event caused by the first change.
            const current = await setEffort('medium');
            report.heldApproval = { ...approval, event: observed, control: { id: optionId, currentValue: current } };
        },
    });
    report.turns.push({ stopReason: turn.stopReason, text: turn.text });
    if (!turn.answered || !report.heldApproval || turn.tools.size !== 1 || turn.stopReason !== 'end_turn') {
        throw new Error('held approval did not complete');
    }
    const tool = turn.tools.get(approval.toolCallId);
    const output = String(tool.rawOutput).trim();
    const numbers = output.includes('1: 7\n2: 11') || output === 'Showing lines 1-2 of 2\n7\n11';
    if (!readsFixture(tool) || tool.status !== 'completed' || !numbers) {
        throw new Error('approved native read did not return the two fixture integers');
    }
    report.heldApproval.toolStatus = tool.status;
}
