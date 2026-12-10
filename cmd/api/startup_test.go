package main

import "testing"

func TestValidateStartupMode(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		wantErr bool
	}{
		{
			name:    "serve mode",
			mode:    "serve",
			wantErr: false,
		},
		{
			name:    "migrate mode",
			mode:    "migrate",
			wantErr: false,
		},
		{
			name:    "seed mode",
			mode:    "seed",
			wantErr: false,
		},
		{
			name:    "empty mode",
			mode:    "",
			wantErr: true,
		},
		{
			name:    "unknown mode",
			mode:    "unknown",
			wantErr: true,
		},
		{
			name:    "destructive mode",
			mode:    "reset",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateStartupMode(tt.mode)

			if (err != nil) != tt.wantErr {
				t.Fatalf(
					"validateStartupMode(%q) = %v; wantErr=%v",
					tt.mode,
					err,
					tt.wantErr,
				)
			}
		})
	}
}

func TestValidateDemoSeed(t *testing.T) {
	tests := []struct {
		name        string
		primaryType string
		database    string
		enabled     string
		wantErr     bool
	}{
		{
			name:        "allowed demo seed",
			primaryType: "postgres",
			database:    "dev",
			enabled:     "1",
			wantErr:     false,
		},
		{
			name:        "disabled seed",
			primaryType: "postgres",
			database:    "dev",
			enabled:     "",
			wantErr:     true,
		},
		{
			name:        "explicitly disabled seed",
			primaryType: "postgres",
			database:    "dev",
			enabled:     "0",
			wantErr:     true,
		},
		{
			name:        "production database",
			primaryType: "postgres",
			database:    "production",
			enabled:     "1",
			wantErr:     true,
		},
		{
			name:        "unsupported Cassandra seed",
			primaryType: "cassandra",
			database:    "dev",
			enabled:     "1",
			wantErr:     true,
		},
		{
			name:        "unknown database type",
			primaryType: "unknown",
			database:    "dev",
			enabled:     "1",
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDemoSeed(
				tt.primaryType,
				tt.database,
				tt.enabled,
			)

			if (err != nil) != tt.wantErr {
				t.Fatalf(
					"validateDemoSeed() = %v; wantErr=%v",
					err,
					tt.wantErr,
				)
			}
		})
	}
}
