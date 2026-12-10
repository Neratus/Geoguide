#!/usr/bin/env python3
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('ci', Path(__file__).with_name('run-ci-integration.py'))
ci = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ci)


class IsolationTest(unittest.TestCase):
    def simulate(self, fail=False):
        calls, paths = [], []
        def run(cmd, **kwargs):
            calls.append(cmd)
            env = kwargs['env']
            self.assertNotIn('COMPOSE_PROJECT_NAME', env)
            self.assertNotIn('GEOGUIDE_SMTP_PASSWORD', env)
            if cmd[0] == 'make':
                path = Path(env['GEOGUIDE_TEST_CONFIG'])
                paths.append(path)
                self.assertEqual(path.stat().st_mode & 0o777, 0o600)
                data = json.loads(path.read_text())
                self.assertEqual(data['database']['postgres']['dbname'], 'geoguide_ci')
                self.assertEqual(data['database']['postgres']['password'], env['DB_PASSWORD'])
                self.assertNotEqual(env['DB_PASSWORD'], 'production-placeholder')
                self.assertEqual(env['GEOGUIDE_TEST_REDIS_ADDR'], '127.0.0.1:49153')
                if fail:
                    raise subprocess.CalledProcessError(1, cmd)
            else:
                self.assertIn('--env-file', cmd)
                self.assertTrue(cmd[cmd.index('-p')+1].startswith('geoguide-ci-'))
            if 'port' in cmd:
                port = {'5432': 49152, '6379': 49153, '8333': 49154}[cmd[-1]]
                return subprocess.CompletedProcess(cmd, 0, stdout=f'127.0.0.1:{port}\n')
            return subprocess.CompletedProcess(cmd, 0, stdout='')
        with patch.dict(os.environ, {'COMPOSE_PROJECT_NAME': 'production', 'DB_PASSWORD': 'production-placeholder', 'GEOGUIDE_SMTP_PASSWORD': 'production-placeholder', 'DOCKER_HOST': 'unix:///tmp/docker.sock', 'DOCKER_CONTEXT': ''}), patch.object(ci.subprocess, 'run', side_effect=run):
            if fail:
                with self.assertRaises(subprocess.CalledProcessError):
                    ci.main()
            else:
                ci.main()
        self.assertIn('down', calls[-1])
        self.assertIn('--volumes', calls[-1])
        self.assertEqual(len(paths), 1)
        self.assertFalse(paths[0].exists())

    def test_success_cleanup(self):
        self.simulate()

    def test_failure_cleanup(self):
        self.simulate(fail=True)


if __name__ == '__main__':
    unittest.main()
