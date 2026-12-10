"""Private host runtime files and safe diagnostics for disposable SeaweedFS."""
import json
import os
import stat
import subprocess


def write_s3_config(path, value):
    # The host directory must remain inaccessible to other unprivileged users.
    # Only the individual file is bind-mounted read-only inside SeaweedFS, which
    # drops privileges to UID 1000 (not necessarily the runner's UID).
    parent = path.parent.stat()
    if parent.st_uid != os.getuid() or stat.S_IMODE(parent.st_mode) != 0o700:
        raise RuntimeError('S3 runtime directory must be owned by the caller and mode 0700')
    with os.fdopen(os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w') as stream:
        json.dump(value, stream)
        stream.flush()
        os.fchmod(stream.fileno(), 0o644)


# Do not publish arbitrary log lines: the service can include credential material.
MARKERS = (
    ('permission denied', 'permission denied'),
    ('operation not permitted', 'operation not permitted'),
    ('no such file or directory', 'missing file or directory'),
    ('no space left on device', 'disk space exhausted'),
    ('address already in use', 'address already in use'),
    ('cannot assign requested address', 'cannot bind requested address'),
    ('illegal instruction', 'illegal instruction'),
    ('flag provided but not defined', 'unsupported flag'),
    ('read-only file system', 'read-only filesystem'),
    ('invalid character', 'possible invalid configuration syntax'),
    ('connection refused', 'connection refused'),
    ('out of memory', 'out of memory'),
)


def seaweed_diagnostics(command, env, cwd):
    try:
        result = subprocess.run(command + ['logs', '--no-color', '--tail', '150', 'seaweedfs'],
                                env=env, cwd=cwd, capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        print('SeaweedFS diagnostic: logs unavailable', flush=True)
        return
    if result.returncode:
        print('SeaweedFS diagnostic: logs unavailable', flush=True)
        return
    output = (result.stdout or '').lower()
    matches = [label for pattern, label in MARKERS if pattern in output]
    for label in matches:
        print('SeaweedFS diagnostic: ' + label, flush=True)
    if not matches:
        print('SeaweedFS diagnostic: no recognized error marker (raw logs withheld)', flush=True)
