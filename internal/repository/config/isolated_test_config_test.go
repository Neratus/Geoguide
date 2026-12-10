package config

import "testing"

func TestLoadIsolatedTestRefusesWithoutOptIn(t *testing.T) {
	t.Setenv("GEOGUIDE_TEST_ISOLATED", "")
	t.Setenv("GEOGUIDE_TEST_CONFIG", "/does-not-exist")
	if cfg, err := LoadIsolatedTest(); err == nil || cfg != nil {
		t.Fatal("destructive tests must require explicit opt-in")
	}
}
