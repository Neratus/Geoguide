#!/usr/bin/env python3
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('report', Path(__file__).with_name('go-test-report.py'))
report = importlib.util.module_from_spec(spec)
spec.loader.exec_module(report)


class ReportTest(unittest.TestCase):
    def run_case(self, test_code, report_code=0, passed=True, valid_xml=True):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for name, code in [('golurectl', report_code), ('go-junit-report', 0)]:
                tool = root/name
                if name == 'go-junit-report':
                    xml = '<testsuites><testsuite><testcase name="sample"/></testsuite></testsuites>' if valid_xml else 'broken'
                    body = "cat >/dev/null\nprintf %s '{xml}'\n".format(xml=xml)
                else:
                    body = 'if grep -q temporary_secret_123; then exit 99; fi\n'
                tool.write_text('#!/bin/sh\n'+body+'exit '+str(code)+'\n')
                tool.chmod(0o700)
            with patch.dict(os.environ, {'PATH': str(root)+':'+os.environ['PATH'], 'DB_PASSWORD': 'temporary_secret_123'}):
                event = '{"Action":"pass","Test":"TestExample"}'
                script = 'import sys; print("temporary_secret_123"); '
                if passed:
                    script += 'print('+repr(event)+'); '
                script += 'sys.exit('+str(test_code)+')'
                result = report.run_report(root/'out', [sys.executable, '-c', script])
            self.assertNotIn('temporary_secret_123', (root/'out/junit.xml').read_text())
            return result

    def test_test_failure_not_masked(self):
        self.assertEqual(self.run_case(7), 7)

    def test_converter_failure_not_masked(self):
        self.assertEqual(self.run_case(0, 3), 1)

    def test_empty_run_fails(self):
        self.assertEqual(self.run_case(0, passed=False), 1)

    def test_broken_report_fails(self):
        self.assertEqual(self.run_case(0, valid_xml=False), 1)

    def test_success(self):
        self.assertEqual(self.run_case(0), 0)


if __name__ == '__main__':
    unittest.main()
