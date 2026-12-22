"""Offline checks of the simulation catalog and documentation gate."""
import importlib.util
from pathlib import Path
import unittest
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
    def cases(self):
        drivers = gate.read_json(REPLAY / 'data/behavior/drivers.json')
        return [dict(driver, id=key) for key, driver in drivers.items()]

    def test_current_catalog_and_guides(self):
        self.assertEqual([], gate.check_catalog(ROOT))
        self.assertEqual([], gate.check_documents(ROOT))

    def test_driver_and_binding_drift(self):
        root = self.copy_catalog()
        directory = root / 'replay/data/behavior'
        path = directory / 'bindings/codex.json'
        document = gate.read_json(path)
        del document['cases']['SDK-CASE-001']
        document['cases']['SDK-CASE-046']['recordingConnections'] = []
        document['cases']['SDK-CASE-047']['execution']['mode'] = 'synthetic'
        path.write_text(json.dumps(document))
        errors = gate.check_catalog(root)
        self.assertIn('codex/SDK-CASE-001: explicit binding missing', errors)
        self.assertIn('codex/SDK-CASE-046: invalid recording connections', errors)
        self.assertIn('codex/SDK-CASE-047: invalid simulation route', errors)
        path = directory / 'drivers.json'
        drivers = gate.read_json(path)
        del drivers['SDK-CASE-001']
        path.write_text(json.dumps(drivers))
        self.assertIn("behavior and driver inventories differ: ['SDK-CASE-001']", gate.check_catalog(root))
        path.write_text('{"duplicate": {}, "duplicate": {}}')
        self.assertIn("drivers.json: duplicate JSON key 'duplicate'", gate.check_catalog(root))

    def copy_catalog(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        shutil.copytree(REPLAY / 'data/behavior', root / 'replay/data/behavior')
        return root

    def test_explicit_connection_layouts(self):
        for provider, document in gate.read_bindings(REPLAY / 'data/behavior').items():
            for number in range(43, 62):
                key = f'SDK-CASE-{number:03}'
                with self.subTest(provider=provider, material=key):
                    self.assertIn('recordingConnections', document['cases'][key])

    def test_recording_connections_and_checks(self):
        cases = self.cases()
        by_id = {int(case['id'].split('-')[-1]): case for case in cases}
        expected = range(43, 48)
        bindings = gate.read_bindings(REPLAY / 'data/behavior')
        for number in expected:
            with self.subTest(case=number):
                case = by_id[number]
                self.assertEqual([], case['expect']['requests'])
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

    def test_revised_cases_check_only_their_scoped_evidence(self):
        cases = self.cases()
        by_id = {int(case['id'].split('-')[-1]): case for case in cases}
        send = by_id[5]
        self.assertEqual([], send['expect']['requests'])
        self.assertEqual({'progress-before-send', 'complete-native-write'}, set(send['expect']['checks']))
        self.assertIn('applied_*', ' '.join(send['expect']['outOfScope']))
        self.assertEqual({'creation-effort', 'runtime-effort'}, set(by_id[27]['expect']['checks']))
        self.assertEqual({'session-close', 'core-stop', 'stop-once', 'post-stop-rejection'},
                         set(by_id[31]['expect']['checks']))
        self.assertEqual('metadata', by_id[33]['parameters']['historyTarget'])
        self.assertEqual({'turn-grant', 'session-grant', 'deny'}, set(by_id[41]['expect']['checks']))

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
