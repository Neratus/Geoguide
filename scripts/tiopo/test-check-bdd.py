import base64
import contextlib
import io
import subprocess
from stand_runtime import write_s3_config, seaweed_diagnostics
import importlib.util
import http.cookiejar
import urllib.request
import json
from pathlib import Path
import tempfile
import unittest
from email.message import EmailMessage
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('bdd', Path(__file__).with_name('check-bdd.py'))
bdd = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bdd)


class StandTests(unittest.TestCase):
    def test_runtime_independent_keys_and_storage_credentials(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp)
            env = bdd.runtime(path)
            config = json.loads((path / 'bdd.yaml').read_text())
            s3 = json.loads((path / 's3.json').read_text())
            keys = [env['BDD_' + k + '_KEY'] for k in ('OTP', 'OUTBOX', 'RATE', 'JWT')]
            keys.append(env['BDD_TOTP_KEYS'].split(':', 1)[1])
            self.assertEqual(len(set(keys)), 5)
            self.assertTrue(all(len(base64.b64decode(k, validate=True)) == 32 for k in keys))
            self.assertEqual(config['database']['postgres']['dbname'], bdd.DB)
            self.assertEqual(config['database']['postgres']['password'], env['BDD_DB_PASSWORD'])
            self.assertEqual(config['database']['minio']['secret_key'], s3['identities'][0]['credentials'][0]['secretKey'])
            self.assertEqual(config['smtp']['host'], 'mailhog')
            self.assertEqual((path / 'bdd.yaml').stat().st_mode & 0o777, 0o600)
            self.assertEqual(path.stat().st_mode & 0o777, 0o700)
            self.assertEqual((path / 's3.json').stat().st_mode & 0o777, 0o644)

    def test_s3_config_refuses_nonprivate_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp)
            path.chmod(0o755)
            try:
                with self.assertRaisesRegex(RuntimeError, '0700'):
                    write_s3_config(path / 's3.json', {})
                self.assertFalse((path / 's3.json').exists())
            finally:
                path.chmod(0o700)

    def test_seaweed_diagnostics_never_print_raw_credentials(self):
        out = io.StringIO()
        result = subprocess.CompletedProcess([], 0, stdout='permission denied secret-example', stderr='other-secret')
        with patch('stand_runtime.subprocess.run', return_value=result) as run, contextlib.redirect_stdout(out):
            seaweed_diagnostics(['docker', 'compose'], {}, Path('.'))
        self.assertIn('permission denied', out.getvalue())
        self.assertNotIn('secret', out.getvalue())
        self.assertEqual(run.call_args.args[0][-1], 'seaweedfs')

    def test_seaweed_diagnostics_unavailable(self):
        out = io.StringIO()
        with patch('stand_runtime.subprocess.run', side_effect=subprocess.TimeoutExpired([], 20)), contextlib.redirect_stdout(out):
            seaweed_diagnostics(['docker', 'compose'], {}, Path('.'))
        self.assertIn('logs unavailable', out.getvalue())

    def test_otp_recipient_and_purpose(self):
        msg = EmailMessage()
        msg.set_content('<p>Ваш код подтверждения: <strong>123456</strong></p>', subtype='html', cte='quoted-printable')
        item = {'To': [{'Mailbox': 'test', 'Domain': 'geoguide.test'}], 'Raw': {'Data': msg.as_string()}}
        self.assertEqual(bdd.registration_code({'items': [item]}, 'test@geoguide.test'), '123456')
        self.assertIsNone(bdd.registration_code({'items': [item]}, 'other@geoguide.test'))
        msg.set_content('Other code: 123456')
        item['Raw']['Data'] = msg.as_string()
        self.assertIsNone(bdd.registration_code({'items': [item]}, 'test@geoguide.test'))

    def test_smoke_complete_flow_with_simulated_http(self):
        # Exercise the actual smoke function, including real CookieJar construction.
        calls = []
        identity = {}

        def fake_request(opener, url, expected=200, payload=None, token=None):
            calls.append(url)
            if url.endswith('/health') or url.endswith('/ready'):
                return b'{}'
            if url.startswith(bdd.MAIL):
                if 'email' not in identity:
                    return b'{"items": []}'
                name, domain = identity['email'].split('@')
                msg = EmailMessage()
                msg.set_content('Ваш код подтверждения: 012345')
                return json.dumps({'items': [{'To': [{'Mailbox': name, 'Domain': domain}],
                                  'Raw': {'Data': msg.as_string()}}]}).encode()
            if url.endswith('/register'):
                self.assertEqual(expected, 201)
                self.assertNotIn('password', payload)
                identity['email'] = payload['email']
                return b'{"emailVerified": false, "verificationId": "fixture-id"}'
            if url.endswith('/verify'):
                self.assertEqual(payload['verificationId'], 'fixture-id')
                self.assertEqual(payload['code'], '012345')
                identity['password'] = payload['newPassword']
                return b'{"emailVerified": true}'
            if url.endswith('/login'):
                self.assertEqual(payload['identifier'], identity['email'])
                self.assertEqual(payload['password'], identity['password'])
                jar = next(h.cookiejar for h in opener.handlers
                           if isinstance(h, urllib.request.HTTPCookieProcessor))
                jar.set_cookie(http.cookiejar.Cookie(0, 'geoguide_refresh', 'fixture-refresh',
                    None, False, '127.0.0.1', False, False, '/api/v1/auth', True,
                    False, None, True, None, None, {'HttpOnly': None}))
                return b'{"token": "fixture-access", "requiresTwoFactor": false}'
            if url.endswith('/profile'):
                self.assertEqual(token, 'fixture-access')
                return b'{}'
            self.fail('unexpected request')

        with patch.object(bdd, 'request', side_effect=fake_request):
            bdd.smoke()
        base = bdd.API + '/api/v1/auth'
        self.assertEqual(calls, [bdd.API + '/health', bdd.API + '/ready',
            bdd.MAIL + '/api/v2/messages?limit=50', base + '/register',
            bdd.MAIL + '/api/v2/messages?limit=50', base + '/verify',
            base + '/login', base + '/profile'])

    def test_wait_timeout(self):
        with patch.object(bdd.time, 'monotonic', side_effect=[0, 100]):
            with self.assertRaisesRegex(RuntimeError, 'timeout'):
                bdd.wait_for('test', lambda: False, 1)


if __name__ == '__main__':
    unittest.main()
