# ТИОПО.6.2 — BDD and Auth Journey CI integration

## Scope

Install after 5.1–5.5 and 6.1. Application code, existing feature files, DB
migrations, WebLab infrastructure and benchmark results are unchanged. The
separate auth Go module remains separate from the primary application module.
This patch completes code preparation, not acceptance. It has not been run
against real Docker services or GitHub Actions in the preparation environment.

## Required CI jobs

`auth-bdd` runs helper unit tests and six feature files, one disposable Compose
project at a time (registration 5, authentication 7, two_factor 7, lockout 5,
password_change 7, password_recovery 4 = 35 cases). `auth-journey` runs the
separate `TestAuthJourney` (24 ordered actions, one technical user). CI jobs
run on separate GitHub-hosted runners; fixed localhost ports are never used by
parallel suites within one job. Do not start two local auth orchestrators at the
same time on the same machine. The existing required gate now checks six jobs:
build, unit-tests, integration-tests, e2e-tests, auth-bdd, auth-journey. Only
`success` is acceptable for every job; skipped/cancelled/failure is not success.
GitHub branch protection must be configured separately to require the gate.

## Dependency lock preparation (stage 7, not patch installation)

The BDD `go.sum` is not included because the preparation environment has no
Go 1.26 or Go proxy access. Generate it explicitly on the real checkout:

```sh
make auth-deps
```

Or use a container if Go 1.26 is not installed on the host:

```sh
docker run --rm --user "$(id -u):$(id -g)" \
  -e HOME=/tmp -e GOCACHE=/tmp/go-build -e GOMODCACHE=/tmp/go-mod \
  -e GOWORK=off -v "$PWD/internal/e2e/auth:/src" -w /src \
  golang:1.26-alpine sh -ec 'go mod tidy && go mod verify'
```

Review changes to the nested `go.mod` and `go.sum`, include both in the eventual
approved commit. Do not change main go.mod to satisfy Godog. CI refuses missing
`go.sum`; runner uses `go mod verify` and `go test -mod=readonly`. No fallback
that modifies dependency versions during a test. Dependency resolution and real
Godog formatter compatibility must be verified during acceptance.

## Evidence pipeline

`run-auth-ci.py` launches `check-bdd.py` separately per feature or journey.
`check-bdd.py` owns the temporary config, Compose project, actual API, migrations,
runner and cleanup; API, PostgreSQL, Redis, SMTP/MailHog, SeaweedFS are real.

Godog emits raw JUnit in a private runtime directory. A memory-backed writer
avoids possible double-close of the destination by Godog formatter lifecycle.
The report parser checks scenario names, counts (including the two outline
examples), errors, failures and skipped cases. When the XML does not distinguish
outline values, the normalized report names them `reported example 1/2` instead
of assigning an unverified example value. The Go suite independently checks its
before/after lifecycle counters and strict return status.

The journey runner emits Go JSON. The parser requires all 24 exact subtest
identities in order, exactly one run/terminal event each, and a passing parent
(including cleanup). Missing actions are skipped, not passed. A standalone
runner nonzero exit or invalid evidence always fails the launcher even if some
or all assertions passed. The aggregate adds a separate failed
`__stand_or_runner__` record for nonzero exit/invalid evidence so such errors
remain visible. This marker is excluded from expected test/action totals.

Raw logs, dynamic error messages, cookies, OTPs, passwords, proofs and raw XML
are not uploaded. Published JUnit and Allure records use source-derived case
names, fixed messages and outcomes only. On runner failure source locations may
be printed (no dynamic response bodies). This is deliberately conservative; it
reduces diagnostic detail. Earlier application/build startup diagnostics retain
their fixed allowlist. The reports don't include precise case durations or raw
step-level traces. Allure JSON uses UUIDs and stable history IDs. Existing
Test Summary and Allure report publication include both new artifact directories.
This does not replace existing reporting for unit/integration/legacy E2E.

`summary.json` records per-suite expected, passed, failed, skipped counts, runner
exit code and validity. For `all`, 59 is the sum of 35 cases and 24 ordered actions,
not 59 independent BDD cases. Refuse an existing output directory to avoid stale
evidence. The output folder is ignored by the existing `/allure-results-*/` rule.
One feature failing does not stop the remaining features; cancellation is
forwarded to the child to attempt its cleanup. SIGKILL or hard runner loss can
still prevent cleanup.

## Commands for stage 7

Run from the root of the local repository, after reviewing the dependency lock:

```sh
make test-auth-unit
python3 -u scripts/tiopo/check-bdd.py
make test-auth-bdd
make test-auth-journey
# Or both auth suites sequentially:
make test-auth
# Full test stack (unit, integration, legacy E2E, auth unit, auth BDD/journey):
make test-ci
```

`make test-auth` generates a fresh `allure-results-auth-<UTC>-<random>/`.
To reproduce CI with a specified new directory:

```sh
python3 -u scripts/tiopo/run-auth-ci.py --mode all --output allure-results-auth-acceptance-01
```

Single-feature diagnostics:

```sh
python3 -u scripts/tiopo/check-bdd.py --godog lockout --report /tmp/geoguide-lockout-new.xml
python3 -u scripts/tiopo/check-bdd.py --journey --report /tmp/geoguide-journey-new.xml
```

Paths must not exist. Use fresh output directories for each attempt, preserve old
reports for comparison. No working DB, Gmail secrets or Twilio keys are needed.
Before executing, verify Docker context/ports and that the local checkout contains
`internal/repository/config/config.go` and `config/domain_config.yaml` (the former
was missing in the sanitized source archive). Do not use global Docker prune,
working Compose `down -v`, or delete existing data. The local host Go version
must support the root Go module for `make test-ci`.

## Checks performed during preparation

10 Python report/orchestrator tests using synthetic reports and a fake runner:
manifest, valid cases, skipped and duplicate/missing case rejection, journey
ordering, parent failure and partial action rejection, report freshness, runner
failure with green assertions, missing/skipped reports. Existing 3 stand tests,
5 report-converter tests and 2 integration-orchestrator tests also pass (20 Python
tests total). YAML parsing, Python syntax, gofmt and Makefile dry-run done.
Synthetic 59/59 output is not evidence that real auth scenarios passed.
Full Go build, real Godog XML verification, Docker, real GitHub Actions and actual
Allure rendering are outstanding. No remote commits or branch settings changed.

## Acceptance and final explanation

Stage 7: prepare locks, smoke, helper unit tests, real isolated BDD, journey,
legacy regressions, negative pipeline tests and actual GitHub Actions evidence.
Keep outputs with run IDs; fix failures without weakening expectations. Stage 8:
complete AS-IS → TO-BE walkthrough, with each request path, Go usecase, SQL/Redis
state, security control, SMTP/outbox, testing and CI behavior, plus mapping to
all lab acceptance criteria. The initial base commit and precise source diff
will be needed for an exact comparison.
