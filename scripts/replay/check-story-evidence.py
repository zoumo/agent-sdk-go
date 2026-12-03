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
        if category not in STORY_CATEGORIES.values():
            errors.append(case['id'] + ': category must be a known case category')
        elif category != STORY_CATEGORIES.get(story):
            errors.append(f"{case['id']}: category {category} is not allowed for {story}")
    return errors


def read_story(path):
    def unique_keys(pairs):
        obj = {}
        for key, value in pairs:
            if key in obj:
                raise ValueError(f'duplicate JSON key {key!r}')
            obj[key] = value
        return obj

    try:
        story = json.loads(path.read_text(), object_pairs_hook=unique_keys)
    except ValueError as error:
        raise ValueError(f'{path.name}: {error}') from error
    if story['id'] != path.stem:
        raise ValueError(f'{path.name}: story ID differs from filename')
    for case in story['cases']:
        if case.get('storyId') != story['id']:
            raise ValueError(f"{path.name}: {case['id']}: story owner differs from containing story")
    return story


def recording_mapping(root):
    directory = root / 'replay/data/scenarios'
    index = json.loads((directory / 'index.json').read_text())
    stories = [read_story(directory / (name + '.json')) for name in index['stories']]
    providers = {p: json.loads((directory / 'bindings' / (p + '.json')).read_text()) for p in ('codex', 'claude', 'pi')}
    cases, rows = [], []
    for story in stories:
        for case in story['cases']:
            cases.append(case)
            routes = []
            for provider, bindings in providers.items():
                if case['implementation'] != 'implemented':
                    routes.append(case['implementation'])
                    continue
                binding = bindings['cases'][case['id']]
                routes.append(dict(case['execution'], **binding.get('execution', {}))['mode'])
            target = f"[配置](../../replay/data/scenarios/{story['id']}.json)"
            requirement = 'required' if case['required'] else 'optional'
            overrides = [provider + ' ' + ('required' if bindings['cases'][case['id']]['required'] else 'optional')
                         for provider, bindings in providers.items()
                         if 'required' in bindings['cases'][case['id']]]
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


def check_catalog(root):
    common = {f"SDK-US-{n:03}" for n in range(1, 9)}
    normative = (root / CATALOG).read_text()
    stories = stable_stories(normative)
    errors = inventory_errors(normative, 'SDK-US', common)
    try:
        cases, rows = recording_mapping(root)
    except ValueError as error:
        return errors + [str(error)]
    errors += case_mapping_errors(stories, cases)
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
    directory = root / 'replay/data/scenarios'
    index = json.loads((directory / 'index.json').read_text())
    if set(index['stories']) != common or len(index['stories']) != len(common):
        errors.append('Simulation catalog must contain exactly the eight user stories')
    for provider in ('codex', 'claude', 'pi', 'antigravity'):
        bindings = json.loads((directory / 'bindings' / (provider + '.json')).read_text())['cases']
        expected = case_ids
        if provider == 'antigravity':
            implemented = {case['id'] for case in cases if case['implementation'] == 'implemented'}
            missing = ANTIGRAVITY_FIXED_CASES - bindings.keys()
            unexpected = bindings.keys() - implemented
            errors += [f'{provider}/{case_id}: fixed case binding missing' for case_id in sorted(missing)]
            errors += [f'{provider}/{case_id}: binding must identify an implemented case'
                       for case_id in sorted(unexpected)]
            expected = bindings.keys()
        elif set(bindings) != expected:
            errors.append(provider + ': bindings must cover exactly the current cases')
        for case in cases:
            if case['id'] not in expected:
                continue
            binding = bindings.get(case['id'], {})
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
    print(f"Simulation evidence: {count} stories, {len(cases)} cases; "
          "identities, availability and documentation valid (offline, no recording claim).")
