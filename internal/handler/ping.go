package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

const pingTimeout = 3 * time.Second

// Pinger is the health-check contract of the storage backend. It is implemented
// by *database.DB; with no database configured the handler is built over a nil
// Pinger and always reports 500.
type Pinger interface {
	// Ping reports whether the storage backend is reachable.
	Ping(ctx context.Context) error
}

// PingHandler serves the database health check. Build one with
// [NewPingHandler].
type PingHandler struct {
	db Pinger
}

// NewPingHandler builds a health-check handler over db. db may be nil, which is
// how a service started without DATABASE_DSN is wired; [PingHandler.Ping] then
// answers 500 for every request.
func NewPingHandler(db Pinger) *PingHandler {
	return &PingHandler{db: db}
}

// Ping reports whether the database is reachable.
//
// Route: GET /ping
//
// The request and the response both carry no body. The database ping is given
// three seconds before it is considered failed.
//
// Status codes:
//   - 200 OK — the database answered;
//   - 500 Internal Server Error — no database is configured, or it did not
//     answer in time.
func (h *PingHandler) Ping(c *gin.Context) {
	if h.db == nil {
		log.Error().Msg("ping: database is not configured")
		c.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), pingTimeout)
	defer cancel()

	if err := h.db.Ping(ctx); err != nil {
		log.Error().Err(err).Msg("ping: database is unavailable")
		c.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}

	c.Status(http.StatusOK)
}
