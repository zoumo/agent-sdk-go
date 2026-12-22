#!/usr/bin/env python3
"""Check simulation catalog identities, availability and documentation offline."""
from collections import Counter
from pathlib import Path
import json
import re
import sys

ROOT = Path(__file__).resolve().parents[2]
CATALOG = Path('harness/acceptance/validation-cases.md')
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


def read_bindings(directory):
    return {provider: read_json(directory / 'bindings' / (provider + '.json'))
            for provider in ('codex', 'claude', 'pi', 'antigravity')}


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
    directory = root / 'replay/data/behavior'
    try:
        providers = read_bindings(directory)
        drivers = read_json(directory / 'drivers.json')
        catalog = read_json(directory / 'catalog.json')
        sources = {run['materialId'] for case in catalog['cases'] for run in case['executions']}
    except (OSError, ValueError, KeyError, TypeError) as error:
        return [str(error)]
    errors = []
    case_ids = drivers.keys()
    if not drivers or sources != case_ids:
        errors.append(f'behavior and driver inventories differ: {sorted(sources ^ case_ids)}')
    for case_id, case in drivers.items():
        if not case.get('storyId') or not case.get('driverProfile') or not isinstance(case.get('inputs'), dict):
            errors.append(f'{case_id}: incomplete driver definition')
        if not isinstance(case.get('required'), bool):
            errors.append(f'{case_id}: recording requirement must be a boolean')
    for provider, document in providers.items():
        bindings = document['cases']
        if document.get('provider') != provider:
            errors.append(f'{provider}: provider binding identity differs from filename')
        for case_id in sorted(case_ids - bindings.keys()):
            errors.append(f'{provider}/{case_id}: explicit binding missing')
        for case_id in sorted(bindings.keys() - case_ids):
            errors.append(f'{provider}/{case_id}: binding must identify a catalog case')
        for case_id, case in drivers.items():
            if case_id not in bindings:
                continue
            binding = bindings[case_id]
            if 'recordingConnections' in binding:
                execution = binding.get('execution', {})
                if 'mode' not in execution or not execution.get('reason', '').strip():
                    errors.append(f'{provider}/{case_id}: explicit execution mode and reason required')
                if binding.get('recordingConnections') not in (['main'], ['main', 'probe']):
                    errors.append(f'{provider}/{case_id}: invalid recording connections')
                if execution.get('mode') == 'live-selected-path' and any(
                    not binding.get('requests', {}).get(name) for name in case.get('expect', {}).get('requests', [])
                ):
                    errors.append(f'{provider}/{case_id}: required request has no native binding')
            if 'required' in binding and not isinstance(binding['required'], bool):
                errors.append(f'{provider}/{case_id}: legacy recording requirement override must be a boolean')
            route = dict(case.get('execution', {}), **binding.get('execution', {}))
            mode = route.get('mode')
            if mode not in ('live-selected-path', 'planned', 'unsupported'):
                errors.append(provider + '/' + case_id + ': invalid simulation route')
            if mode in ('planned', 'unsupported') and not route.get('reason', '').strip():
                errors.append(provider + '/' + case_id + ': unavailable route needs a reason')
            if 'offlineTest' in case or 'offlineTest' in binding:
                errors.append(provider + '/' + case_id + ': code integration checks are not simulation routes')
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
    print("Behavior sources, driver bindings and documentation valid.")
