import assert from 'node:assert/strict';
import { test } from 'node:test';
import { assertFailedTurn } from './admission.mjs';

const prompt = 'Reply only TEST065.';
const errorBody = { message: 'fixture065_model_rejected', type: 'invalid_request_error', code: 'invalid_request' };
const errorMessage = '400: ' + JSON.stringify(errorBody);

function turn() {
    const assistant = () => ({
        role: 'assistant', stopReason: 'error', model: 'group/free-worker', provider: 'fixture065', errorMessage,
    });
    return [
        { type: 'agent_start' },
        { type: 'turn_start' },
        { type: 'message_end', message: { role: 'user', content: prompt } },
        { type: 'message_end', message: assistant() },
        { type: 'turn_end', message: assistant() },
        { type: 'agent_end', messages: [assistant()] },
    ];
}

test('accepts the recorded Pi model failure through agent settlement', () => {
    assertFailedTurn(turn(), { aborted: false }, prompt);
});

test('rejects a different model error in any terminal receipt', () => {
    const mutations = [
        { errorMessage: '400: ' + JSON.stringify({ ...errorBody, message: 'unrelated_fixture065_model_rejected_temporary' }) },
        { errorMessage: '503: ' + JSON.stringify(errorBody) },
        { errorMessage: '400: ' + JSON.stringify({ ...errorBody, code: 'different_code' }) },
        { errorMessage: errorMessage + ' trailing text' },
        { model: 'group/other' },
        { provider: 'other' },
    ];
    for (const mutation of mutations) {
        for (const index of [3, 4, 5]) {
            const events = turn();
            Object.assign(events[index].message ?? events[index].messages[0], mutation);
            assert.throws(() => assertFailedTurn(events, { aborted: false }, prompt), /terminal lacks the native model error/);
        }
    }
});

test('requires the final assistant receipt and an unaborted settlement', () => {
    const events = turn();
    assert.throws(() => assertFailedTurn(events, { aborted: true }, prompt), /uninterrupted failed main turn/);
    events[5].messages = [];
    assert.throws(() => assertFailedTurn(events, { aborted: false }, prompt), /terminal lacks the native model error/);
});
