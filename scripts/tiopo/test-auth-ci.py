import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
import xml.etree.ElementTree as ET

from bdd_reports import (Case, FEATURES, JOURNEY_NAMES, expected_labels,
                         read_bdd, read_journey, write_junit)

spec = importlib.util.spec_from_file_location('auth_ci', Path(__file__).with_name('run-auth-ci.py'))
ci = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ci)


class ReportTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)

    def bdd(self, feature='authentication', skip=False, missing=False, duplicate=False):
        names = [name for name, _ in expected_labels(feature, ci.FEATURE_DIR)]
        if missing:
            names.pop()
        if duplicate:
            names[-1] = names[0]
        root = ET.Element('testsuites')
        suite = ET.SubElement(root, 'testsuite', tests=str(len(names)), skipped=str(int(skip)))
        for i, name in enumerate(names):
            node = ET.SubElement(suite, 'testcase', name=name)
            if skip and i == 0:
                ET.SubElement(node, 'skipped', message='sensitive-example')
        path = self.root / 'raw.xml'
        ET.ElementTree(root).write(path)
        return path

    def events(self, count=24, parent='pass', wrong_order=False, skip=False):
        events = [{'Test': 'TestAuthJourney', 'Action': 'run'}]
        names = list(JOURNEY_NAMES[:count])
        if wrong_order:
            names[:2] = reversed(names[:2])
        for i, name in enumerate(names):
            test = 'TestAuthJourney/' + name
            events += [{'Test': test, 'Action': 'run'}, {'Test': test, 'Action': 'skip' if skip and i == 0 else 'pass'}]
        events += [{'Test': 'TestAuthJourney', 'Action': parent}]
        path = self.root / 'go.jsonl'
        path.write_text('\n'.join(json.dumps(e) for e in events))
        return path

    def test_manifest(self):
        self.assertEqual(sum(FEATURES.values()), 35)
        for feature, count in FEATURES.items():
            self.assertEqual(len(expected_labels(feature, ci.FEATURE_DIR)), count)
        source = (ci.ROOT / 'internal/e2e/auth/auth_journey_test.go').read_text()
        import re
        actions = re.findall(r'\{"([a-z_]+)", func\(', source)
        self.assertEqual(tuple(f'{i:02d}_{name}' for i, name in enumerate(actions, 1)), JOURNEY_NAMES)

    def test_bdd_all_pass(self):
        cases = read_bdd(self.bdd(), 'authentication', ci.FEATURE_DIR)
        self.assertEqual(len(cases), 7)
        self.assertTrue(all(c.status == 'passed' for c in cases))

    def test_bdd_skip_not_passed_and_no_raw_error(self):
        cases = read_bdd(self.bdd(skip=True), 'authentication', ci.FEATURE_DIR)
        self.assertEqual(cases[0].status, 'skipped')
        self.assertNotIn('sensitive-example', str(cases))

    def test_bdd_rejects_missing_and_duplicate(self):
        for args in ({'missing': True}, {'duplicate': True}):
            with self.subTest(args=args), self.assertRaises(ValueError):
                read_bdd(self.bdd(**args), 'authentication', ci.FEATURE_DIR)

    def test_journey_complete(self):
        cases, parent_ok = read_journey(self.events())
        self.assertTrue(parent_ok)
        self.assertEqual(len(cases), 24)
        self.assertTrue(all(c.status == 'passed' for c in cases))

    def test_journey_partial_and_failed_parent(self):
        for kwargs in ({'count': 23}, {'parent': 'fail'}):
            with self.subTest(kwargs=kwargs):
                _, parent_ok = read_journey(self.events(**kwargs))
                self.assertFalse(parent_ok)

    def test_journey_skip_and_wrong_order(self):
        cases, _ = read_journey(self.events(skip=True))
        self.assertEqual(cases[0].status, 'skipped')
        with self.assertRaises(ValueError):
            read_journey(self.events(wrong_order=True))

    def fake_runner(self, args, cwd, exit_code=0, omit=False, skip=False):
        suite = 'journey' if '--journey' in args else args[args.index('--godog')+1]
        path = Path(args[args.index('--report')+1])
        if not omit:
            cases = [Case(n, 'skipped' if skip and i == 0 else 'passed') for i, n in enumerate(ci.expected_names(suite))]
            write_junit(path, suite, cases)
        return subprocess.CompletedProcess(args, exit_code)

    def test_full_orchestration_and_fresh_reports(self):
        output = self.root / 'out'
        self.assertEqual(ci.execute('all', output, runner=self.fake_runner), 0)
        summary = json.loads((output / 'summary.json').read_text())
        self.assertEqual((summary['passed'], summary['expected']), (59, 59))
        self.assertEqual(len(list(output.glob('*.xml'))), 7)
        self.assertEqual(len(list(output.glob('*-result.json'))), 59)
        with self.assertRaises(FileExistsError):
            ci.execute('all', output, runner=self.fake_runner)

    def test_nonzero_with_green_report_is_failure(self):
        output = self.root / 'out'
        result = ci.execute('journey', output, runner=lambda a, cwd: self.fake_runner(a, cwd, exit_code=7))
        self.assertEqual(result, 1)
        root = ET.parse(output/'journey.xml').getroot()
        self.assertEqual(root.get('failures'), '1')
        self.assertEqual(root.get('tests'), '25')
        self.assertFalse(json.loads((output/'summary.json').read_text())['success'])

    def test_missing_and_skipped_reports_fail(self):
        for i, kwargs in enumerate(({'omit': True}, {'skip': True})):
            with self.subTest(kwargs=kwargs):
                output = self.root / str(i)
                self.assertEqual(ci.execute('journey', output, runner=lambda a, cwd: self.fake_runner(a, cwd, **kwargs)), 1)


if __name__ == '__main__':
    unittest.main()
