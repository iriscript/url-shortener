package config

import "testing"

func TestParse_PprofAddress(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		environment map[string]string
		want        string
	}{
		{
			name:        "disabled by default",
			args:        nil,
			environment: map[string]string{},
			want:        defaultPprofAddress,
		},
		{
			name:        "flag enables it",
			args:        []string{"-pprof", "localhost:8081"},
			environment: map[string]string{},
			want:        "localhost:8081",
		},
		{
			name:        "env enables it",
			args:        nil,
			environment: map[string]string{"PPROF_ADDRESS": "localhost:9091"},
			want:        "localhost:9091",
		},
		{
			name:        "env wins over flag",
			args:        []string{"-pprof", "localhost:8081"},
			environment: map[string]string{"PPROF_ADDRESS": "localhost:9091"},
			want:        "localhost:9091",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse(tt.args, tt.environment)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}

			if cfg.Pprof.Address != tt.want {
				t.Errorf("unexpected pprof address: got %q, want %q", cfg.Pprof.Address, tt.want)
			}
		})
	}
}
