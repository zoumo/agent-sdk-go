export const contentAndFormProfiles = {
    'SDK-CASE-002': 'structured-input',
    'SDK-CASE-003': 'structured-input',
    'SDK-CASE-004': 'structured-input',
    'SDK-CASE-014': 'questions',
    'SDK-CASE-015': 'questions',
};

const attachmentTypes = {
    'SDK-CASE-002': ['image'],
    'SDK-CASE-003': ['resource'],
    'SDK-CASE-004': ['image', 'text'],
};

function check(condition, description) {
    if (!condition) throw new Error(description);
}

function answerForm(params, answers, report) {
    const schema = params.requestedSchema;
    const keys = Object.keys(schema?.properties ?? {});
    report.formSchemaKeys = keys;
    check(params.mode === 'form' && schema?.type === 'object' && keys.length === answers.length * 2,
        'unexpected number of Antigravity form fields');
    const fields = {};
    for (const [index, answer] of answers.entries()) {
        const key = 'q' + (index + 1);
        const otherKey = key + '_other';
        const choice = schema.properties[key];
        const other = schema.properties[otherKey];
        check(choice?.type === 'string' && typeof choice.title === 'string' && choice.oneOf?.length >= 2
            && other?.type === 'string' && !Object.hasOwn(other, 'oneOf') && !Object.hasOwn(other, 'enum'),
        'missing native free-text field for ' + key);
        fields[otherKey] = answer;
    }
    report.formAnswers = fields;
    return fields;
}

export async function runContentAndForms(peer, id, plan, report) {
    const { answers, parameters } = plan.scenario;
    const [text] = plan.prompts;
    let expected;
    let turn;
    if (plan.driverProfile === 'structured-input') {
        const attachments = parameters.antigravityPromptAttachments;
        // A frozen 004 plan can still contain its original document block.
        const types = plan.caseId === 'SDK-CASE-004' && attachments?.[1]?.type === 'resource'
            ? ['image', 'resource', 'text'] : attachmentTypes[plan.caseId];
        expected = answers.antigravityExpectedText;
        check(Array.isArray(attachments) && attachments.length === types.length
            && attachments.every((block, index) => block.type === types[index])
            && typeof expected === 'string' && expected !== '', 'invalid Antigravity structured input');
        const prompt = [{ type: 'text', text }, ...attachments];
        report.promptBlockTypes = prompt.map(block => block.type);
        turn = await peer.prompt(id, prompt);
    } else {
        const fields = answers.antigravityFormAnswers;
        check(Array.isArray(fields) && fields.length === parameters.questionCount
            && fields.every(answer => typeof answer === 'string' && answer !== ''),
        'invalid Antigravity form answers');
        expected = fields.join('|');
        turn = await peer.prompt(id, text, { answerForm: params => answerForm(params, fields, report) });
    }
    const response = { stopReason: turn.stopReason, text: turn.text };
    report.turns.push(response);
    let observed = turn.text;
    if (plan.driverProfile === 'structured-input') {
        check(turn.tools.size === 0, 'structured input used a tool');
    } else {
        check(turn.answered, 'native form request missing');
        observed = turn.text.slice(turn.answerTextOffset);
        response.textAfterForm = observed;
    }
    check(turn.stopReason === 'end_turn', 'unexpected prompt stop reason: ' + turn.stopReason);
    check(observed.trim() === expected, 'assistant did not return the expected content');
}
