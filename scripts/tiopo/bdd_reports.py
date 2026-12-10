"""Normalize auth test evidence; publish only static labels and status, never raw payloads."""
from collections import Counter
from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import re
import uuid
import xml.etree.ElementTree as ET

FEATURES = {'registration': 5, 'authentication': 7, 'two_factor': 7,
            'lockout': 5, 'password_change': 7, 'password_recovery': 4}
JOURNEY = (
    'register_pending', 'deny_login_before_activation', 'receive_registration_email',
    'activate_account', 'login_and_read_profile', 'rotate_refresh_and_use_access',
    'enable_email_second_factor', 'reject_session_before_enrollment',
    'reject_wrong_password_without_otp', 'issue_email_login_challenge_without_session',
    'receive_login_email', 'reject_wrong_second_factor', 'complete_second_factor_and_access_profile',
    'authorize_voluntary_password_change_with_fresh_factor', 'change_password_without_session',
    'reject_session_before_password_change', 'reject_old_password_and_challenge_new_password',
    'login_with_new_password_and_second_factor', 'recover_password_via_email_without_session',
    'reject_session_before_recovery', 'reject_old_password_and_require_factor_after_recovery',
    'login_with_recovered_password_and_second_factor', 'logout_and_clear_cookie',
    'reject_logged_out_access_and_refresh')
JOURNEY_NAMES = tuple(f'{i:02d}_{name}' for i, name in enumerate(JOURNEY, 1))


@dataclass(frozen=True)
class Case:
    name: str
    status: str
    reason: str = ''


def expected_labels(feature, source_dir):
    """The current suite has one outline with a single Examples table."""
    lines = (Path(source_dir) / (feature + '.feature')).read_text().splitlines()
    labels = []
    for i, line in enumerate(lines):
        match = re.match(r'^\s*Scenario( Outline)?:\s*(.+)$', line)
        if not match:
            continue
        name = match[2].strip()
        if match[1]:
            rows = []
            for row in lines[i+1:]:
                if re.match(r'^\s*Scenario(?: Outline)?:', row):
                    break
                if row.strip().startswith('|'):
                    rows.append(row.strip().strip('|').strip())
            if not rows or rows[0] != 'identifier':
                raise ValueError('unsupported outline shape')
            labels.extend((name, f'{name} [{row}]') for row in rows[1:])
        else:
            labels.append((name, name))
    if len(labels) != FEATURES[feature] or len({label for _, label in labels}) != len(labels):
        raise ValueError('feature manifest count mismatch')
    return labels


def read_bdd(path, feature, source_dir):
    labels = expected_labels(feature, source_dir)
    root = ET.parse(path).getroot()
    if root.tag not in ('testsuite', 'testsuites'):
        raise ValueError('not a JUnit report')
    nodes = list(root.iter('testcase'))
    expected = Counter(name for name, _ in labels)
    by_name = {name: [] for name in expected}
    for node in nodes:
        name = node.get('name', '')
        # Godog outline cases can share the title or append example information.
        matches = [title for title in expected if name == title or name.startswith(title + ' ') or name.startswith(title + ':') or name.startswith(title + '#')]
        if len(matches) != 1:
            raise ValueError('unexpected scenario in JUnit')
        by_name[matches[0]].append(node)
    if len(nodes) != len(labels) or any(len(by_name[n]) != count for n, count in expected.items()):
        raise ValueError('missing or duplicate scenarios in JUnit')
    cases = []
    # Outline rows may not carry their parameter values in Godog XML. Do not
    # attribute a result to an individual example unless it is identifiable.
    for name in expected:
        for i, node in enumerate(by_name[name], 1):
            label = name if expected[name] == 1 else f'{name} (reported example {i})'
            status = 'passed'
            if node.find('failure') is not None or node.find('error') is not None:
                status = 'failed'
            elif node.find('skipped') is not None:
                status = 'skipped'
            cases.append(Case(label, status, '' if status == 'passed' else 'Godog reported a non-passing scenario'))
    # Reject inconsistent suite counters, when supplied. Some formatters omit them.
    for suite in root.iter('testsuite'):
        for attr, tag in [('tests', 'testcase'), ('failures', 'failure'), ('errors', 'error'), ('skipped', 'skipped')]:
            if attr in suite.attrib and int(suite.attrib[attr]) != len(list(suite.iter(tag))):
                raise ValueError('inconsistent JUnit counters')
    return cases


def read_journey(path):
    prefix = 'TestAuthJourney/'
    names = set(JOURNEY_NAMES)
    starts, ends, parents = [], {}, []
    active = None
    with Path(path).open(encoding='utf-8', errors='strict') as stream:
        for line in stream:
            try:
                event = json.loads(line)
            except ValueError:
                continue  # Docker progress / non-JSON compiler output is not evidence.
            if not isinstance(event, dict):
                continue
            test, action = event.get('Test', ''), event.get('Action')
            if test == 'TestAuthJourney' and action in ('run', 'pass', 'fail', 'skip'):
                if active is not None or (action == 'run' and parents) or (action != 'run' and parents != ['run']):
                    raise ValueError('invalid journey parent lifecycle')
                parents.append(action)
            if not isinstance(test, str) or not test.startswith(prefix):
                continue
            name = test[len(prefix):]
            if name not in names:
                raise ValueError('unexpected journey subtest')
            if action == 'run':
                if active is not None or parents != ['run'] or name in starts:
                    raise ValueError('invalid journey action lifecycle')
                starts.append(name)
                active = name
            elif action in ('pass', 'fail', 'skip'):
                if name in ends or active != name or parents != ['run']:
                    raise ValueError('invalid journey terminal event')
                active = None
                ends[name] = {'pass': 'passed', 'fail': 'failed', 'skip': 'skipped'}[action]
    if starts != list(JOURNEY_NAMES[:len(starts)]) or set(ends) - set(starts):
        raise ValueError('journey action order or identity mismatch')
    cases = [Case(name, ends.get(name, 'skipped'), '' if ends.get(name) == 'passed' else 'Action failed or was not completed') for name in JOURNEY_NAMES]
    parent_ok = parents == ['run', 'pass'] and len(starts) == len(JOURNEY_NAMES) and len(ends) == len(JOURNEY_NAMES)
    return cases, parent_ok


def write_junit(path, suite, cases):
    root = ET.Element('testsuite', name=suite, tests=str(len(cases)),
                      failures=str(sum(c.status == 'failed' for c in cases)),
                      skipped=str(sum(c.status == 'skipped' for c in cases)), errors='0')
    for case in cases:
        node = ET.SubElement(root, 'testcase', classname=suite, name=case.name)
        if case.status != 'passed':
            ET.SubElement(node, 'failure' if case.status == 'failed' else 'skipped', message=case.reason)
    with Path(path).open('xb') as f:
        ET.ElementTree(root).write(f, encoding='utf-8', xml_declaration=True)


def write_allure(directory, suite, cases):
    for case in cases:
        identifier = uuid.uuid4().hex
        full = f'{suite}/{case.name}'
        result = {'uuid': identifier, 'historyId': hashlib.sha256(full.encode()).hexdigest(),
                  'fullName': full, 'name': case.name, 'status': case.status, 'stage': 'finished',
                  'labels': [{'name': 'suite', 'value': suite}],
                  'statusDetails': {'message': case.reason} if case.reason else {}}
        with (Path(directory) / (identifier + '-result.json')).open('x') as out:
            json.dump(result, out, ensure_ascii=False)
