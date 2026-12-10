#!/usr/bin/env python3
"""Disposable TIOPO.5.1 infrastructure smoke. Never print credentials or bodies."""
import argparse
import base64
import email.policy
import http.cookiejar
import json
import os
from email.parser import Parser
from pathlib import Path
import re
import secrets
import signal
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET

from bdd_reports import FEATURES, read_bdd, read_journey, write_junit
from stand_runtime import write_s3_config, seaweed_diagnostics

ROOT = Path(__file__).resolve().parents[2]
API = 'http://127.0.0.1:18095'
MAIL = 'http://127.0.0.1:18096'
DB = 'geoguide_tiopo_bdd'


def key():
    return base64.b64encode(secrets.token_bytes(32)).decode('ascii')


def runtime(directory):
    values = {f'BDD_{name}_KEY': key() for name in ('OTP', 'OUTBOX', 'RATE', 'JWT')}
    values.update(BDD_DB_PASSWORD=secrets.token_hex(32), BDD_TOTP_KEYS='bdd:' + key(),
                  BDD_RUNTIME=str(directory))
    access, secret = secrets.token_hex(16), secrets.token_hex(32)
    values.update(BDD_S3_ACCESS=access, BDD_S3_SECRET=secret)
    config = {
        'app': {'name': 'GeoGuide BDD', 'version': '1.0.0'},
        'database': {'primary_type': 'postgres', 'cache_type': 'redis',
                     'postgres': {'host': 'postgres', 'port': 5432, 'user': 'bdd_user',
                                  'password': values['BDD_DB_PASSWORD'], 'dbname': DB, 'sslmode': 'disable'},
                     'redis': {'host': 'redis', 'port': 6379, 'password': '', 'db': 0},
                     'minio': {'endpoint': 'seaweedfs:8333', 'access_key': access,
                               'secret_key': secret, 'bucket': 'static', 'use_ssl': False},
                     'auth': {'jwt_secret': values['BDD_JWT_KEY']}},
        'smtp': {'host': 'mailhog', 'port': 1025, 'from': 'noreply@geoguide.test',
                 'username': '', 'password': '', 'tls_mode': 'plain', 'template_dir': 'templates/email'},
        'logging': {'level': 'info', 'file': 'logs/app.log', 'max_size_mb': 10,
                    'max_backups': 2, 'max_age_days': 1}, 'cli': {'interactive': False},
    }
    storage = {'identities': [{'name': 'bdd', 'credentials': [{'accessKey': access, 'secretKey': secret}],
                               'actions': ['Admin', 'Read', 'Write', 'List', 'Tagging']}]}
    # JSON is a valid subset of YAML. Never write these files inside the repository.
    with os.fdopen(os.open(directory / 'bdd.yaml', os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w') as stream:
        json.dump(config, stream)
    write_s3_config(directory / 's3.json', storage)
    return values


def request(opener, url, expected=200, payload=None, token=None):
    headers = {'Accept': 'application/json', 'Origin': API, 'X-GeoGuide-CSRF': '1'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    data = None
    if payload is not None:
        data = json.dumps(payload).encode()
        headers['Content-Type'] = 'application/json'
    req = urllib.request.Request(url, data=data, headers=headers)
    try:
        with opener.open(req, timeout=5) as response:
            status, body = response.status, response.read(2_000_000)
    except urllib.error.HTTPError as error:
        status, body = error.code, b''
        error.close()
    if status != expected:
        raise RuntimeError(f'{req.get_method()} {req.selector.split("?")[0]}: expected {expected}, got {status}')
    return body


def wait_for(label, probe, seconds=90):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        try:
            result = probe()
            if result:
                print(f'PASS {label}', flush=True)
                return result
        except (OSError, ValueError, RuntimeError):
            pass
        time.sleep(1)
    raise RuntimeError(f'timeout: {label}')


def registration_code(messages, recipient):
    for item in messages.get('items', []):
        if not any(f'{a.get("Mailbox", "")}@{a.get("Domain", "")}'.lower() == recipient
                   for a in item.get('To', [])):
            continue
        raw = item.get('Raw', {}).get('Data', '')
        msg = Parser(policy=email.policy.default).parsestr(raw)
        for part in msg.walk():
            if part.get_content_type() not in ('text/html', 'text/plain'):
                continue
            body = part.get_content()
            # Match the actual registration template, not an arbitrary six-digit number.
            found = re.search(r'Ваш код подтверждения:\s*(?:<strong>\s*)?([0-9]{6})(?![0-9])', body)
            if found:
                return found.group(1)
    return None


def smoke():
    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(jar))
    wait_for('API /health', lambda: request(opener, API + '/health'))
    wait_for('API /ready', lambda: request(opener, API + '/ready'))
    wait_for('MailHog API', lambda: request(opener, MAIL + '/api/v2/messages?limit=50'))
    name = 'bdd_' + secrets.token_hex(8)
    recipient = name + '@geoguide.test'
    password = secrets.token_urlsafe(32)
    base = API + '/api/v1/auth'
    registration = json.loads(request(opener, base + '/register', 201, {'username': name, 'email': recipient}))
    if registration.get('emailVerified') is not False or not registration.get('verificationId') or registration.get('token') or list(jar):
        raise RuntimeError('invalid pending registration state')
    print('PASS registration pending (no session)', flush=True)
    code = wait_for('registration OTP via SMTP/MailHog', lambda: registration_code(
        json.loads(request(opener, MAIL + '/api/v2/messages?limit=50')), recipient))
    verified = json.loads(request(opener, base + '/verify', 200, {
        'verificationId': registration['verificationId'], 'code': code, 'newPassword': password}))
    if verified.get('emailVerified') is not True:
        raise RuntimeError('activation not confirmed')
    print('PASS email activation', flush=True)
    login = json.loads(request(opener, base + '/login', 200, {'identifier': recipient, 'password': password}))
    if not login.get('token') or login.get('requiresTwoFactor') is not False or not any(c.name == 'geoguide_refresh' for c in jar):
        raise RuntimeError('normal session not issued')
    request(opener, base + '/profile', token=login['token'])
    print('PASS login and protected profile', flush=True)


def safe_diagnostics(output):
    # Fixed allowlist from startup code. Never display raw logs or interpolated details.
    for message in ('Failed to load config', 'Failed to init logger', 'migrations failed',
                    'failed to init repositories', 'invalid TOTP keyring configuration',
                    'TOTP storage is not ready', 'invalid verification crypto configuration',
                    'invalid rate-limit crypto configuration', 'failed to initialize email notifier',
                    'invalid JWT configuration', 'invalid authentication timing configuration',
                    'invalid password lifetime configuration', 'invalid session HTTP configuration',
                    'failed to init rate limiter', 'server failed', 'failed to check bucket',
                    'failed to create bucket', 'failed to ping postgres'):
        if message in output:
            print('Diagnostic: ' + message, flush=True)
    for state in sorted(set(re.findall(r'SQLSTATE ([0-9A-Z]{5})', output))):
        print('Diagnostic: SQLSTATE ' + state, flush=True)


def main():
    parser = argparse.ArgumentParser(description="Isolated GeoGuide auth test stand")
    parser.add_argument("--godog", choices=tuple(FEATURES), help="run one strict BDD feature instead of the 5.1 smoke")
    parser.add_argument("--journey", action="store_true", help="run the ordered authentication integration test on its own stand")
    parser.add_argument("--report", type=Path, help="new sanitized JUnit output file (required with --godog, optional with --journey)")
    args = parser.parse_args()
    if args.godog and args.journey:
        parser.error("--godog and --journey are mutually exclusive")
    if (args.godog and not args.report) or (args.report and not (args.godog or args.journey)):
        parser.error("--godog requires --report; --report is only for Godog or Journey")
    run_suite = bool(args.godog or args.journey)
    api_services = ["api", "api-no-expiry"] if args.godog == "password_change" else ["api"]
    if args.report and args.report.exists():
        parser.error("report destination already exists")
    if run_suite and not (ROOT / "internal/e2e/auth/go.sum").is_file():
        raise RuntimeError("missing BDD go.sum; prepare dependency lock before execution")
    # No production config, inherited Compose project, env-file or application credentials.
    if not (ROOT / 'internal/repository/config/config.go').is_file():
        raise RuntimeError('missing internal/repository/config/config.go in local checkout')
    env = {k: v for k, v in os.environ.items() if not k.startswith(('COMPOSE_', 'BDD_'))}
    # Refuse remote Docker endpoints: test data and private mounts stay local.
    host = env.get('DOCKER_HOST')
    if env.get('DOCKER_CONTEXT') or not host:
        host = subprocess.check_output(['docker', 'context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'],
                                       env=env, text=True, timeout=15).strip()
    if not host.startswith('unix://'):
        raise RuntimeError('local Unix-socket Docker context required')
    project = 'geoguide-tiopo-bdd-' + secrets.token_hex(6)
    with tempfile.TemporaryDirectory(prefix='geoguide-bdd-') as tmp:
        env.update(runtime(Path(tmp).resolve()))
        if run_suite:
            env.update(BDD_RUN_ID=project, BDD_FEATURE=args.godog or "journey",
                       BDD_UID=str(os.getuid()), BDD_GID=str(os.getgid()))
            (Path(tmp) / 'report').mkdir(mode=0o700)
        cmd = ['docker', 'compose', '--env-file', '/dev/null', '--project-directory', str(ROOT),
               '-p', project, '-f', str(ROOT / 'docker-compose.bdd.yml')]
        if run_suite:
            cmd += ['-f', str(ROOT / 'docker-compose.bdd-runner.yml')]
        if args.godog == "password_change":
            cmd += ["--profile", "password-policy-disabled"]
        def compose(*args, timeout=600):
            # Migration logs may contain connection diagnostics; never echo them.
            quiet = args[0] == 'run'
            result = subprocess.run(cmd + list(args), env=env, cwd=ROOT, timeout=timeout,
                                    stdout=subprocess.PIPE if quiet else None,
                                    stderr=subprocess.STDOUT if quiet else None, text=True)
            if result.returncode:
                if quiet:
                    safe_diagnostics(result.stdout or '')
                raise RuntimeError(f'Compose {args[0]} failed (exit {result.returncode})')
        print('Isolated Compose project: ' + project, flush=True)
        compose('config', '--quiet', timeout=30)
        try:
            compose('build', *api_services, timeout=1800)
            compose('up', '-d', '--wait', '--wait-timeout', '150', 'postgres', 'redis', 'seaweedfs', 'mailhog', timeout=240)
            compose('run', '--rm', '--no-deps', 'api', '-config', 'config/bdd.yaml', '-mode=migrate', timeout=120)
            print('PASS migrations', flush=True)
            compose('up', '-d', '--no-deps', *api_services, timeout=120)
            if run_suite:
                # Probe readiness without registering an extra smoke user or consuming budgets.
                http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
                wait_for('API /health', lambda: request(http, API + '/health'))
                wait_for('API /ready', lambda: request(http, API + '/ready'))
                wait_for('MailHog API', lambda: request(http, MAIL + '/api/v2/messages?limit=1'))
                # Raw runner output may include dependency/build diagnostics or test errors.
                # Keep it in the private runtime directory and publish only normalized evidence.
                raw = Path(tmp) / 'runner.jsonl'
                with raw.open('wb') as out:
                    result = subprocess.run(cmd + ['run', '--rm', '--no-deps', 'runner'], env=env,
                                            cwd=ROOT, timeout=1500, stdout=out, stderr=subprocess.STDOUT)
                report = Path(tmp) / 'report/junit.xml'
                if result.returncode:
                    # Locations only, never the dynamic assertion text/response body.
                    locations = set()
                    with raw.open(encoding='utf-8', errors='replace') as stream:
                        for line in stream:
                            try:
                                event = json.loads(line)
                            except ValueError:
                                continue
                            if isinstance(event, dict) and isinstance(event.get('Output'), str):
                                locations.update(re.findall(r'\b[a-z_]+_test\.go:[0-9]+\b', event['Output']))
                    for location in sorted(locations)[:30]:
                        print('Test diagnostic location: ' + location, flush=True)
                try:
                    if args.godog:
                        cases = read_bdd(report, args.godog, ROOT / 'internal/e2e/auth/features')
                        complete = True
                    else:
                        cases, complete = read_journey(raw)
                except (OSError, ValueError, UnicodeError, ET.ParseError):
                    raise RuntimeError('invalid, incomplete or missing auth test evidence') from None
                if args.report:
                    args.report.parent.mkdir(parents=True, exist_ok=True)
                    write_junit(args.report, args.godog or 'journey', cases)
                for case in cases:
                    print(f'{case.status.upper()} {case.name}', flush=True)
                if result.returncode or not complete or any(c.status != 'passed' for c in cases):
                    raise RuntimeError(f'auth test failed or incomplete (runner exit {result.returncode})')
            else:
                smoke()
        except (Exception, KeyboardInterrupt):
            seaweed_diagnostics(cmd, env, ROOT)
            try:
                compose('ps', '-a', timeout=20)
                logs = subprocess.run(cmd + ['logs', '--no-color', '--tail', '100', 'api'],
                                      env=env, cwd=ROOT, capture_output=True, text=True, timeout=20)
                safe_diagnostics(logs.stdout)
            except Exception:
                pass
            raise
        finally:
            # Only the freshly generated Compose project; no shared or external volumes.
            compose('down', '--volumes', '--remove-orphans', '--rmi', 'local', timeout=120)
            print('PASS isolated resources removed', flush=True)
    print('TIOPO authentication integration journey PASS' if args.journey else ('TIOPO BDD feature PASS' if args.godog else 'TIOPO.5.1 infrastructure smoke PASS (not Godog acceptance)'), flush=True)


if __name__ == '__main__':
    def interrupted(signum, frame):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM, interrupted)
    try:
        main()
    except (Exception, KeyboardInterrupt) as exc:
        # Avoid dumping response bodies, config, environment or exception payloads.
        print('TIOPO BDD stand FAIL: ' + (str(exc) if isinstance(exc, RuntimeError) else type(exc).__name__), flush=True)
        raise SystemExit(1)
