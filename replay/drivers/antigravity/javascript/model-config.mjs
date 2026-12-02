import { RPCError } from './peer.mjs';

const cases = {
    'SDK-CASE-021': { profile: 'structured-input', expected: ['ACP_MODEL_SELECTED'] },
    'SDK-CASE-022': { profile: 'configuration-timing', expected: ['Ready', 'Done'], switchBefore: 0 },
    'SDK-CASE-023': { profile: 'structured-input', expected: ['Ready', 'Done'], switchBefore: 1 },
    'SDK-CASE-024': { profile: 'structured-input', expected: ['ACP_ACTIVE_TURN_DONE'], active: true },
    'SDK-CASE-027': { profile: 'structured-input', expected: ['Ready', 'Done'], effort: true },
};

export function modelConfigCase(caseId) {
    return Object.hasOwn(cases, caseId) ? cases[caseId] : undefined;
}

export function modelConfigOptions(plan, scenario) {
    const switching = scenario.active || scenario.switchBefore !== undefined;
    const startModel = switching ? plan.initialModel : plan.model;
    if (typeof startModel !== 'string' || !startModel || (switching && startModel === plan.model)) {
        throw new Error('model-change recording needs distinct native --initial-model and --model values');
    }
    const { effort, targetEffort } = plan.scenario.parameters ?? {};
    if (scenario.effort && (typeof effort !== 'string' || !effort || typeof targetEffort !== 'string'
        || !targetEffort || effort === targetEffort)) {
        throw new Error('effort recording needs two distinct native thought_level values');
    }
    return { startModel, effort, targetEffort };
}

function configValue(response, id) {
    return response?.configOptions?.find(option => option.id === id)?.currentValue;
}

function modelState(response) {
    return {
        currentModelId: response?.models?.currentModelId,
        currentValue: configValue(response, 'model'),
    };
}

function offeredValues(response, id) {
    const choices = response?.configOptions?.find(option => option.id === id)?.options ?? [];
    return choices.flatMap(choice => choice.options ?? [choice]).map(choice => choice.value);
}

function isActiveModelTurnStop(reason) {
    return ['end_turn', 'max_tokens', 'max_turn_requests', 'refusal', 'cancelled'].includes(reason);
}

export async function runModelConfig(plan, scenario, report, peer, sessionId, attached) {
    const { startModel, effort, targetEffort } = modelConfigOptions(plan, scenario);
    report.sessionId = sessionId;
    const configuration = report.configuration = { opened: modelState(attached), changes: [] };
    let appliedEffort;
    peer.onSessionUpdate = params => {
        if (params.sessionId !== sessionId || params.update.sessionUpdate !== 'config_option_update') return;
        const value = configValue(params.update, 'thought_level');
        if (value !== undefined) {
            const model = configValue(params.update, 'model') ?? appliedEffort?.model;
            appliedEffort = { value, model, source: 'session/update' };
        }
    };

    async function set(configId, value, phase, active = false) {
        const change = { configId, value, phase, outcome: 'requested' };
        configuration.changes.push(change);
        let response;
        try {
            response = await peer.request('session/set_config_option', { sessionId, configId, value });
        } catch (error) {
            if (!(error instanceof RPCError)) throw error;
            Object.assign(change, { outcome: 'rejected', errorCode: error.code });
            if (!active) throw error;
            return;
        }
        const observed = configValue(response, configId);
        Object.assign(change, { outcome: 'accepted', currentValue: observed, model: modelState(response) });
        if (observed !== value && (!active || (observed !== undefined && observed !== startModel))) {
            throw new Error('ACP did not confirm the requested ' + configId);
        }
        return response;
    }

    async function setEffort(value, phase) {
        const response = await set('thought_level', value, phase);
        if (configValue(response, 'model') !== startModel) throw new Error('effort update changed or omitted the current ACP model');
        appliedEffort = { value, model: startModel, source: 'session/set_config_option response' };
    }

    // Match Go Open's explicit configuration after session/new and session/set_mode.
    const initial = await set('model', startModel, 'open');
    if (scenario.active) {
        const targetOffered = offeredValues(initial, 'model').includes(plan.model)
            || offeredValues(attached, 'model').includes(plan.model)
            || attached.models?.availableModels?.some(model => model.modelId === plan.model);
        configuration.targetOffered = Boolean(targetOffered);
        if (!targetOffered) throw new Error('ACP did not offer the active switch target');
    }
    if (scenario.effort) {
        configuration.offeredEffort = offeredValues(initial, 'thought_level');
        if (!configuration.offeredEffort.includes(effort) || !configuration.offeredEffort.includes(targetEffort)) {
            throw new Error('selected model did not offer both native thought_level values');
        }
        await setEffort(effort, 'open');
    }

    for (const [index, expected] of scenario.expected.entries()) {
        if (scenario.switchBefore === index) await set('model', plan.model, index === 0 ? 'before-first-input' : 'between-inputs');
        if (scenario.effort && index === 1) {
            configuration.effortAfterFirstTurn = appliedEffort;
            if (appliedEffort?.value !== effort || appliedEffort.model !== startModel) {
                throw new Error('the first native effort on the selected model is no longer observable after the first turn');
            }
            await setEffort(targetEffort, 'between-inputs');
        }
        let activeChange;
        const turn = await peer.prompt(sessionId, plan.prompts[index], {
            onProgress: scenario.active ? () => {
                // Attach an error handler now because the config reply can precede the prompt reply.
                activeChange = set('model', plan.model, 'after-progress-before-prompt-result', true)
                    .then(() => undefined, error => error);
            } : undefined,
        });
        report.turns.push({ stopReason: turn.stopReason, text: turn.text });
        if (scenario.active) {
            if (!activeChange) throw new Error('no active prompt progress before the terminal ACP response');
            const error = await activeChange;
            if (error) throw error;
            if (!isActiveModelTurnStop(turn.stopReason)) throw new Error('unexpected active prompt stop reason');
        } else if (turn.stopReason !== 'end_turn') {
            throw new Error('unexpected prompt stop reason');
        }
        if (turn.stopReason === 'end_turn') {
            const text = turn.text.trim();
            const actual = scenario.active ? text.split(/\s+/).at(-1)
                : ['Ready', 'Done'].includes(expected) ? text.replace(/\.$/, '') : text;
            if (actual !== expected) throw new Error('unexpected assistant text');
        }
    }

    if (scenario.effort) {
        configuration.effortAfterSecondTurn = appliedEffort;
        if (appliedEffort?.value !== targetEffort || appliedEffort.model !== startModel) {
            throw new Error('the second native effort on the selected model is no longer observable after the second turn');
        }
    }
}
