//go:build bdd

package authbdd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"testing"

	"github.com/cucumber/godog"
)

// One feature per disposable stand: register-ip is 20/15m and is not shortened
// by the auth test profile. Running all features against one IP is not sound.
var featureCases = map[string]int{"registration": 5, "authentication": 7, "two_factor": 7, "lockout": 5, "password_change": 7, "password_recovery": 4}
var runIDPattern = regexp.MustCompile(`^geoguide-tiopo-bdd-[0-9a-f]{12}$`)

type stateKey struct{}

// Compatible with both io.Writer and io.WriteCloser formatter contracts.
type reportBuffer struct{ bytes.Buffer }

func (*reportBuffer) Close() error { return nil }

func stateFrom(ctx context.Context) (*scenarioState, error) {
	s, ok := ctx.Value(stateKey{}).(*scenarioState)
	if !ok || s == nil {
		return nil, errors.New("scenario state missing")
	}
	return s, nil
}

func registerBaseSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a unique unused username and email$`, func(ctx context.Context) error { _, err := stateFrom(ctx); return err })
	sc.Step(`^a pending technical account with a registration OTP$`, func(ctx context.Context) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.register(ctx)
	})
	sc.Step(`^a technical account activated using a registration OTP$`, func(ctx context.Context) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.verified(ctx)
	})
	sc.Step(`^a verified technical user without a second factor or password expiry$`, func(ctx context.Context) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.verified(ctx)
	})
	sc.Step(`^an authenticated technical user(?: without a second factor or password expiry)?$`, func(ctx context.Context) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		if err = s.verified(ctx); err != nil {
			return err
		}
		return s.authenticate(ctx)
	})
}

func TestAuthBDD(t *testing.T) {
	// Fixed internal service addresses and a per-run project marker. Not a security
	// boundary alone: the Python launcher creates and owns the isolated network.
	if !runIDPattern.MatchString(os.Getenv("BDD_RUN_ID")) || os.Getenv("BDD_DB_NAME") != "geoguide_tiopo_bdd" {
		t.Fatal("run BDD exclusively through disposable Compose launcher")
	}
	feature := os.Getenv("BDD_FEATURE")
	expected, ok := featureCases[feature]
	if !ok {
		t.Fatal("select one supported BDD feature")
	}
	// Buffer output so formatter ownership of Close cannot close our report file twice.
	output := &reportBuffer{}
	started, finished := 0, 0
	suite := godog.TestSuite{Name: "GeoGuide auth / " + feature,
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
				s, err := newScenario()
				if err != nil {
					return ctx, err
				}
				started++
				return context.WithValue(ctx, stateKey{}, s), nil
			})
			sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				s, err := stateFrom(ctx)
				if err != nil {
					return ctx, err
				}
				finished++
				return ctx, s.cleanup()
			})
			registerBaseSteps(sc)
			registerRegistrationSteps(sc)
			registerAuthenticationSteps(sc)
			registerTwoFactorSteps(sc)
			registerLockoutSteps(sc)
			registerPasswordChangeSteps(sc)
			registerPasswordRecoverySteps(sc)
		},
		Options: &godog.Options{Format: "junit", Output: output, Paths: []string{"features/" + feature + ".feature"}, Strict: true, Concurrency: 1, NoColors: true, StopOnFailure: false},
	}
	status := suite.Run()
	file, err := os.OpenFile("/report/junit.xml", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Error("cannot create private JUnit report")
	} else {
		_, writeErr := file.Write(output.Bytes())
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			t.Error("cannot write JUnit report")
		}
	}
	if started != expected || finished != expected {
		t.Errorf("scenario lifecycle count mismatch: started=%d finished=%d expected=%d", started, finished, expected)
	}
	if status != 0 {
		t.Errorf("Godog rejected feature (exit %d): failing, pending or undefined steps", status)
	}
	if !t.Failed() {
		t.Logf("PASS %s: %d scenarios", feature, expected)
	}
}
