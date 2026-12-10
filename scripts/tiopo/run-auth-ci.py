#!/usr/bin/env python3
"""Run every required auth suite on its own disposable stand, fail closed."""
import argparse
import json
from pathlib import Path
import subprocess
import signal
import sys
import tempfile
import xml.etree.ElementTree as ET

from bdd_reports import Case, FEATURES, JOURNEY_NAMES, expected_labels, write_allure, write_junit

ROOT = Path(__file__).resolve().parents[2]
FEATURE_DIR = ROOT / 'internal/e2e/auth/features'


def expected_names(suite):
    if suite == 'journey':
        return list(JOURNEY_NAMES)
    labels = expected_labels(suite, FEATURE_DIR)
    counts = {}
    result = []
    for name, _ in labels:
        counts[name] = counts.get(name, 0) + 1
        if sum(n == name for n, _ in labels) > 1:
            result.append(f'{name} (reported example {counts[name]})')
        else:
            result.append(name)
    return result


def normalized_report(path, suite):
    root = ET.parse(path).getroot()
    names = expected_names(suite)
    nodes = root.findall('testcase')
    if root.tag != 'testsuite' or root.get('name') != suite or len(nodes) != len(names):
        raise ValueError('invalid report structure')
    if [node.get('name') for node in nodes] != names:
        raise ValueError('missing, duplicate or reordered test cases')
    cases = []
    for node, name in zip(nodes, names):
        status = 'passed'
        if node.find('failure') is not None or node.find('error') is not None:
            status = 'failed'
        elif node.find('skipped') is not None:
            status = 'skipped'
        cases.append(Case(name, status, '' if status == 'passed' else 'Scenario/action failed or was not completed'))
    return cases


def run_child(args, cwd):
    with subprocess.Popen(args, cwd=cwd) as proc:
        try:
            return subprocess.CompletedProcess(args, proc.wait())
        except KeyboardInterrupt:
            # Forward cancellation to the stand owner, which has a finally cleanup.
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=150)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            raise


def execute(mode, output, runner=run_child):
    suites = list(FEATURES) if mode in ('bdd', 'all') else []
    if mode in ('journey', 'all'):
        suites.append('journey')
    # A new report directory is mandatory: previous evidence cannot be reused.
    output = Path(output)
    output.mkdir(parents=True, exist_ok=False, mode=0o700)
    results = []
    for suite in suites:
        names = expected_names(suite)
        with tempfile.TemporaryDirectory(prefix='geoguide-auth-report-') as tmp:
            report = Path(tmp) / 'junit.xml'
            args = [sys.executable, '-u', str(ROOT / 'scripts/tiopo/check-bdd.py')]
            args += ['--journey'] if suite == 'journey' else ['--godog', suite]
            args += ['--report', str(report)]
            try:
                code = runner(args, cwd=ROOT).returncode
            except OSError:
                code = 1
            try:
                cases = normalized_report(report, suite)
                valid = True
            except (OSError, ValueError, ET.ParseError):
                cases = [Case(name, 'skipped', 'No valid evidence produced') for name in names]
                valid = False
        passed = sum(c.status == 'passed' for c in cases)
        failed = sum(c.status == 'failed' for c in cases)
        skipped = sum(c.status == 'skipped' for c in cases)
        ok = code == 0 and valid and passed == len(names)
        # Even if the test assertions passed, failed cleanup or runner exit must
        # remain visible in JUnit/Allure. Count this separately from test cases.
        published = list(cases)
        if not ok and (code != 0 or not valid):
            published.append(Case('__stand_or_runner__', 'failed', 'Stand, runner, report validation or cleanup failed'))
        write_junit(output / (suite + '.xml'), suite, published)
        write_allure(output, 'GeoGuide auth / ' + suite, published)
        results.append({'suite': suite, 'expected': len(names), 'passed': passed,
                        'failed': failed, 'skipped': skipped, 'runner_exit': code,
                        'valid_report': valid, 'success': ok})
        print(f'{suite}: {passed}/{len(names)} passed; {"PASS" if ok else "FAIL"}', flush=True)
    ok = all(r['success'] for r in results)
    summary = {'mode': mode, 'success': ok, 'suites': results,
               'expected': sum(r['expected'] for r in results), 'passed': sum(r['passed'] for r in results)}
    (output / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    print(f'Auth {mode}: {summary["passed"]}/{summary["expected"]}; {"PASS" if ok else "FAIL"}', flush=True)
    return 0 if ok else 1


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--mode', choices=('bdd', 'journey', 'all'), default='all')
    p.add_argument('--output', type=Path, required=True, help='new report directory; never overwritten')
    args = p.parse_args()
    try:
        return execute(args.mode, args.output)
    except (OSError, ValueError, ET.ParseError, KeyboardInterrupt):
        print('Auth CI failed: output directory exists, report generation failed, or manifest invalid', file=sys.stderr)
        return 1


if __name__ == '__main__':
    def interrupted(signum, frame):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM, interrupted)
    raise SystemExit(main())
