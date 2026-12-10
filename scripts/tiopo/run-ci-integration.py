#!/usr/bin/env python3
"""Run actual postgres/redis-tagged tests against disposable local Docker services."""
import base64
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import tempfile

from stand_runtime import write_s3_config, seaweed_diagnostics

ROOT = Path(__file__).resolve().parents[2]


def private_json(path, value):
    with os.fdopen(os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w') as stream:
        json.dump(value, stream)


def main():
    # Never inherit production configuration or a pre-existing Compose project.
    prefixes = ('COMPOSE_', 'BDD_', 'CI_DB_', 'CI_RUNTIME', 'DB_', 'POSTGRES_', 'REDIS_',
                'S3_', 'GEOGUIDE_', 'E2E_', 'PG')
    env = {k: v for k, v in os.environ.items() if not k.startswith(prefixes)}
    host = env.get('DOCKER_HOST')
    if env.get('DOCKER_CONTEXT') or not host:
        host = subprocess.check_output(['docker', 'context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'],
                                       env=env, text=True, timeout=15).strip()
    if not host.startswith('unix://'):
        raise RuntimeError('local Unix-socket Docker context required')
    project = 'geoguide-ci-' + secrets.token_hex(8)
    with tempfile.TemporaryDirectory(prefix='geoguide-ci-') as directory:
        directory = Path(directory).resolve()
        password, access, secret = secrets.token_hex(32), secrets.token_hex(16), secrets.token_hex(32)
        jwt = base64.b64encode(secrets.token_bytes(32)).decode('ascii')
        write_s3_config(directory/'s3.json', {'identities': [{'name': 'ci', 'credentials': [
            {'accessKey': access, 'secretKey': secret}], 'actions': ['Admin', 'Read', 'Write', 'List', 'Tagging']}]})
        env.update(CI_DB_PASSWORD=password, CI_RUNTIME=str(directory))
        cmd = ['docker', 'compose', '--env-file', '/dev/null', '--project-directory', str(ROOT),
               '-p', project, '-f', str(ROOT/'docker-compose.ci.yml')]
        def compose(*args, capture=False, timeout=240):
            return subprocess.run(cmd+list(args), env=env, cwd=ROOT, check=True,
                                  stdout=subprocess.PIPE if capture else None,
                                  text=True, timeout=timeout).stdout
        def port(service, container_port):
            endpoint = compose('port', service, str(container_port), capture=True).strip()
            host, sep, number = endpoint.rpartition(':')
            if host != '127.0.0.1' or not sep or not number.isdigit():
                raise RuntimeError('expected a single loopback published port')
            return int(number)
        print('Isolated integration project: '+project, flush=True)
        compose('config', '--quiet')
        try:
            compose('up', '-d', '--wait', '--wait-timeout', '150')
            pg, redis, s3 = port('postgres', 5432), port('redis', 6379), port('seaweedfs', 8333)
            config = {'app': {'name': 'GeoGuide CI', 'version': '1.0.0'}, 'database': {
                'primary_type': 'postgres', 'cache_type': 'redis',
                'postgres': {'host': '127.0.0.1', 'port': pg, 'user': 'ci_user', 'password': password,
                             'dbname': 'geoguide_ci', 'sslmode': 'disable'},
                'redis': {'host': '127.0.0.1', 'port': redis, 'password': '', 'db': 0},
                'minio': {'endpoint': f'127.0.0.1:{s3}', 'access_key': access, 'secret_key': secret,
                          'bucket': 'static', 'use_ssl': False}, 'auth': {'jwt_secret': jwt}},
                'smtp': {'host': '127.0.0.1', 'port': 1, 'from': 'noreply@geoguide.test',
                         'username': '', 'password': '', 'tls_mode': 'plain', 'template_dir': 'templates/email'},
                'logging': {'level': 'info', 'file': str(directory/'test.log')}, 'cli': {'interactive': False}}
            config_path = directory/'test_config.yaml'
            private_json(config_path, config)
            env.update(GEOGUIDE_TEST_ISOLATED='1', GEOGUIDE_TEST_CONFIG=str(config_path),
                       GEOGUIDE_TEST_REDIS_ADDR=f'127.0.0.1:{redis}', DB_HOST='127.0.0.1', DB_PORT=str(pg),
                       DB_USER='ci_user', DB_PASSWORD=password, DB_NAME='geoguide_ci', DB_SSLMODE='disable',
                       REDIS_HOST='127.0.0.1', REDIS_PORT=str(redis), S3_ENDPOINT=f'127.0.0.1:{s3}',
                       S3_ACCESS_KEY=access, S3_SECRET_KEY=secret, S3_BUCKET='static', S3_USE_SSL='false',
                       GEOGUIDE_DATABASE_AUTH_JWT_SECRET=jwt)
            # make receives fresh credentials in environment, not argv or repository files.
            subprocess.run(['make', 'test-integration'], env=env, cwd=ROOT, check=True)
        except (Exception, KeyboardInterrupt):
            seaweed_diagnostics(cmd, env, ROOT)
            raise
        finally:
            compose('down', '--volumes', '--remove-orphans', timeout=120)
            print('PASS isolated integration resources removed', flush=True)


if __name__ == '__main__':
    def interrupted(*_):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM, interrupted)
    try:
        main()
    except (Exception, KeyboardInterrupt) as exc:
        print('Integration stand FAIL: '+type(exc).__name__, flush=True)
        raise SystemExit(1)
