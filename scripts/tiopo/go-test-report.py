#!/usr/bin/env python3
"""Preserve go test status, even when both report converters succeed."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile
import xml.etree.ElementTree as ET


def run_report(report_dir, command):
    report_dir = Path(report_dir)
    report_dir.mkdir(parents=True, exist_ok=True)
    # Never leave previous JUnit or test-result JSON masquerading as this run.
    for pattern in ('junit.xml', '*-result.json', '*-container.json', '*-attachment.*'):
        for path in report_dir.glob(pattern):
            if path.is_file():
                path.unlink()
    sensitive = sorted({value for name, value in os.environ.items()
                        if len(value) >= 8 and any(word in name.upper() for word in
                        ('PASSWORD', 'SECRET', 'TOKEN', 'HMAC_KEY', 'ENCRYPTION_KEY', 'RATE_LIMIT_KEY', 'TOTP_KEYS', 'ACCESS_KEY', 'JWT', 'API_KEY', 'PRIVATE_KEY'))},
                       key=len, reverse=True)
    with tempfile.TemporaryDirectory(prefix='geoguide-test-report-') as tmp:
        raw, clean = Path(tmp)/'raw', Path(tmp)/'clean'
        with raw.open('wb') as out:
            test = subprocess.run(command, stdout=out, stderr=subprocess.STDOUT)
        passed = 0
        with raw.open('r', encoding='utf-8', errors='replace') as source, clean.open('w', encoding='utf-8') as out:
            for line in source:
                try:
                    event = json.loads(line)
                    if isinstance(event, dict) and event.get('Action') == 'pass' and event.get('Test'):
                        passed += 1
                except (ValueError, TypeError):
                    pass
                for secret in sensitive:
                    line = line.replace(secret, '[REDACTED]')
                out.write(line)
        converter_status = []
        for tool, output in [(['golurectl', '-o', str(report_dir)], None),
                             (['go-junit-report', '-parser', 'gojson'], report_dir/'junit.xml')]:
            try:
                with clean.open('rb') as source:
                    if output is None:
                        result = subprocess.run(tool, stdin=source)
                    else:
                        with output.open('wb') as dest:
                            result = subprocess.run(tool, stdin=source, stdout=dest)
                converter_status.append(result.returncode)
            except OSError:
                converter_status.append(1)
        # Do not publish raw Go JSON; report converters received redacted input.
        print(f'go test exit={test.returncode}; report exits={converter_status}', flush=True)
        if test.returncode:
            return test.returncode if test.returncode > 0 else 1
        if any(converter_status) or not passed:
            return 1
        try:
            root = ET.parse(report_dir/'junit.xml').getroot()
            cases = list(root.iter('testcase'))
            if not cases or not any(c.find('skipped') is None for c in cases):
                return 1
            if any(c.find('failure') is not None or c.find('error') is not None for c in cases):
                return 1
        except (OSError, ET.ParseError):
            return 1
        return 0


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('report_dir')
    parser.add_argument('command', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if not args.command or args.command[0] != 'go':
        parser.error('expected go test command')
    raise SystemExit(run_report(args.report_dir, args.command))
