#!/usr/bin/env python3
"""Check simulation catalog identities, availability and documentation offline."""
from collections import Counter
from pathlib import Path
import json
import re
import sys

ROOT = Path(__file__).resolve().parents[2]
CATALOG = Path('harness/acceptance/validation-cases.md')
ANTIGRAVITY_FIXED_CASES = {'SDK-CASE-001', 'SDK-CASE-010', 'SDK-CASE-011', 'SDK-CASE-013', 'SDK-CASE-030'}
CASE_CATEGORIES = ('prompt', 'config', 'tools', 'approval', 'elicitation', 'subagent', 'history', 'lifecycle')

CASE_STORIES = {
    'SDK-US-001': [1, 2, 3, 4, 5, 37, 38, 44, 48, 50, 52, 53],
    'SDK-US-002': [6, 7, 46, 47, 54, 55],
    'SDK-US-003': [8, 9, 10, 11, 12, 39, 40, 41, 57],
    'SDK-US-004': [13, 14, 15, 42, 49],
    'SDK-US-005': [16, 17, 18, 19, 20],
    'SDK-US-006': [21, 22, 23, 24, 25, 26, 27, 28, 29, 45, 58, 59, 60, 61],
    'SDK-US-007': [30, 31, 32, 56],
    'SDK-US-008': [33, 34, 35, 36, 43, 51],
}
ADMISSION_CASES = {
    'config': [21, 22, 23, 27, 45],
    'tools': [6, 46, 47],
    'prompt': [1, 5],
    'approval': [8, 9, 10, 11],
    'history': [43],
    'lifecycle': [30, 31, 44],
}
NEW_ADMISSION = {f'SDK-CASE-{n:03}' for n in range(43, 48)}
CAPABILITY_BACKLOG = {
    'SDK-CASE-048': 'prompt',
    'SDK-CASE-049': 'elicitation',
    'SDK-CASE-050': 'prompt',
    'SDK-CASE-051': 'history',
    'SDK-CASE-052': 'prompt',
    'SDK-CASE-053': 'prompt',
    'SDK-CASE-054': 'tools',
    'SDK-CASE-055': 'tools',
    'SDK-CASE-056': 'lifecycle',
    'SDK-CASE-057': 'approval',
    'SDK-CASE-058': 'config',
    'SDK-CASE-059': 'config',
    'SDK-CASE-060': 'config',
    'SDK-CASE-061': 'config',
}
RECORDING_CONTRACT_CASES = NEW_ADMISSION | CAPABILITY_BACKLOG.keys()


def inventory_errors(text, prefix, expected):
    counts = Counter(re.findall(r"^\| (" + re.escape(prefix) + r"-\d{3}(?:\.\d{2})?) \|", text, re.M))
    actual = set(counts)
    errors = [f"{prefix}: missing {item}" for item in sorted(expected - actual)]
    errors += [f"{prefix}: unexpected {item}" for item in sorted(actual - expected)]
    errors += [f"{prefix}: duplicate {item}" for item in sorted(counts) if counts[item] != 1]
    return errors


def stable_stories(catalog):
    return re.findall(r'^\| (SDK-US-\d{3}) \|', catalog, re.M)


def case_mapping_errors(stories, cases):
    errors, seen = [], set()
    for case in cases:
        story = case.get('storyId')
        if story not in stories:
            errors.append(case['id'] + ': unknown story owner')
        if not re.fullmatch(r'SDK-CASE-\d{3}', case['id']):
            errors.append(case['id'] + ': invalid independent case ID')
        if case['id'] in seen:
            errors.append(case['id'] + ': duplicate case ID')
        seen.add(case['id'])
        if case.get('tier') not in ('admission', 'capability'):
            errors.append(case['id'] + ': tier must be admission or capability')
        category = case.get('category')
        if category not in CASE_CATEGORIES:
            errors.append(case['id'] + ': category must be a known case category')
    return errors


def read_json(path):
    def unique_keys(pairs):
        obj = {}
        for key, value in pairs:
            if key in obj:
                raise ValueError(f'duplicate JSON key {key!r}')
            obj[key] = value
        return obj

    try:
        return json.loads(path.read_text(), object_pairs_hook=unique_keys)
    except ValueError as error:
        raise ValueError(f'{path.name}: {error}') from error


def read_story(path):
    story = read_json(path)
    if story['id'] != path.stem:
        raise ValueError(f'{path.name}: story ID differs from filename')
    for case in story['cases']:
        if case.get('storyId') != story['id']:
            raise ValueError(f"{path.name}: {case['id']}: story owner differs from containing story")
    return story


def read_bindings(directory):
    return {provider: read_json(directory / 'bindings' / (provider + '.json'))
            for provider in ('codex', 'claude', 'pi', 'antigravity')}


def recording_mapping(root, bindings=None):
    directory = root / 'replay/data/scenarios'
    index = json.loads((directory / 'index.json').read_text())
    stories = [read_story(directory / (name + '.json')) for name in index['stories']]
    providers = dict(bindings if bindings is not None else read_bindings(directory))
    providers.pop('antigravity')
    cases, rows = [], []
    for story in stories:
        for case in story['cases']:
            cases.append(case)
            routes = []
            for provider, bindings in providers.items():
                binding = bindings['cases'].get(case['id'], {})
                routes.append(dict(case['execution'], **binding.get('execution', {}))['mode'])
            target = f"[配置](../../replay/data/scenarios/{story['id']}.json)"
            requirement = 'required' if case['required'] else 'optional'
            overrides = [provider + ' ' + ('required' if bindings['cases'][case['id']]['required'] else 'optional')
                         for provider, bindings in providers.items()
                         if 'required' in bindings['cases'].get(case['id'], {})]
            if overrides:
                requirement += ' (' + ', '.join(overrides) + ')'
            rows.append('| ' + ' | '.join([case['id'], story['id'], requirement, case['goal'], *routes, target]) + ' |')
    return cases, rows


def heading_ids(text):
    counts = Counter()
    anchors = set(re.findall(r'<a\s+id="([^"]+)"\s*>', text))
    for title in re.findall(r"^#{1,6} (.+)$", text, re.M):
        title = re.sub(r"\[([^\]]*)\]\([^)]+\)", r"\1", title)
        slug = re.sub(r"[^\w\- ]", "", title.lower()).replace(" ", "-")
        suffix = f"-{counts[slug]}" if counts[slug] else ""
        anchors.add(slug + suffix)
        counts[slug] += 1
    return anchors


def link_errors(path, text):
    errors = []
    text = re.sub(r"(?ms)^```.*?^```[^\n]*", "", text)
    text = re.sub(r"`[^`]*`", "", text)
    for target in re.findall(r"\[[^\]]*\]\(([^)]+)\)", text):
        if re.match(r"[a-z]+://", target):
            continue
        destination, _, fragment = target.partition("#")
        resolved = path.parent / destination if destination else path
        if not resolved.exists():
            errors.append(f"{path.name}: missing link {target}")
        elif fragment and resolved.suffix == ".md":
            if fragment not in heading_ids(resolved.read_text()):
                errors.append(f"{path.name}: missing heading {target}")
    return errors


def admission_contract_errors(cases):
    errors = []
    by_id = {case['id']: case for case in cases}
    for story, ids in CASE_STORIES.items():
        for number in ids:
            case_id = f'SDK-CASE-{number:03}'
            if by_id.get(case_id, {}).get('storyId') != story:
                errors.append(f'{case_id}: stable case must belong to {story}')
    expected = {f'SDK-CASE-{number:03}': category
                for category, numbers in ADMISSION_CASES.items() for number in numbers}
    actual = {case['id']: case.get('category') for case in cases if case.get('tier') == 'admission'}
    for case_id in sorted(expected.keys() | actual.keys()):
        category = expected.get(case_id)
        if case_id not in expected or actual.get(case_id) != category:
            requirement = f'admission/{category}' if category else 'capability'
            errors.append(f'{case_id}: expected {requirement}')
    return errors


def recording_contract_errors(case):
    case_id = case['id']
    errors = []
    if any(not case.get(field) for field in ('name', 'driverProfile', 'inputs', 'steps', 'expect', 'limits')):
        return [f'{case_id}: incomplete recording definition']
    if 'setup' not in case or not case.get('recording', {}).get('preparation', '').strip():
        errors.append(f'{case_id}: recording setup and preparation are required')
    steps, inputs, limits, expect = (case[key] for key in ('steps', 'inputs', 'limits', 'expect'))
    submitted = [step.get('input') for step in steps if step.get('op') == 'input.submit']
    if submitted != sorted(inputs) or limits.get('inputs') != len(inputs) or any(not value.strip() for value in inputs.values()):
        errors.append(f'{case_id}: submitted inputs must match declared inputs and limit')
    if any(type(limits.get(field)) is not int or limits[field] <= 0
           for field in ('activitySeconds', 'transportSeconds', 'protocolBytes', 'stderrBytes')):
        errors.append(f'{case_id}: recording limits must be positive')
    checks = expect.get('checks', {})
    if ('requests' not in expect or expect.get('missingEvidence') != 'untriggered' or not checks
            or not expect.get('scope') or not expect.get('outOfScope')):
        errors.append(f'{case_id}: complete recording expectations and business checks are required')
    return errors


def check_catalog(root):
    common = {f"SDK-US-{n:03}" for n in range(1, 9)}
    normative = (root / CATALOG).read_text()
    stories = stable_stories(normative)
    errors = inventory_errors(normative, 'SDK-US', common)
    directory = root / 'replay/data/scenarios'
    try:
        providers = read_bindings(directory)
        cases, rows = recording_mapping(root, providers)
    except ValueError as error:
        return errors + [str(error)]
    errors += case_mapping_errors(stories, cases) + admission_contract_errors(cases)
    case_ids = {case['id'] for case in cases}
    errors += inventory_errors(normative, 'SDK-CASE', case_ids)
    owners = dict(re.findall(r'^\| (SDK-CASE-\d{3}) \| (SDK-US-\d{3}) \|', normative, re.M))
    requirements = dict(re.findall(r'^\| (SDK-CASE-\d{3}) \| SDK-US-\d{3} \| (required|optional)(?: \([^)]*\))? \|', normative, re.M))
    requirement_labels = dict(re.findall(r'^\| (SDK-CASE-\d{3}) \| SDK-US-\d{3} \| ([^|]+) \|', normative, re.M))
    for row in rows:
        cells = row.split('|')
        if requirement_labels.get(cells[1].strip(), '').strip() != cells[3].strip():
            errors.append(cells[1].strip() + ': normative and provider requirements differ')
    for case in cases:
        if owners.get(case['id']) != case['storyId']:
            errors.append(case['id'] + ': normative and configured ownership differ')
        if case.get('implementation') not in ('implemented', 'planned'):
            errors.append(case['id'] + ': simulation case must be implemented or planned')
        if not isinstance(case.get('required'), bool) or requirements.get(case['id']) != ('required' if case['required'] else 'optional'):
            errors.append(case['id'] + ': normative and configured requirement differ')
        if case['id'] in CAPABILITY_BACKLOG:
            category = CAPABILITY_BACKLOG[case['id']]
            if case.get('tier') != 'capability' or case.get('category') != category or case.get('required') is not False:
                errors.append(f"{case['id']}: expected optional capability/{category}")
        if case['id'] in RECORDING_CONTRACT_CASES:
            errors += recording_contract_errors(case)
    index = read_json(directory / 'index.json')
    if set(index['stories']) != common or len(index['stories']) != len(common):
        errors.append('Simulation catalog must contain exactly the eight user stories')
    admission_ids = {case['id'] for case in cases if case.get('tier') == 'admission'}
    for provider, document in providers.items():
        bindings = document['cases']
        if document.get('provider') != provider:
            errors.append(f'{provider}: provider binding identity differs from filename')
        required = case_ids if provider != 'antigravity' else admission_ids | ANTIGRAVITY_FIXED_CASES | CAPABILITY_BACKLOG.keys()
        for case_id in sorted(required - bindings.keys()):
            errors.append(f'{provider}/{case_id}: explicit binding missing')
        for case_id in sorted(bindings.keys() - case_ids):
            errors.append(f'{provider}/{case_id}: binding must identify a catalog case')
        for case in cases:
            case_id = case['id']
            if case_id not in bindings:
                continue
            binding = bindings[case_id]
            if case_id in RECORDING_CONTRACT_CASES:
                execution = binding.get('execution', {})
                if 'mode' not in execution or not execution.get('reason', '').strip():
                    errors.append(f'{provider}/{case_id}: explicit execution mode and reason required')
                if binding.get('recordingConnections') not in (['main'], ['main', 'probe']):
                    errors.append(f'{provider}/{case_id}: invalid recording connections')
                if (case_id in NEW_ADMISSION or execution.get('mode') == 'live-selected-path') and any(
                    not binding.get('requests', {}).get(name) for name in case.get('expect', {}).get('requests', [])
                ):
                    errors.append(f'{provider}/{case_id}: required request has no native binding')
                if case_id in CAPABILITY_BACKLOG and binding.get('required', False) is not False:
                    errors.append(f'{provider}/{case_id}: capability backlog binding must be optional')
            route = dict(case.get('execution', {}), **binding.get('execution', {}))
            mode = route.get('mode')
            if mode not in ('live-selected-path', 'planned', 'unsupported'):
                errors.append(provider + '/' + case['id'] + ': invalid simulation route')
            if mode in ('planned', 'unsupported') and not route.get('reason', '').strip():
                errors.append(provider + '/' + case['id'] + ': unavailable route needs a reason')
            if 'offlineTest' in case or 'offlineTest' in binding:
                errors.append(provider + '/' + case['id'] + ': code integration checks are not simulation routes')
    return errors


def check_documents(root):
    errors = []
    documents = [root / name for name in (
        CATALOG, 'GLOSSARY.md', 'replay/README.md', 'replay/drivers/README.md', 'tests/simulation/README.md',
    )]
    documents += sorted((root / 'replay/docs').rglob('*.md'))
    for path in documents:
        errors += link_errors(path, path.read_text())
    return errors


if __name__ == "__main__":
    failures = check_catalog(ROOT) + check_documents(ROOT)
    for failure in failures:
        print(failure, file=sys.stderr)
    if failures:
        sys.exit(1)
    count = len(stable_stories((ROOT / CATALOG).read_text()))
    cases, _ = recording_mapping(ROOT)
    admissions = sum(case['tier'] == 'admission' for case in cases)
    print(f"Simulation evidence: {count} stories, {len(cases)} cases, {admissions} admission; "
          "identities, availability and documentation valid (offline, no recording claim).")
