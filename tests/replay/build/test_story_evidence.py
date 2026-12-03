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
    def test_catalog_classifies_admission_and_preserves_legacy_ids(self):
        cases, _ = gate.recording_mapping(ROOT)
        self.assertEqual(61, len(cases))
        self.assertEqual({f'SDK-CASE-{n:03}' for n in range(1, 62)}, {case['id'] for case in cases})
        admission = {1, 5, 6, 8, 9, 10, 11, 21, 22, 23, 27, 30, 31, 43, 44, 45, 46, 47}
        actual = [case for case in cases if case['tier'] == 'admission']
        self.assertEqual({f'SDK-CASE-{n:03}' for n in admission}, {case['id'] for case in actual})
        self.assertEqual(43, sum(case['tier'] == 'capability' for case in cases))
        self.assertEqual(
            {'config': 5, 'tools': 3, 'prompt': 2, 'approval': 4, 'history': 1, 'lifecycle': 3},
            Counter(case['category'] for case in actual),
        )

    def test_new_admission_steps_and_recording_bounds(self):
        cases, _ = gate.recording_mapping(ROOT)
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

    def test_capability_backlog_matches_provider_bindings_without_material(self):
        cases, _ = gate.recording_mapping(ROOT)
        providers = gate.read_bindings(REPLAY / 'data/scenarios')
        rows = {(row['provider'], row['caseId']): row
                for row in json.loads((REPLAY / 'data/index.json').read_text())['cases']}
        for case in cases:
            case_id = case['id']
            if case_id not in gate.CAPABILITY_BACKLOG:
                continue
            with self.subTest(case=case_id):
                self.assertEqual('capability', case['tier'])
                self.assertEqual('planned', case['implementation'])
                self.assertFalse(case['required'])
                self.assertEqual(gate.CAPABILITY_BACKLOG[case_id], case['category'])
                for provider, document in providers.items():
                    mode = document['cases'][case_id]['execution']['mode']
                    row = rows[provider, case_id]
                    self.assertEqual('optional', row['requirement'])
                    self.assertEqual('missing', row['adoption'])
                    self.assertNotIn('materials', row)
                    verification = 'unsupported' if mode == 'unsupported' else 'unverified'
                    self.assertEqual(verification, row['verification'])

    def test_revised_cases_check_only_their_scoped_evidence(self):
        cases, _ = gate.recording_mapping(ROOT)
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
                ('tier', 'admission', '"capability"', 'expected admission/prompt'),
                ('tier', 'admission', '["admission", "capability"]', 'tier must be admission or capability'),
                ('category', 'prompt', None, 'category must be a known case category'),
                ('category', 'prompt', '"unknown"', 'category must be a known case category'),
                ('category', 'prompt', '["prompt"]', 'category must be a known case category'),
                ('category', 'prompt', '"history"', 'expected admission/prompt'),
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
            catalog.write_text(catalog.read_text().replace('| SDK-CASE-001 | SDK-US-001 | admission |',
                                                           '| SDK-CASE-001 | SDK-US-001 | capability |', 1))
            self.assertIn('SDK-CASE-001: documented and configured tiers differ', gate.check_catalog(root))

    def test_requirements_are_independent_of_provider_routes(self):
        cases, rows = gate.recording_mapping(ROOT)
        by_id = {case['id']: case for case in cases}
        optional = {"SDK-CASE-003", "SDK-CASE-038", "SDK-CASE-025", "SDK-CASE-026"}
        self.assertEqual(optional | gate.CAPABILITY_BACKLOG.keys(),
                         {case['id'] for case in cases if not case['required']})
        self.assertTrue(by_id['SDK-CASE-012']['required'])
        approval = next(row for row in rows if row.startswith('| SDK-CASE-012 |'))
        self.assertIn('| required |', approval)
        self.assertIn('| live-selected-path | live-selected-path |', approval)
        for case_id in ('SDK-CASE-017', 'SDK-CASE-032'):
            row = next(row for row in rows if row.startswith('| ' + case_id + ' |'))
            self.assertIn('| required (claude optional) |', row)

    def test_current_simulation_catalog_passes_without_historical_corpus(self):
        result = subprocess.run([sys.executable, str(CHECKER)], capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('8 stories, 61 cases, 18 admission', result.stdout)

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
            changed['cases']['SDK-CASE-050']['required'] = True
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
            self.assertIn('antigravity/SDK-CASE-050: capability backlog binding must be optional', errors)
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
        self.assertEqual([], gate.inventory_errors("| SDK-US-001 | x |\n| SDK-US-002 | y |", "SDK-US", expected))
        errors = gate.inventory_errors("| SDK-US-001 | x |\n| SDK-US-001 | y |\n| SDK-US-020 | z |", "SDK-US", expected)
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
