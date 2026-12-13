package config

import (
	"testing"
	"time"
)

func TestParse_Priority(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		environment map[string]string
		wantAddress string
		wantBaseURL string
		wantStorage string
		wantDSN     string
		wantSecret  string
	}{
		{
			name:        "defaults when nothing is set",
			args:        nil,
			environment: map[string]string{},
			wantAddress: defaultAddress,
			wantBaseURL: defaultBaseURL,
			wantStorage: defaultFileStoragePath,
			wantSecret:  defaultSecretKey,
		},
		{
			name:        "flags win over defaults",
			args:        []string{"-a", "localhost:9090", "-b", "http://localhost:9090", "-f", "/tmp/from-flag.json", "-k", "from-flag"},
			environment: map[string]string{},
			wantAddress: "localhost:9090",
			wantBaseURL: "http://localhost:9090",
			wantStorage: "/tmp/from-flag.json",
			wantSecret:  "from-flag",
		},
		{
			name: "env wins over flags",
			args: []string{"-a", "localhost:9090", "-b", "http://localhost:9090", "-f", "/tmp/from-flag.json", "-k", "from-flag"},
			environment: map[string]string{
				"SERVER_ADDRESS":    "localhost:7070",
				"BASE_URL":          "http://localhost:7070",
				"FILE_STORAGE_PATH": "/tmp/from-env.json",
				"SECRET_KEY":        "from-env",
			},
			wantAddress: "localhost:7070",
			wantBaseURL: "http://localhost:7070",
			wantStorage: "/tmp/from-env.json",
			wantSecret:  "from-env",
		},
		{
			name: "env wins over defaults when no flags given",
			args: nil,
			environment: map[string]string{
				"SERVER_ADDRESS":    "localhost:7070",
				"BASE_URL":          "http://localhost:7070",
				"FILE_STORAGE_PATH": "/tmp/from-env.json",
				"SECRET_KEY":        "from-env",
			},
			wantAddress: "localhost:7070",
			wantBaseURL: "http://localhost:7070",
			wantStorage: "/tmp/from-env.json",
			wantSecret:  "from-env",
		},
		{
			name: "each parameter resolves independently",
			args: []string{"-f", "/tmp/from-flag.json"},
			environment: map[string]string{
				"SERVER_ADDRESS": "localhost:7070",
			},
			wantAddress: "localhost:7070",
			wantBaseURL: defaultBaseURL,
			wantStorage: "/tmp/from-flag.json",
			wantSecret:  defaultSecretKey,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse(tt.args, tt.environment)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}

			if cfg.Server.Address != tt.wantAddress {
				t.Errorf("Server.Address = %q, want %q", cfg.Server.Address, tt.wantAddress)
			}
			if cfg.Handler.BaseURL != tt.wantBaseURL {
				t.Errorf("Handler.BaseURL = %q, want %q", cfg.Handler.BaseURL, tt.wantBaseURL)
			}
			if cfg.Storage.FileStoragePath != tt.wantStorage {
				t.Errorf("Storage.FileStoragePath = %q, want %q", cfg.Storage.FileStoragePath, tt.wantStorage)
			}
			if cfg.Database.DSN != tt.wantDSN {
				t.Errorf("Database.DSN = %q, want %q", cfg.Database.DSN, tt.wantDSN)
			}
			if cfg.Auth.SecretKey != tt.wantSecret {
				t.Errorf("Auth.SecretKey = %q, want %q", cfg.Auth.SecretKey, tt.wantSecret)
			}
		})
	}
}

func TestParse_ReturnsDefaultsAlongsideError(t *testing.T) {
	cfg, err := parse([]string{"-unknown-flag"}, map[string]string{})
	if err == nil {
		t.Fatal("parse returned nil error on an unknown flag, want an error")
	}

	if cfg == nil {
		t.Fatal("parse returned nil config, want a usable one")
	}

	if cfg.Server.Address != defaultAddress {
		t.Errorf("Server.Address = %q, want %q", cfg.Server.Address, defaultAddress)
	}
	if cfg.Storage.FileStoragePath != defaultFileStoragePath {
		t.Errorf("Storage.FileStoragePath = %q, want %q", cfg.Storage.FileStoragePath, defaultFileStoragePath)
	}
	if cfg.Database.DSN != defaultDatabaseDSN {
		t.Errorf("Database.DSN = %q, want %q", cfg.Database.DSN, defaultDatabaseDSN)
	}
	if cfg.Auth.SecretKey != defaultSecretKey {
		t.Errorf("Auth.SecretKey = %q, want %q", cfg.Auth.SecretKey, defaultSecretKey)
	}
}

func TestParse_DeleterPriority(t *testing.T) {
	flagArgs := []string{
		"-deleter-workers", "8",
		"-deleter-max-writers", "9",
		"-deleter-task-buffer", "2",
		"-deleter-batch-size", "50",
		"-deleter-flush-interval", "2s",
		"-deleter-flush-timeout", "3s",
	}
	envVars := map[string]string{
		"DELETER_WORKERS":        "16",
		"DELETER_MAX_WRITERS":    "17",
		"DELETER_TASK_BUFFER":    "4",
		"DELETER_BATCH_SIZE":     "200",
		"DELETER_FLUSH_INTERVAL": "30s",
		"DELETER_FLUSH_TIMEOUT":  "15s",
	}

	defaults := DeleterConfig{
		Workers:       defaultDeleterWorkers,
		MaxWriters:    defaultDeleterMaxWriters,
		TaskBuffer:    defaultDeleterTaskBuffer,
		BatchSize:     defaultDeleterBatchSize,
		FlushInterval: defaultDeleterFlushInterval,
		FlushTimeout:  defaultDeleterFlushTimeout,
	}

	tests := []struct {
		name        string
		args        []string
		environment map[string]string
		want        DeleterConfig
	}{
		{
			name:        "defaults when nothing is set",
			environment: map[string]string{},
			want:        defaults,
		},
		{
			name:        "flags win over defaults",
			args:        flagArgs,
			environment: map[string]string{},
			want: DeleterConfig{
				Workers:       8,
				MaxWriters:    9,
				TaskBuffer:    2,
				BatchSize:     50,
				FlushInterval: 2 * time.Second,
				FlushTimeout:  3 * time.Second,
			},
		},
		{
			name:        "env wins over flags",
			args:        flagArgs,
			environment: envVars,
			want: DeleterConfig{
				Workers:       16,
				MaxWriters:    17,
				TaskBuffer:    4,
				BatchSize:     200,
				FlushInterval: 30 * time.Second,
				FlushTimeout:  15 * time.Second,
			},
		},
		{
			name:        "env wins over defaults when no flags given",
			environment: envVars,
			want: DeleterConfig{
				Workers:       16,
				MaxWriters:    17,
				TaskBuffer:    4,
				BatchSize:     200,
				FlushInterval: 30 * time.Second,
				FlushTimeout:  15 * time.Second,
			},
		},
		{
			name:        "each parameter resolves independently",
			args:        []string{"-deleter-batch-size", "50"},
			environment: map[string]string{"DELETER_WORKERS": "16"},
			want: DeleterConfig{
				Workers:       16,
				MaxWriters:    defaultDeleterMaxWriters,
				TaskBuffer:    defaultDeleterTaskBuffer,
				BatchSize:     50,
				FlushInterval: defaultDeleterFlushInterval,
				FlushTimeout:  defaultDeleterFlushTimeout,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse(tt.args, tt.environment)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}

			if cfg.Deleter != tt.want {
				t.Errorf("Deleter = %+v, want %+v", cfg.Deleter, tt.want)
			}
		})
	}
}

func TestParse_ZeroIsAValueNotAnAbsentSetting(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		environment map[string]string
	}{
		{
			name:        "from a flag",
			args:        []string{"-deleter-task-buffer", "0"},
			environment: map[string]string{},
		},
		{
			name:        "from the environment",
			environment: map[string]string{"DELETER_TASK_BUFFER": "0"},
		},
		{
			name:        "environment zero wins over a flag",
			args:        []string{"-deleter-task-buffer", "7"},
			environment: map[string]string{"DELETER_TASK_BUFFER": "0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse(tt.args, tt.environment)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}

			if cfg.Deleter.TaskBuffer != 0 {
				t.Errorf("Deleter.TaskBuffer = %d, want 0", cfg.Deleter.TaskBuffer)
			}
			if cfg.Deleter.Workers != defaultDeleterWorkers {
				t.Errorf("Deleter.Workers = %d, want the default %d", cfg.Deleter.Workers, defaultDeleterWorkers)
			}
		})
	}
}

func TestParse_AuditPriority(t *testing.T) {
	flagArgs := []string{
		"--audit-file", "/tmp/from-flag.log",
		"--audit-url", "http://from-flag.example/audit",
	}
	envVars := map[string]string{
		"AUDIT_FILE": "/tmp/from-env.log",
		"AUDIT_URL":  "http://from-env.example/audit",
	}

	tests := []struct {
		name        string
		args        []string
		environment map[string]string
		wantFile    string
		wantURL     string
	}{
		{
			name:        "disabled by default",
			environment: map[string]string{},
			wantFile:    defaultAuditFile,
			wantURL:     defaultAuditURL,
		},
		{
			name:        "flags win over defaults",
			args:        flagArgs,
			environment: map[string]string{},
			wantFile:    "/tmp/from-flag.log",
			wantURL:     "http://from-flag.example/audit",
		},
		{
			name:        "env wins over flags",
			args:        flagArgs,
			environment: envVars,
			wantFile:    "/tmp/from-env.log",
			wantURL:     "http://from-env.example/audit",
		},
		{
			name:        "env wins over defaults when no flags given",
			environment: envVars,
			wantFile:    "/tmp/from-env.log",
			wantURL:     "http://from-env.example/audit",
		},
		{
			name:        "single dash is accepted too",
			args:        []string{"-audit-file", "/tmp/single-dash.log"},
			environment: map[string]string{},
			wantFile:    "/tmp/single-dash.log",
			wantURL:     defaultAuditURL,
		},
		{
			name:        "each sink resolves independently",
			args:        []string{"--audit-file", "/tmp/from-flag.log"},
			environment: map[string]string{"AUDIT_URL": "http://from-env.example/audit"},
			wantFile:    "/tmp/from-flag.log",
			wantURL:     "http://from-env.example/audit",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse(tt.args, tt.environment)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}

			if cfg.Audit.File != tt.wantFile {
				t.Errorf("Audit.File = %q, want %q", cfg.Audit.File, tt.wantFile)
			}
			if cfg.Audit.URL != tt.wantURL {
				t.Errorf("Audit.URL = %q, want %q", cfg.Audit.URL, tt.wantURL)
			}
			if cfg.Audit.Buffer != defaultAuditBuffer {
				t.Errorf("Audit.Buffer = %d, want the default %d", cfg.Audit.Buffer, defaultAuditBuffer)
			}
			if cfg.Audit.Timeout != defaultAuditTimeout {
				t.Errorf("Audit.Timeout = %s, want the default %s", cfg.Audit.Timeout, defaultAuditTimeout)
			}
		})
	}
}

func TestParse_AuditBufferAndTimeoutFromEnv(t *testing.T) {
	cfg, err := parse(nil, map[string]string{
		"AUDIT_BUFFER":  "16",
		"AUDIT_TIMEOUT": "3s",
	})
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	if cfg.Audit.Buffer != 16 {
		t.Errorf("Audit.Buffer = %d, want 16", cfg.Audit.Buffer)
	}
	if cfg.Audit.Timeout != 3*time.Second {
		t.Errorf("Audit.Timeout = %s, want 3s", cfg.Audit.Timeout)
	}
}
