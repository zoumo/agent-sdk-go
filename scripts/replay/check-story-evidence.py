#!/usr/bin/env python3
"""Check simulation catalog identities, availability and documentation offline."""
from collections import Counter
from pathlib import Path
import json
import re
import sys

ROOT = Path(__file__).resolve().parents[2]
CATALOG = Path('harness/acceptance/validation-cases.md')
CASE_CATEGORIES = ('prompt', 'config', 'tools', 'approval', 'elicitation', 'subagent', 'history', 'lifecycle')
STORY_CATEGORIES = {
    'SDK-US-001': 'prompt',
    'SDK-US-002': 'tools',
    'SDK-US-003': 'approval',
    'SDK-US-004': 'elicitation',
    'SDK-US-005': 'subagent',
    'SDK-US-006': 'config',
    'SDK-US-007': 'lifecycle',
    'SDK-US-008': 'history',
}

CASE_STORIES = {
    'SDK-US-001': [1, 2, 3, 4, 5, 37, 38, 44, 48, 50, 52, 53, 63, 64],
    'SDK-US-002': [6, 7, 46, 47, 54, 55],
    'SDK-US-003': [8, 9, 10, 11, 12, 39, 40, 41, 57, 62],
    'SDK-US-004': [13, 14, 15, 42, 49],
    'SDK-US-005': [16, 17, 18, 19, 20],
    'SDK-US-006': [21, 22, 23, 24, 25, 26, 27, 28, 29, 45, 58, 59, 60, 61],
    'SDK-US-007': [30, 31, 32, 56],
    'SDK-US-008': [33, 34, 35, 36, 43, 51],
}
ADMISSION_CASES = {f'SDK-CASE-{n:03}' for n in (1, 5, 6, 8, 9, 10, 11, 21, 22, 23, 27, 30, 31, 43, 44, 45, 46, 47)}
NEW_ADMISSION = {f'SDK-CASE-{n:03}' for n in range(43, 48)}
CAPABILITY_BACKLOG = {f'SDK-CASE-{n:03}' for n in range(48, 62)}
RECORDING_CONTRACT_CASES = NEW_ADMISSION | CAPABILITY_BACKLOG
BEHAVIOR_ONLY_CASES = {'SDK-CASE-062', 'SDK-CASE-063', 'SDK-CASE-064'}
CASE_ROW = re.compile(r'^\| (SDK-CASE-\d{3}) \| (.+) \|$', re.M)


def inventory_errors(label, expected, items):
    counts = Counter(items)
    errors = [f"{label}: missing {item}" for item in sorted(expected - counts.keys())]
    errors += [f"{label}: unexpected {item}" for item in sorted(counts.keys() - expected)]
    errors += [f"{label}: duplicate {item}" for item in sorted(counts) if counts[item] != 1]
    return errors


def story_contract_errors(story):
    story_id = story['id']
    primary = story.get('primaryCategory')
    errors = []
    if primary not in CASE_CATEGORIES or primary != STORY_CATEGORIES.get(story_id):
        errors.append(f'{story_id}: expected primaryCategory {STORY_CATEGORIES.get(story_id)}')
    for field in ('includes', 'excludes'):
        items = story.get(field)
        if (not isinstance(items, list) or not items
                or any(not isinstance(item, str) or not item.strip() for item in items)
                or len(set(items)) != len(items)):
            errors.append(f'{story_id}: {field} must list distinct nonblank scope entries')

    cross_category = {case['id']: case.get('category') for case in story['cases'] if case.get('category') != primary}
    exceptions = story.get('categoryExceptions', [])
    if not isinstance(exceptions, list):
        return errors + [f'{story_id}: categoryExceptions must be a list']
    seen = set()
    for item in exceptions:
        if not isinstance(item, dict) or item.keys() != {'caseId', 'category', 'reason'}:
            errors.append(f'{story_id}: category exception must contain caseId, category and reason')
            continue
        case_id, category, reason = (item[key] for key in ('caseId', 'category', 'reason'))
        if not isinstance(case_id, str) or not re.fullmatch(r'SDK-CASE-\d{3}', case_id):
            errors.append(f'{story_id}: category exception must identify a case')
            continue
        if case_id in seen:
            errors.append(f'{story_id}: duplicate category exception for {case_id}')
            continue
        seen.add(case_id)
        if case_id not in cross_category:
            errors.append(f'{story_id}: stale or unrelated category exception for {case_id}')
        elif category not in CASE_CATEGORIES or category != cross_category[case_id]:
            errors.append(f'{story_id}: {case_id} category exception must match {cross_category[case_id]}')
        if not isinstance(reason, str) or not reason.strip():
            errors.append(f'{story_id}: {case_id} category exception needs a nonblank reason')
    for case_id in sorted(cross_category.keys() - seen):
        errors.append(f'{story_id}: {case_id} differs from primaryCategory and needs a category exception')
    return errors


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


def read_stories(directory):
    index = read_json(directory / 'index.json')
    return [read_story(directory / (name + '.json')) for name in index['stories']]


def admission_cases(cases):
    return [case for case in cases if case.get('tier') == 'admission']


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


def heading_sections(text, level):
    parts = re.split(rf'^{"#" * level} (.+)$', text, flags=re.M)
    return list(zip(parts[1::2], parts[2::2]))


def document_view_errors(document, stories, cases):
    sections = dict(heading_sections(document, 2))
    story_views = [(title, body) for title, body in heading_sections(sections.get('SDK 用户故事', ''), 3)
                   if title.startswith('SDK-US-')]
    errors = inventory_errors('Story view', STORY_CATEGORIES.keys(), (title for title, _ in story_views))
    # The tables document the legacy case inventory. New behavior-only cases
    # are covered by the generated behavior catalog and versioned admission.
    errors += inventory_errors('Case views', {case['id'] for case in cases} - BEHAVIOR_ONLY_CASES,
                               (case_id for case_id, _ in CASE_ROW.findall(document)))
    story_by_id = {story['id']: story for story in stories}
    exceptions = {}
    for story_id, body in story_views:
        if story_id not in story_by_id:
            continue
        story = story_by_id[story_id]
        for label, value in (
            ('用户目标', story['goal']),
            ('主类型', f"`{story['primaryCategory']}`"),
            ('包含', '。'.join(story['includes'])),
            ('不包含', '。'.join(story['excludes'])),
        ):
            if re.findall(rf'^- {label}。 *(.+)$', body, re.M) != [value + '。']:
                errors.append(f'{story_id}: documented {label} differs from catalog')

        expected = []
        tiers = {case['id']: case.get('tier') for case in story['cases']}
        for item in story.get('categoryExceptions', []):
            case_id, category, reason = (item[key] for key in ('caseId', 'category', 'reason'))
            exceptions[case_id] = story_id
            tier = f'[必跑准入](#{category})' if tiers[case_id] == 'admission' else '能力 case'
            expected.append(f'{case_id} `{category}`，{tier}。{reason}')
        documented = re.findall(r'^- 跨类型例外。(.+)$', body, re.M)
        if sorted(documented) != sorted(expected):
            errors.append(f'{story_id}: documented category exceptions differ from catalog')

        rows = CASE_ROW.findall(body)
        capability_ids = {case_id for case_id, tier in tiers.items() if tier == 'capability'} - BEHAVIOR_ONLY_CASES
        errors += inventory_errors(f'{story_id} capability view', capability_ids, (case_id for case_id, _ in rows))
        for case_id, goal in rows:
            if ' | ' in goal:
                errors.append(f'{case_id}: capability view must contain only the case and its goal')

    admission = admission_cases(cases)
    validation = dict(heading_sections(sections.get('验证 case', ''), 3))
    groups = heading_sections(validation.get('准入清单', ''), 4)
    errors += inventory_errors('Admission categories', {case.get('category') for case in admission},
                               (category for category, _ in groups))
    for category, body in groups:
        owners = {case['id']: case['storyId'] for case in admission if case.get('category') == category}
        rows = CASE_ROW.findall(body)
        errors += inventory_errors(f'Admission/{category}', owners.keys(), (case_id for case_id, _ in rows))
        for case_id, detail in rows:
            owner, _, goal = detail.partition(' | ')
            if case_id in owners and (owner != owners[case_id] or not goal or ' | ' in goal):
                errors.append(f'{case_id}: admission view must identify its story and goal')
            if case_id in exceptions and f'[跨类型例外](#{exceptions[case_id].lower()})' not in goal:
                errors.append(f'{case_id}: admission view must link to its story exception')
    return errors


def admission_contract_errors(cases):
    errors = []
    by_id = {case['id']: case for case in cases}
    for story, ids in CASE_STORIES.items():
        for number in ids:
            case_id = f'SDK-CASE-{number:03}'
            if by_id.get(case_id, {}).get('storyId') != story:
                errors.append(f'{case_id}: stable case must belong to {story}')
    actual = {case['id'] for case in admission_cases(cases)}
    errors += [f'{case_id}: expected admission' for case_id in sorted(ADMISSION_CASES - actual)]
    errors += [f'{case_id}: expected capability' for case_id in sorted(actual - ADMISSION_CASES)]
    if by_id.get('SDK-CASE-044', {}).get('category') != 'lifecycle':
        errors.append('SDK-CASE-044: expected lifecycle category')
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
    directory = root / 'replay/data/scenarios'
    try:
        providers = read_bindings(directory)
        stories = read_stories(directory)
    except (OSError, ValueError) as error:
        return [str(error)]
    story_ids = [story['id'] for story in stories]
    cases = [case for story in stories for case in story['cases']]
    case_ids = {case['id'] for case in cases}
    expected_ids = {f'SDK-CASE-{n:03}' for ids in CASE_STORIES.values() for n in ids}
    errors = inventory_errors('Catalog stories', STORY_CATEGORIES.keys(), story_ids)
    errors += inventory_errors('Catalog cases', expected_ids, (case['id'] for case in cases))
    errors += case_mapping_errors(story_ids, cases) + admission_contract_errors(cases)
    for story in stories:
        errors += story_contract_errors(story)
    if not errors:
        errors += document_view_errors((root / CATALOG).read_text(), stories, cases)
    for case in cases:
        if case.get('implementation') not in ('implemented', 'planned'):
            errors.append(case['id'] + ': simulation case must be implemented or planned')
        # The corpus index still records this legacy metadata.
        if not isinstance(case.get('required'), bool):
            errors.append(case['id'] + ': legacy recording requirement must be a boolean')
        if case['id'] in RECORDING_CONTRACT_CASES:
            errors += recording_contract_errors(case)
    for provider, document in providers.items():
        bindings = document['cases']
        if document.get('provider') != provider:
            errors.append(f'{provider}: provider binding identity differs from filename')
        for case_id in sorted(case_ids - bindings.keys()):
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
                if (case.get('tier') == 'admission' or execution.get('mode') == 'live-selected-path') and any(
                    not binding.get('requests', {}).get(name) for name in case.get('expect', {}).get('requests', [])
                ):
                    errors.append(f'{provider}/{case_id}: required request has no native binding')
            if 'required' in binding and not isinstance(binding['required'], bool):
                errors.append(f'{provider}/{case_id}: legacy recording requirement override must be a boolean')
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
    stories = read_stories(ROOT / 'replay/data/scenarios')
    cases = [case for story in stories for case in story['cases']]
    print(f"Simulation evidence: {len(stories)} stories, {len(cases)} cases, {len(admission_cases(cases))} admission; "
          "identities, availability and documentation valid (offline, no recording claim).")
