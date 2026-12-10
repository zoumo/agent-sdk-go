"""Offline checks of the simulation catalog and documentation gate."""
from collections import Counter
import importlib.util
from pathlib import Path
import unittest
import subprocess
import sys
import json
import shutil
import tempfile

ROOT = Path(__file__).resolve().parents[3]
CHECKER = ROOT / "scripts/replay/check-story-evidence.py"
REPLAY = ROOT / "replay"
SPEC = importlib.util.spec_from_file_location("story_evidence", CHECKER)
gate = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(gate)


class StoryEvidenceTests(unittest.TestCase):
    def cases(self, root=ROOT):
        stories = gate.read_stories(root / 'replay/data/scenarios')
        return [case for story in stories for case in story['cases']]

    def copy_catalog(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        shutil.copytree(REPLAY / 'data/scenarios', root / 'replay/data/scenarios')
        document = root / gate.CATALOG
        document.parent.mkdir(parents=True)
        shutil.copyfile(ROOT / gate.CATALOG, document)
        return root

    def test_catalog_classifies_admission_and_preserves_legacy_ids(self):
        cases = self.cases()
        self.assertEqual(64, len(cases))
        self.assertEqual({f'SDK-CASE-{n:03}' for n in range(1, 65)}, {case['id'] for case in cases})
        admission = {1, 5, 6, 8, 9, 10, 11, 21, 22, 23, 27, 30, 31, 43, 44, 45, 46, 47}
        actual = gate.admission_cases(cases)
        self.assertEqual({f'SDK-CASE-{n:03}' for n in admission}, {case['id'] for case in actual})
        self.assertEqual(46, sum(case['tier'] == 'capability' for case in cases))
        self.assertEqual(
            {'config': 5, 'tools': 3, 'prompt': 2, 'approval': 4, 'history': 1, 'lifecycle': 3},
            Counter(case['category'] for case in actual),
        )

    def test_new_admission_steps_and_recording_bounds(self):
        cases = self.cases()
        by_id = {int(case['id'].split('-')[-1]): case for case in cases}
        turn = ['input.submit', 'execution.result']
        end = ['session.close', 'core.stop']
        expected = {
            43: turn + turn + ['session.close', 'history.read', 'core.stop'],
            44: turn + ['session.close', 'session.resume'] + turn + end,
            45: turn + ['session.close', 'session.resume'] + turn + end,
            46: ['input.submit', 'agent.tool_call', 'agent.tool_result', 'execution.result'] + end,
            47: ['input.submit', 'agent.tool_call', 'agent.tool_result', 'execution.result'] + end,
        }
        bindings = gate.read_bindings(REPLAY / 'data/scenarios')
        for number, steps in expected.items():
            with self.subTest(case=number):
                case = by_id[number]
                self.assertEqual(['core.start', 'session.open'] + steps,
                                 [step.get('event', step['op']) for step in case['steps']])
                self.assertEqual([], case['expect']['requests'])
                self.assertEqual((120, 30), (case['limits']['activitySeconds'], case['limits']['transportSeconds']))
                for provider, document in bindings.items():
                    binding = document['cases'][case['id']]
                    reattach = (number in (44, 45) and provider != 'codex' or
                                number == 43 and provider == 'antigravity')
                    self.assertEqual(['main', 'probe'] if reattach else ['main'], binding['recordingConnections'])
                    self.assertEqual('live-selected-path', binding['execution']['mode'])
                    self.assertTrue(binding['execution']['reason'].strip())

        rows = {(row['provider'], row['caseId']): row
                for row in json.loads((REPLAY / 'data/index.json').read_text())['cases']}
        for number in expected:
            case_id = by_id[number]['id']
            row = rows['antigravity', case_id]
            with self.subTest(material=case_id):
                if row.get('materials'):
                    self.assertEqual('passed', row['verification'])
                    self.assertEqual('admitted', row['adoption'])
                else:
                    self.assertEqual('unverified', row['verification'])
                    self.assertEqual('missing', row['adoption'])

        system_prompt = by_id[45]['parameters']['additionalSystemPrompt']
        self.assertNotEqual(system_prompt['open'], system_prompt['resume'])
        for number, transport in [(46, 'stdio'), (47, 'http')]:
            self.assertEqual(transport, by_id[number]['parameters']['mcpTransport'])
            self.assertEqual({'tool-call', 'tool-result', 'execution-result'}, set(by_id[number]['expect']['checks']))

    def test_capability_material_status_matches_provider_bindings(self):
        cases = self.cases()
        providers = gate.read_bindings(REPLAY / 'data/scenarios')
        rows = {(row['provider'], row['caseId']): row
                for row in json.loads((REPLAY / 'data/index.json').read_text())['cases']}
        antigravity_media = {'SDK-CASE-052', 'SDK-CASE-063', 'SDK-CASE-064'}
        for case in cases:
            case_id = case['id']
            if case_id not in gate.CAPABILITY_BACKLOG | antigravity_media:
                continue
            self.assertEqual('capability', case['tier'])
            if case_id in gate.CAPABILITY_BACKLOG:
                self.assertEqual('planned', case['implementation'])
            for provider, document in providers.items():
                with self.subTest(case=case_id, provider=provider):
                    mode = document['cases'][case_id].get('execution', case['execution'])['mode']
                    row = rows[provider, case_id]
                    self.assertEqual('optional', row['requirement'])
                    if provider == 'antigravity' and case_id in antigravity_media:
                        self.assertEqual('live-selected-path', mode)
                        self.assertEqual('admitted', row['adoption'])
                        self.assertEqual('passed', row['verification'])
                        self.assertTrue(row['materials'])
                        continue
                    self.assertEqual('missing', row['adoption'])
                    self.assertNotIn('materials', row)
                    verification = 'unsupported' if mode == 'unsupported' else 'unverified'
                    self.assertEqual(verification, row['verification'])

    def test_revised_cases_check_only_their_scoped_evidence(self):
        cases = self.cases()
        by_id = {int(case['id'].split('-')[-1]): case for case in cases}
        send = by_id[5]
        self.assertEqual(['session.open', 'input.submit', 'event.wait', 'input.submit', 'session.close'],
                         [step['op'] for step in send['steps']])
        self.assertEqual('execution.progress', send['steps'][2]['event'])
        self.assertEqual([], send['expect']['requests'])
        self.assertEqual({'progress-before-send', 'complete-native-write'}, set(send['expect']['checks']))
        self.assertIn('applied_*', ' '.join(send['expect']['outOfScope']))
        self.assertEqual({'creation-effort', 'runtime-effort'}, set(by_id[27]['expect']['checks']))
        self.assertEqual({'session-close', 'core-stop', 'stop-once', 'post-stop-rejection'},
                         set(by_id[31]['expect']['checks']))
        self.assertEqual(['session.close', 'core.stop', 'core.stop', 'core.assert-stopped'],
                         [step['op'] for step in by_id[31]['steps'][-4:]])
        self.assertEqual('metadata', by_id[33]['parameters']['historyTarget'])
        self.assertEqual(['history.discover', 'history.metadata'], [step['op'] for step in by_id[33]['steps'][-2:]])
        self.assertEqual({'turn-grant', 'session-grant', 'deny'}, set(by_id[41]['expect']['checks']))

    def test_public_gate_rejects_invalid_classifications(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            scenarios = root / 'replay/data/scenarios'
            shutil.copytree(REPLAY / 'data/scenarios', scenarios)
            catalog = root / gate.CATALOG
            catalog.parent.mkdir(parents=True)
            shutil.copyfile(ROOT / gate.CATALOG, catalog)
            story = scenarios / 'SDK-US-001.json'
            original = story.read_text()
            for field, valid, invalid, diagnostic in [
                ('tier', 'admission', None, 'tier must be admission or capability'),
                ('tier', 'admission', '"required"', 'tier must be admission or capability'),
                ('tier', 'admission', '"capability"', 'expected admission'),
                ('tier', 'admission', '["admission", "capability"]', 'tier must be admission or capability'),
                ('category', 'prompt', None, 'category must be a known case category'),
                ('category', 'prompt', '"unknown"', 'category must be a known case category'),
                ('category', 'prompt', '["prompt"]', 'category must be a known case category'),
            ]:
                with self.subTest(field=field, value=invalid):
                    old_line = f'      "{field}": "{valid}",\n'
                    new_line = '' if invalid is None else f'      "{field}": {invalid},\n'
                    story.write_text(original.replace(old_line, new_line, 1))
                    self.assertIn(f'SDK-CASE-001: {diagnostic}', gate.check_catalog(root))
            for field, value in [('tier', 'admission'), ('category', 'prompt')]:
                with self.subTest(duplicate=field):
                    line = f'      "{field}": "{value}",\n'
                    story.write_text(original.replace(line, line * 2, 1))
                    self.assertIn(f'SDK-US-001.json: duplicate JSON key {field!r}', gate.check_catalog(root))
            story.write_text(original.replace('"storyId": "SDK-US-001"', '"storyId": "SDK-US-008"', 1))
            self.assertIn('SDK-US-001.json: SDK-CASE-001: story owner differs from containing story',
                          gate.check_catalog(root))
            story.write_text(original)
            catalog.write_text(catalog.read_text().replace('| SDK-CASE-001 | SDK-US-001 |',
                                                           '| SDK-CASE-001 | SDK-US-008 |', 1))
            self.assertIn('SDK-CASE-001: admission view must identify its story and goal', gate.check_catalog(root))

    def test_story_requires_primary_category_and_nonblank_scope(self):
        root = self.copy_catalog()
        path = root / 'replay/data/scenarios/SDK-US-001.json'
        original = gate.read_story(path)
        for change, error in [
            ({'primaryCategory': 'tools'}, 'expected primaryCategory prompt'),
            ({'includes': []}, 'includes must list distinct nonblank scope entries'),
            ({'excludes': [' ']}, 'excludes must list distinct nonblank scope entries'),
        ]:
            with self.subTest(change=change):
                path.write_text(json.dumps(original | change))
                self.assertIn(f'SDK-US-001: {error}', gate.check_catalog(root))

    def test_cross_category_case_requires_an_exact_documented_exception(self):
        root = self.copy_catalog()
        path = root / 'replay/data/scenarios/SDK-US-001.json'
        story = gate.read_story(path)
        original = story['categoryExceptions']
        self.assertEqual([('SDK-CASE-044', 'lifecycle')],
                         [(item['caseId'], item['category']) for item in original])
        case = next(case for case in story['cases'] if case['id'] == 'SDK-CASE-002')
        exception = {'caseId': case['id'], 'category': 'tools', 'reason': 'Test exception.'}
        for items, error in [
            (original, 'SDK-CASE-002 differs from primaryCategory and needs a category exception'),
            (original + [exception | {'category': 'history'}], 'SDK-CASE-002 category exception must match tools'),
            (original + [exception | {'reason': ' '}], 'SDK-CASE-002 category exception needs a nonblank reason'),
            (original + [exception, exception | {'reason': 'Different reason.'}],
             'duplicate category exception for SDK-CASE-002'),
            (original + [exception | {'caseId': 'SDK-CASE-006'}],
             'stale or unrelated category exception for SDK-CASE-006'),
            (original + [exception | {'caseId': 'SDK-CASE-001'}],
             'stale or unrelated category exception for SDK-CASE-001'),
        ]:
            with self.subTest(error=error):
                case['category'] = 'tools'
                story['categoryExceptions'] = items
                path.write_text(json.dumps(story))
                self.assertIn(f'SDK-US-001: {error}', gate.check_catalog(root))

        story['categoryExceptions'] = original + [exception]
        path.write_text(json.dumps(story))
        diagnostic = 'SDK-US-001: documented category exceptions differ from catalog'
        self.assertIn(diagnostic, gate.check_catalog(root))
        document = root / gate.CATALOG
        document.write_text(document.read_text().replace(
            '**Case 列表（能力）**', '- 跨类型例外。SDK-CASE-002 `tools`，能力 case。Test exception.\n\n**Case 列表（能力）**', 1))
        self.assertEqual([], gate.check_catalog(root))
        case['category'] = 'prompt'
        path.write_text(json.dumps(story))
        self.assertIn('SDK-US-001: stale or unrelated category exception for SDK-CASE-002', gate.check_catalog(root))

    def test_044_requires_both_views_and_matching_reason(self):
        root = self.copy_catalog()
        document = root / gate.CATALOG
        original = document.read_text()
        for old, new, error in [
            ('| SDK-CASE-044 |', '| SDK-CASE-000 |', 'Admission/lifecycle: missing SDK-CASE-044'),
            ('[跨类型例外](#sdk-us-001)', '', 'SDK-CASE-044: admission view must link to its story exception'),
            ('- 跨类型例外。SDK-CASE-044', '- 跨类型例外。SDK-CASE-000',
             'SDK-US-001: documented category exceptions differ from catalog'),
            ('恢复后继续对话是长期会话的用户目标。', '改写后的理由。',
             'SDK-US-001: documented category exceptions differ from catalog'),
            ('| SDK-CASE-002 |', '| SDK-CASE-044 |', 'SDK-US-001 capability view: unexpected SDK-CASE-044'),
        ]:
            with self.subTest(error=error):
                document.write_text(original.replace(old, new, 1))
                self.assertIn(error, gate.check_catalog(root))

    def test_legacy_requirement_does_not_change_admission_or_documentation(self):
        root = self.copy_catalog()
        scenarios = root / 'replay/data/scenarios'
        path = scenarios / 'SDK-US-001.json'
        story = gate.read_story(path)
        for case in story['cases']:
            case['required'] = case['tier'] == 'capability'
        path.write_text(json.dumps(story))
        path = scenarios / 'bindings/codex.json'
        bindings = gate.read_json(path)
        bindings['cases']['SDK-CASE-001']['required'] = False
        bindings['cases']['SDK-CASE-050']['required'] = True
        path.write_text(json.dumps(bindings))
        self.assertEqual(gate.ADMISSION_CASES, {case['id'] for case in gate.admission_cases(self.cases(root))})
        self.assertEqual([], gate.check_catalog(root))

    def test_current_simulation_catalog_passes_without_historical_corpus(self):
        result = subprocess.run([sys.executable, str(CHECKER)], capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('8 stories, 64 cases, 18 admission', result.stdout)

    def test_public_gate_rejects_synthetic_route_and_unexplained_unavailability(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            shutil.copytree(REPLAY / 'data/scenarios', root / 'replay/data/scenarios')
            catalog = root / gate.CATALOG
            catalog.parent.mkdir(parents=True)
            shutil.copyfile(ROOT / gate.CATALOG, catalog)
            self.assertEqual([], gate.check_catalog(root))
            binding = root / 'replay/data/scenarios/bindings/codex.json'
            original = json.loads(binding.read_text())
            for mode, reason, diagnostic in [
                ('offline-only', 'synthetic check', 'invalid simulation route'),
                ('planned', '', 'unavailable route needs a reason'),
            ]:
                with self.subTest(mode=mode):
                    changed = json.loads(json.dumps(original))
                    changed['cases']['SDK-CASE-001']['execution'] = {'mode': mode, 'reason': reason}
                    binding.write_text(json.dumps(changed))
                    self.assertTrue(any(diagnostic in error for error in gate.check_catalog(root)))
            binding.write_text(json.dumps(original))
            binding = binding.with_name('antigravity.json')
            changed = json.loads(binding.read_text())
            changed['cases']['SDK-CASE-099'] = changed['cases'].pop('SDK-CASE-001')
            del changed['cases']['SDK-CASE-043']['execution']
            del changed['cases']['SDK-CASE-016']
            del changed['cases']['SDK-CASE-046']
            del changed['cases']['SDK-CASE-049']
            changed['cases']['SDK-CASE-050']['required'] = 'required'
            del changed['cases']['SDK-CASE-051']['execution']
            changed['cases']['SDK-CASE-047']['recordingConnections'] = ['probe']
            binding.write_text(json.dumps(changed))
            errors = gate.check_catalog(root)
            self.assertIn('antigravity/SDK-CASE-001: explicit binding missing', errors)
            self.assertIn('antigravity/SDK-CASE-016: explicit binding missing', errors)
            self.assertIn('antigravity/SDK-CASE-043: explicit execution mode and reason required', errors)
            self.assertIn('antigravity/SDK-CASE-046: explicit binding missing', errors)
            self.assertIn('antigravity/SDK-CASE-047: invalid recording connections', errors)
            self.assertIn('antigravity/SDK-CASE-099: binding must identify a catalog case', errors)
            self.assertIn('antigravity/SDK-CASE-049: explicit binding missing', errors)
            self.assertIn('antigravity/SDK-CASE-050: legacy recording requirement override must be a boolean', errors)
            self.assertIn('antigravity/SDK-CASE-051: explicit execution mode and reason required', errors)

    def test_case_mapping_rejects_unknown_owner_or_duplicate_identity(self):
        case = {'id': 'SDK-CASE-001', 'storyId': 'SDK-US-001', 'tier': 'admission', 'category': 'prompt'}
        self.assertEqual([], gate.case_mapping_errors(['SDK-US-001'], [case]))
        self.assertIn('SDK-CASE-001: unknown story owner', gate.case_mapping_errors(['SDK-US-002'], [case]))
        self.assertEqual(['SDK-CASE-001: duplicate case ID'], gate.case_mapping_errors(['SDK-US-001'], [case, case]))
        self.assertEqual(['SDK-US-001.01: invalid independent case ID'],
                         gate.case_mapping_errors(['SDK-US-001'], [dict(case, id='SDK-US-001.01')]))

    def test_inventory_reports_missing_duplicate_and_unexpected_ids(self):
        expected = {"SDK-US-001", "SDK-US-002"}
        self.assertEqual([], gate.inventory_errors("SDK-US", expected, ["SDK-US-001", "SDK-US-002"]))
        errors = gate.inventory_errors("SDK-US", expected, ["SDK-US-001", "SDK-US-001", "SDK-US-020"])
        self.assertEqual(["SDK-US: missing SDK-US-002", "SDK-US: unexpected SDK-US-020", "SDK-US: duplicate SDK-US-001"], errors)

    def test_relative_links_resolve_from_each_document(self):
        root = REPLAY
        self.assertEqual([], gate.link_errors(root / "docs/development.md", "[ok](development.md) [web](https://example.org)"))
        errors = gate.link_errors(root / "docs/development.md", "[bad](missing-issue8-file.md)")
        self.assertEqual(1, len(errors))
        self.assertIn("missing-issue8-file.md", errors[0])

    def test_local_fragment_must_name_a_real_heading(self):
        root = REPLAY
        path = root / "docs/development.md"
        self.assertEqual([], gate.link_errors(path, "[ok](development.md#环境与结果)"))
        errors = gate.link_errors(path, "[bad](development.md#missing-evidence-heading)")
        self.assertEqual(1, len(errors))
        self.assertIn("missing-evidence-heading", errors[0])


if __name__ == "__main__":
    unittest.main()
