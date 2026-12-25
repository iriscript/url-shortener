// Package server runs an HTTP server with graceful shutdown. It is used both for
// the service router built by router.NewRouter and for the pprof mux built by
// profiler.NewMux.
package server

import (
	"context"
	"net/http"

	"github.com/iriscript/url-shortener/internal/config"
)

// Server is an HTTP server that can be shut down without dropping the requests
// it is already serving. Build one with [New].
type Server struct {
	httpServer *http.Server
}

// New builds a server that serves router on cfg.Address.
func New(cfg config.ServerConfig, router http.Handler) *Server {
	return &Server{httpServer: &http.Server{Addr: cfg.Address, Handler: router}}
}

// Start serves requests until the server is shut down. It blocks, and returns
// http.ErrServerClosed after a [Server.Shutdown], which callers normally treat
// as a clean stop rather than as a failure.
func (s *Server) Start() error {
	return s.httpServer.ListenAndServe()
}

// Shutdown stops accepting new connections and waits for the requests in flight
// to finish, giving up with the error of ctx if they take too long.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
