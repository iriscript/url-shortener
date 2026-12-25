package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/iriscript/url-shortener/internal/app/logger"
	"github.com/iriscript/url-shortener/internal/audit"
	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/database"
	"github.com/iriscript/url-shortener/internal/deleter"
	"github.com/iriscript/url-shortener/internal/handler"
	"github.com/iriscript/url-shortener/internal/profiler"
	"github.com/iriscript/url-shortener/internal/repository"
	"github.com/iriscript/url-shortener/internal/router"
	"github.com/iriscript/url-shortener/internal/server"
	"github.com/rs/zerolog/log"
)

const shutdownTimeout = 5 * time.Second

func main() {
	logger.InitLogger()

	if err := run(); err != nil {
		log.Fatal().Err(err).Msg("Server stopped with error")
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := config.New()

	if cfg.Pprof.MemProfileRate > 0 {
		runtime.MemProfileRate = cfg.Pprof.MemProfileRate
	}

	db, err := database.New(ctx, cfg.Database)
	if err != nil && !errors.Is(err, database.ErrNotConfigured) {
		return fmt.Errorf("failed to init database connection: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Error().Err(err).Msg("Failed to close database connection")
		}
	}()

	if db != nil {
		if err := database.Migrate(cfg.Database.DSN); err != nil {
			return fmt.Errorf("failed to apply migrations: %w", err)
		}
	}

	repo, err := newRepository(db, cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to init repository: %w", err)
	}
	if closer, ok := repo.(io.Closer); ok {
		defer func() {
			if err := closer.Close(); err != nil {
				log.Error().Err(err).Msg("Failed to close repository")
			}
		}()
	}

	del, err := deleter.New(repo, cfg.Deleter)
	if err != nil {
		return fmt.Errorf("failed to init deleter: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := del.Stop(stopCtx); err != nil {
			log.Error().Err(err).Msg("Failed to flush pending deletions")
		}
	}()

	aud, err := audit.New(cfg.Audit)
	if err != nil {
		return fmt.Errorf("failed to init audit: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := aud.Stop(stopCtx); err != nil {
			log.Error().Err(err).Msg("Failed to flush pending audit events")
		}
	}()

	h, err := handler.NewURLHandler(repo, del, aud, cfg.Handler)
	if err != nil {
		return fmt.Errorf("failed to init handler: %w", err)
	}

	ping := handler.NewPingHandler(db)
	rout := router.NewRouter(h, ping, cfg.Auth)
	srv := server.New(cfg.Server, rout)

	if cfg.Pprof.Address != "" {
		pprofSrv := server.New(config.ServerConfig{Address: cfg.Pprof.Address}, profiler.NewMux())

		go func() {
			log.Info().Str("pprofAddress", cfg.Pprof.Address).Msg("Pprof server started")
			if err := pprofSrv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error().Err(err).Msg("Pprof server stopped with error")
			}
		}()

		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()

			if err := pprofSrv.Shutdown(stopCtx); err != nil {
				log.Error().Err(err).Msg("Failed to shut down the pprof server")
			}
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)

		log.Info().Str("serverAddress", cfg.Server.Address).Msg("Server started")
		if err := srv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info().Msg("Shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	return srv.Shutdown(shutdownCtx)
}

type repositoryWithDelete interface {
	handler.URLRepository
	deleter.Repository
}

func newRepository(db *database.DB, cfg config.StorageConfig) (repositoryWithDelete, error) {
	if db != nil {
		log.Info().Msg("Using database storage")

		return repository.NewPostgresRepository(db), nil
	}

	if cfg.FileStoragePath != "" {
		log.Info().Str("fileStoragePath", cfg.FileStoragePath).Msg("Using file storage")

		return repository.NewFileRepository(cfg.FileStoragePath)
	}

	log.Info().Msg("Neither database DSN nor file storage path is set, using in-memory storage")

	return repository.NewMemoryRepository(), nil
}
