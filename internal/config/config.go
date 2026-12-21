// Package config collects every setting of the URL shortener.
//
// A setting may come from three places, each overriding the previous one:
//
//  1. the built-in default;
//  2. the command-line flag, but only if it was actually passed;
//  3. the environment variable named by the `env` tag of the field.
//
// The environment therefore always wins over a flag. [Config] groups the
// settings per concern so that each component — server, handlers, storage,
// deleter, audit — is handed only the struct it needs, which is also what makes
// the components easy to build by hand in tests.
package config

import (
	"errors"
	"flag"
	"os"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/rs/zerolog/log"
)

const (
	defaultAddress         = "localhost:8080"
	defaultBaseURL         = "http://localhost:8080"
	defaultFileStoragePath = ""
	defaultDatabaseDSN     = ""
	defaultSecretKey       = "url-shortener-dev-secret"

	defaultDeleterWorkers       = 4
	defaultDeleterMaxWriters    = 64
	defaultDeleterTaskBuffer    = 1
	defaultDeleterBatchSize     = 100
	defaultDeleterFlushInterval = 10 * time.Second
	defaultDeleterFlushTimeout  = 5 * time.Second

	defaultPprofAddress   = ""
	defaultMemProfileRate = 0

	defaultAuditFile    = ""
	defaultAuditURL     = ""
	defaultAuditBuffer  = 256
	defaultAuditTimeout = 5 * time.Second
)

// ServerConfig configures the HTTP server. Consumed by server.New.
type ServerConfig struct {
	// Address is the host:port the server listens on.
	// Flag -a, variable SERVER_ADDRESS, default "localhost:8080".
	Address string `env:"SERVER_ADDRESS"`
}

// HandlerConfig configures the URL handlers. Consumed by
// handler.NewURLHandler.
type HandlerConfig struct {
	// BaseURL is the address every short link is built on; a trailing slash is
	// optional. It is independent of Address, so the service can sit behind a
	// proxy under another name.
	// Flag -b, variable BASE_URL, default "http://localhost:8080".
	BaseURL string `env:"BASE_URL"`
}

// StorageConfig configures the file storage backend.
type StorageConfig struct {
	// FileStoragePath is the file repository.FileRepository appends records to.
	// Empty disables the file backend.
	// Flag -f, variable FILE_STORAGE_PATH, no default.
	FileStoragePath string `env:"FILE_STORAGE_PATH"`
}

// DatabaseConfig configures the PostgreSQL backend. Consumed by database.New.
type DatabaseConfig struct {
	// DSN is the PostgreSQL connection string. Empty disables the database, and
	// GET /ping then always answers 500.
	// Flag -d, variable DATABASE_DSN, no default.
	DSN string `env:"DATABASE_DSN"`
}

// AuthConfig configures user identification. Consumed by router.NewRouter.
type AuthConfig struct {
	// SecretKey signs the JWT in the auth cookie. Changing it invalidates every
	// cookie already issued.
	// Flag -k, variable SECRET_KEY, default "url-shortener-dev-secret".
	SecretKey string `env:"SECRET_KEY"`
}

// DeleterConfig configures asynchronous deletion. Consumed by deleter.New,
// which rejects a negative TaskBuffer and any other field that is not positive.
type DeleterConfig struct {
	// Workers is how many goroutines write delete batches at once.
	// Flag -deleter-workers, variable DELETER_WORKERS, default 4.
	Workers int `env:"DELETER_WORKERS"`
	// MaxWriters caps the goroutines that feed the task channel.
	// Flag -deleter-max-writers, variable DELETER_MAX_WRITERS, default 64.
	MaxWriters int `env:"DELETER_MAX_WRITERS"`
	// TaskBuffer is the capacity of the task channel.
	// Flag -deleter-task-buffer, variable DELETER_TASK_BUFFER, default 1.
	TaskBuffer int `env:"DELETER_TASK_BUFFER"`
	// BatchSize is how many records one delete batch holds before it is
	// flushed.
	// Flag -deleter-batch-size, variable DELETER_BATCH_SIZE, default 100.
	BatchSize int `env:"DELETER_BATCH_SIZE"`
	// FlushInterval is how long an incomplete batch waits before it is flushed
	// anyway.
	// Flag -deleter-flush-interval, variable DELETER_FLUSH_INTERVAL,
	// default 10s.
	FlushInterval time.Duration `env:"DELETER_FLUSH_INTERVAL"`
	// FlushTimeout bounds a single write of a batch to the repository.
	// Flag -deleter-flush-timeout, variable DELETER_FLUSH_TIMEOUT, default 5s.
	FlushTimeout time.Duration `env:"DELETER_FLUSH_TIMEOUT"`
}

// PprofConfig configures the profiling endpoints served by
// profiler.NewMux.
type PprofConfig struct {
	// Address is the host:port of the pprof server. Empty disables it.
	// Flag -pprof, variable PPROF_ADDRESS, no default.
	Address string `env:"PPROF_ADDRESS"`
	// MemProfileRate overrides runtime.MemProfileRate, in bytes per sample.
	// Zero keeps the runtime default.
	// Flag -memprofilerate, variable MEM_PROFILE_RATE, default 0.
	MemProfileRate int `env:"MEM_PROFILE_RATE"`
}

// AuditConfig configures the audit sinks. Consumed by audit.New, which
// subscribes a sink per non-empty destination. A negative Buffer is rejected,
// and so is a non-positive Timeout once URL is set.
type AuditConfig struct {
	// File is the path audit.FileObserver appends events to. Empty disables the
	// file sink.
	// Flag -audit-file, variable AUDIT_FILE, no default.
	File string `env:"AUDIT_FILE"`
	// URL is the remote audit server audit.HTTPObserver posts events to. Empty
	// disables the remote sink.
	// Flag -audit-url, variable AUDIT_URL, no default.
	URL string `env:"AUDIT_URL"`
	// Buffer is how many published events the delivery queue holds before it
	// has to grow. Publishing never blocks the request and never drops the
	// event; outgrowing the buffer is logged as a backlog warning instead.
	// No flag; variable AUDIT_BUFFER, default 256.
	Buffer int `env:"AUDIT_BUFFER"`
	// Timeout bounds the delivery of one event to one sink.
	// No flag; variable AUDIT_TIMEOUT, default 5s.
	Timeout time.Duration `env:"AUDIT_TIMEOUT"`
}

// Config is the full configuration of the service, grouped per component.
type Config struct {
	Server   ServerConfig
	Handler  HandlerConfig
	Storage  StorageConfig
	Database DatabaseConfig
	Auth     AuthConfig
	Deleter  DeleterConfig
	Audit    AuditConfig
	Pprof    PprofConfig
}

// New reads the configuration from the command line and the environment.
//
// It is meant to be called once, from main: it parses os.Args, exits with
// status 0 when -h or -help was passed, and terminates the process through
// log.Fatal when a value cannot be parsed. Tests and examples should therefore
// build the small per-component structs literally instead of calling New.
func New() *Config {
	cfg, err := parse(os.Args[1:], nil)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		log.Fatal().Err(err).Msg("config: failed to parse configuration")
	}

	return cfg
}

func parse(args []string, environment map[string]string) (*Config, error) {
	cfg := Config{
		Server:   ServerConfig{Address: defaultAddress},
		Handler:  HandlerConfig{BaseURL: defaultBaseURL},
		Storage:  StorageConfig{FileStoragePath: defaultFileStoragePath},
		Database: DatabaseConfig{DSN: defaultDatabaseDSN},
		Auth:     AuthConfig{SecretKey: defaultSecretKey},
		Deleter: DeleterConfig{
			Workers:       defaultDeleterWorkers,
			MaxWriters:    defaultDeleterMaxWriters,
			TaskBuffer:    defaultDeleterTaskBuffer,
			BatchSize:     defaultDeleterBatchSize,
			FlushInterval: defaultDeleterFlushInterval,
			FlushTimeout:  defaultDeleterFlushTimeout,
		},
		Pprof: PprofConfig{Address: defaultPprofAddress, MemProfileRate: defaultMemProfileRate},
		Audit: AuditConfig{
			File:    defaultAuditFile,
			URL:     defaultAuditURL,
			Buffer:  defaultAuditBuffer,
			Timeout: defaultAuditTimeout,
		},
	}

	var flagAddr, flagBaseURL, flagFileStoragePath, flagDatabaseDSN, flagSecretKey string
	var flagAuditFile, flagAuditURL string
	var flagPprofAddress string
	var flagMemProfileRate int
	var flagDeleterWorkers, flagDeleterMaxWriters, flagDeleterTaskBuffer, flagDeleterBatchSize int
	var flagDeleterFlushInterval, flagDeleterFlushTimeout time.Duration

	fs := flag.NewFlagSet("shortener", flag.ContinueOnError)
	fs.StringVar(&flagAddr, "a", defaultAddress, "address of the HTTP server")
	fs.StringVar(&flagBaseURL, "b", defaultBaseURL, "base address of the resulting shortened URL")
	fs.StringVar(&flagFileStoragePath, "f", defaultFileStoragePath, "path to the file where shortened URLs are stored")
	fs.StringVar(&flagDatabaseDSN, "d", defaultDatabaseDSN, "PostgreSQL connection string")
	fs.StringVar(&flagSecretKey, "k", defaultSecretKey, "secret key used to sign the auth cookie")
	fs.IntVar(&flagDeleterWorkers, "deleter-workers", defaultDeleterWorkers, "how many goroutines write delete batches at once")
	fs.IntVar(&flagDeleterMaxWriters, "deleter-max-writers", defaultDeleterMaxWriters, "upper bound on goroutines feeding the deleter task channel")
	fs.IntVar(&flagDeleterTaskBuffer, "deleter-task-buffer", defaultDeleterTaskBuffer, "capacity of the deleter task channel")
	fs.IntVar(&flagDeleterBatchSize, "deleter-batch-size", defaultDeleterBatchSize, "how many records a delete batch holds")
	fs.DurationVar(&flagDeleterFlushInterval, "deleter-flush-interval", defaultDeleterFlushInterval, "how often a partial delete batch is flushed")
	fs.DurationVar(&flagDeleterFlushTimeout, "deleter-flush-timeout", defaultDeleterFlushTimeout, "time limit of a single delete batch write")
	fs.StringVar(&flagAuditFile, "audit-file", defaultAuditFile, "path to the file audit events are appended to; empty disables the file audit sink")
	fs.StringVar(&flagAuditURL, "audit-url", defaultAuditURL, "URL of the remote audit sink events are posted to; empty disables the remote audit sink")
	fs.StringVar(&flagPprofAddress, "pprof", defaultPprofAddress, "address of the pprof debug server; empty disables it")
	fs.IntVar(&flagMemProfileRate, "memprofilerate", defaultMemProfileRate,
		"override runtime.MemProfileRate in bytes per sample; 0 keeps the runtime default")
	flagErr := fs.Parse(args)

	passed := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { passed[f.Name] = true })

	if passed["a"] {
		cfg.Server.Address = flagAddr
	}
	if passed["b"] {
		cfg.Handler.BaseURL = flagBaseURL
	}
	if passed["f"] {
		cfg.Storage.FileStoragePath = flagFileStoragePath
	}
	if passed["d"] {
		cfg.Database.DSN = flagDatabaseDSN
	}
	if passed["k"] {
		cfg.Auth.SecretKey = flagSecretKey
	}
	if passed["deleter-workers"] {
		cfg.Deleter.Workers = flagDeleterWorkers
	}
	if passed["deleter-max-writers"] {
		cfg.Deleter.MaxWriters = flagDeleterMaxWriters
	}
	if passed["deleter-task-buffer"] {
		cfg.Deleter.TaskBuffer = flagDeleterTaskBuffer
	}
	if passed["deleter-batch-size"] {
		cfg.Deleter.BatchSize = flagDeleterBatchSize
	}
	if passed["deleter-flush-interval"] {
		cfg.Deleter.FlushInterval = flagDeleterFlushInterval
	}
	if passed["deleter-flush-timeout"] {
		cfg.Deleter.FlushTimeout = flagDeleterFlushTimeout
	}
	if passed["audit-file"] {
		cfg.Audit.File = flagAuditFile
	}
	if passed["audit-url"] {
		cfg.Audit.URL = flagAuditURL
	}
	if passed["pprof"] {
		cfg.Pprof.Address = flagPprofAddress
	}
	if passed["memprofilerate"] {
		cfg.Pprof.MemProfileRate = flagMemProfileRate
	}

	envErr := env.ParseWithOptions(&cfg, env.Options{Environment: environment})

	if envErr != nil {
		return &cfg, envErr
	}
	if flagErr != nil {
		return &cfg, flagErr
	}

	return &cfg, nil
}
