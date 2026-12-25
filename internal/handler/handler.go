// Package handler implements the HTTP layer of the URL shortener: gin handlers
// that create short links, follow them, list and delete the links of the
// current user, and report the health of the database.
//
// Every dependency is injected as a narrow interface — [URLRepository] for
// storage, [Deleter] for asynchronous deletion, [Auditor] for audit events and
// [Pinger] for the health check — so the handlers work with any storage backend
// and can be tested with stubs. The routes the handlers are mounted on, and the
// middleware chain in front of them, are defined in internal/router.
//
// Short identifiers are eight characters from [a-zA-Z0-9], generated randomly;
// on an identifier collision the handlers retry the save up to 100 times before
// giving up with 500.
package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/iriscript/url-shortener/internal/model"
	"github.com/rs/zerolog/log"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/repository"
	"github.com/iriscript/url-shortener/internal/router/middleware"
)

const (
	idAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	idLength   = 8

	maxSaveAttempts = 100
	maxDeleteIDs    = 1000

	contentTypeJSON = "application/json; charset=utf-8"
)

var errTooManyIDs = "too many ids: max " + strconv.Itoa(maxDeleteIDs) + " per request"

// URLRepository is the storage contract the URL handlers depend on. Every
// repository in internal/repository — in-memory, file and PostgreSQL — satisfies
// it, so the choice of backend is invisible to the handlers.
type URLRepository interface {
	// Save stores one record and returns the identifier it is stored under.
	// When the original URL has already been shortened it returns the
	// identifier of the existing record together with
	// [repository.ErrURLConflict]; when the generated identifier is taken it
	// returns [repository.ErrIDConflict] and the caller retries with a new one.
	Save(ctx context.Context, record repository.URLRecord) (storedID string, err error)
	// SaveBatch stores several records in one round trip and returns them, in
	// the same order, with the identifiers they are stored under; records whose
	// original URL is already known keep the existing identifier. It reports
	// [repository.ErrIDConflict] if any generated identifier is taken.
	SaveBatch(ctx context.Context, records []repository.URLRecord) (stored []repository.URLRecord, err error)
	// Get returns the original URL behind an identifier. It reports
	// [repository.ErrNotFound] for an unknown identifier and
	// [repository.ErrDeleted] for one that has been deleted.
	Get(ctx context.Context, id string) (originalURL string, err error)
	// GetByUser returns every record created by the user, deleted ones excluded.
	// An unknown user yields an empty slice and no error.
	GetByUser(ctx context.Context, userID string) (records []repository.URLRecord, err error)
}

// Deleter accepts short identifiers for asynchronous deletion. It is
// implemented by *deleter.Deleter.
type Deleter interface {
	// Enqueue schedules the identifiers for deletion on behalf of the user and
	// returns immediately, without waiting for the storage write.
	Enqueue(userID string, ids []string)
}

// Auditor receives an audit event for every successfully handled request that
// is audited. It is implemented by *audit.Subject.
type Auditor interface {
	// Notify publishes one audit event. It must not block the caller.
	Notify(event model.AuditEvent)
}

type errorResponse struct {
	Error string `json:"error"`
}

// URLHandler serves every short-link endpoint of the service. Build one with
// [NewURLHandler] and mount it with router.NewRouter.
type URLHandler struct {
	repo        URLRepository
	deleter     Deleter
	auditor     Auditor
	shortPrefix string
}

// NewURLHandler builds a handler over repo and precomputes the prefix every
// short link is built from, so building one at request time stays a single
// concatenation. cfg.BaseURL may be given with or without a trailing slash; it
// is rejected when it carries a query or a fragment, is opaque, or lacks a
// scheme or a host, because an identifier cannot be appended to such an address
// without silently landing outside its path.
//
// auditor may be nil — auditing is then skipped. deleter is only used by
// [URLHandler.DeleteUserURLs] and may be nil as long as that endpoint is never
// called with a non-empty list.
func NewURLHandler(repo URLRepository, deleter Deleter, auditor Auditor, cfg config.HandlerConfig) (*URLHandler, error) {
	prefix, err := shortLinkPrefix(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	return &URLHandler{
		repo:        repo,
		deleter:     deleter,
		auditor:     auditor,
		shortPrefix: prefix,
	}, nil
}

func shortLinkPrefix(baseURL string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("handler: invalid base URL %q: %w", baseURL, err)
	}

	switch {
	case u.Opaque != "":
		return "", fmt.Errorf("handler: base URL %q must not be opaque", baseURL)
	case u.Scheme == "" || u.Host == "":
		return "", fmt.Errorf("handler: base URL %q must include a scheme and a host", baseURL)
	case u.RawQuery != "" || u.ForceQuery:
		return "", fmt.Errorf("handler: base URL %q must not contain a query", baseURL)
	case u.Fragment != "":
		return "", fmt.Errorf("handler: base URL %q must not contain a fragment", baseURL)
	}

	return u.String() + "/", nil
}

func (h *URLHandler) shortURL(id string) string {
	return h.shortPrefix + id
}

// audit publishes an audit event for a request that has been handled successfully.
func (h *URLHandler) audit(c *gin.Context, action, originalURL string) {
	if h.auditor == nil {
		return
	}

	userID, _ := middleware.UserID(c)

	h.auditor.Notify(model.AuditEvent{
		Timestamp: time.Now().Unix(),
		Action:    action,
		UserID:    userID,
		URL:       originalURL,
	})
}

// Shorten creates a short link from a plain-text request body.
//
// Route: POST /
//
// The whole request body is taken as the original URL, so the request carries
// no JSON:
//
//	https://practicum.yandex.ru/
//
// The response is the short link as text/plain:
//
//	http://localhost:8080/EwHXdJfB
//
// Status codes:
//   - 201 Created — the link has been created;
//   - 409 Conflict — the URL had already been shortened; the body still holds
//     the short link that was created earlier;
//   - 400 Bad Request — the body is empty or could not be read;
//   - 500 Internal Server Error — the repository failed.
//
// Handling is recorded as a [model.ActionShorten] audit event.
func (h *URLHandler) Shorten(c *gin.Context) {
	body, err := c.GetRawData()
	if err != nil || len(body) == 0 {
		c.String(http.StatusBadRequest, "empty or invalid request body")
		return
	}

	userID, _ := middleware.UserID(c)

	originalURL := string(body)

	shortURL, existed, err := h.shortenURL(c.Request.Context(), originalURL, userID)
	if err != nil {
		log.Error().Err(err).Msg("shorten: failed to shorten url")
		c.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}

	h.audit(c, model.ActionShorten, originalURL)

	status := http.StatusCreated
	if existed {
		status = http.StatusConflict
	}

	c.Header("Content-Type", "text/plain")
	c.Status(status)

	if _, err := c.Writer.WriteString(shortURL); err != nil {
		log.Error().Err(err).Msg("shorten: failed to write the response")
	}
}

// ShortenJSON creates a short link from a JSON request body.
//
// Route: POST /api/shorten
//
// Request body — [model.ShortenRequest]:
//
//	{"url": "https://practicum.yandex.ru/"}
//
// Response body — [model.ShortenResponse]:
//
//	{"result": "http://localhost:8080/EwHXdJfB"}
//
// Status codes:
//   - 201 Created — the link has been created;
//   - 409 Conflict — the URL had already been shortened; the body holds the
//     short link created earlier, in the same shape;
//   - 400 Bad Request — {"error":"invalid request body"} for malformed JSON,
//     {"error":"url is empty"} for an empty url field;
//   - 500 Internal Server Error — {"error":"Internal Server Error"}.
//
// Handling is recorded as a [model.ActionShorten] audit event.
func (h *URLHandler) ShortenJSON(c *gin.Context) {
	var request model.ShortenRequest
	if err := json.NewDecoder(c.Request.Body).Decode(&request); err != nil {
		log.Warn().Err(err).Msg("shortenJSON: failed to decode request body")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: "invalid request body"})
		return
	}
	if request.URL == "" {
		log.Warn().Msg("shortenJSON: url is empty")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: "url is empty"})
		return
	}

	userID, _ := middleware.UserID(c)

	shortURL, existed, err := h.shortenURL(c.Request.Context(), request.URL, userID)
	if err != nil {
		log.Error().Err(err).Msg("shortenJSON: failed to shorten url")
		writeJSON(c, http.StatusInternalServerError, errorResponse{Error: http.StatusText(http.StatusInternalServerError)})
		return
	}

	h.audit(c, model.ActionShorten, request.URL)

	status := http.StatusCreated
	if existed {
		status = http.StatusConflict
	}

	writeJSON(c, status, model.ShortenResponse{Result: shortURL})
}

// ShortenBatch creates many short links in a single request.
//
// Route: POST /api/shorten/batch
//
// Request body — a [model.BatchRequestItem] array:
//
//	[{"correlation_id": "1", "original_url": "https://practicum.yandex.ru/"}]
//
// Response body — a [model.BatchResponseItem] array in the order of the
// request, with every correlation_id preserved:
//
//	[{"correlation_id": "1", "short_url": "http://localhost:8080/EwHXdJfB"}]
//
// Duplicate URLs inside one batch are stored once and collapse to the same
// short link. Unlike [URLHandler.Shorten] and [URLHandler.ShortenJSON] the
// endpoint never answers 409: an already known URL simply yields its existing
// short link.
//
// Status codes:
//   - 201 Created — the batch has been stored;
//   - 400 Bad Request — {"error":"invalid request body"} for malformed JSON,
//     {"error":"batch is empty"} for an empty array, {"error":"url is empty"}
//     when an item carries no original_url;
//   - 500 Internal Server Error — {"error":"Internal Server Error"}.
//
// Batch creation is deliberately not audited.
func (h *URLHandler) ShortenBatch(c *gin.Context) {
	var request []model.BatchRequestItem
	if err := json.NewDecoder(c.Request.Body).Decode(&request); err != nil {
		log.Warn().Err(err).Msg("shortenBatch: failed to decode request body")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: "invalid request body"})
		return
	}
	if len(request) == 0 {
		log.Warn().Msg("shortenBatch: batch is empty")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: "batch is empty"})
		return
	}
	for _, item := range request {
		if item.OriginalURL == "" {
			log.Warn().Str("correlationID", item.CorrelationID).Msg("shortenBatch: url is empty")
			writeJSON(c, http.StatusBadRequest, errorResponse{Error: "url is empty"})
			return
		}
	}

	userID, _ := middleware.UserID(c)

	response, err := h.shortenBatch(c.Request.Context(), request, userID)
	if err != nil {
		log.Error().Err(err).Msg("shortenBatch: failed to shorten the batch")
		writeJSON(c, http.StatusInternalServerError, errorResponse{Error: http.StatusText(http.StatusInternalServerError)})
		return
	}

	writeJSON(c, http.StatusCreated, response)
}

func (h *URLHandler) shortenBatch(ctx context.Context, request []model.BatchRequestItem, userID string) ([]model.BatchResponseItem, error) {
	uniqueURLs := make([]string, 0, len(request))
	positions := make(map[string]int, len(request))
	for _, item := range request {
		if _, seen := positions[item.OriginalURL]; seen {
			continue
		}

		positions[item.OriginalURL] = len(uniqueURLs)
		uniqueURLs = append(uniqueURLs, item.OriginalURL)
	}

	records := make([]repository.URLRecord, len(uniqueURLs))

	for attempt := 0; attempt < maxSaveAttempts; attempt++ {
		for i, originalURL := range uniqueURLs {
			records[i] = repository.URLRecord{ID: generateID(), OriginalURL: originalURL, UserID: userID}
		}

		stored, err := h.repo.SaveBatch(ctx, records)
		if errors.Is(err, repository.ErrIDConflict) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("failed to save the URL batch: %w", err)
		}

		response := make([]model.BatchResponseItem, len(request))
		for i, item := range request {
			response[i] = model.BatchResponseItem{
				CorrelationID: item.CorrelationID,
				ShortURL:      h.shortURL(stored[positions[item.OriginalURL]].ID),
			}
		}

		return response, nil
	}

	return nil, repository.ErrIDConflict
}

var jsonBufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func writeJSON(c *gin.Context, status int, response any) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)

	if err := json.NewEncoder(buf).Encode(response); err != nil {
		log.Error().Err(err).Msg("writeJSON: failed to marshal response")
		c.Status(http.StatusInternalServerError)

		return
	}

	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	c.Data(status, contentTypeJSON, body)
}

// Redirect sends the client to the original URL behind a short identifier.
//
// Route: GET /{id}
//
// The request carries no body; the response body is empty and the target is
// returned in the Location header.
//
// Status codes:
//   - 307 Temporary Redirect — Location holds the original URL;
//   - 410 Gone — the short link has been deleted;
//   - 400 Bad Request — the identifier is unknown;
//   - 500 Internal Server Error — the repository failed.
//
// Handling is recorded as a [model.ActionFollow] audit event.
func (h *URLHandler) Redirect(c *gin.Context) {
	id := c.Param("id")

	originalURL, err := h.repo.Get(c.Request.Context(), id)
	if errors.Is(err, repository.ErrDeleted) {
		c.String(http.StatusGone, "short URL deleted")
		return
	}
	if errors.Is(err, repository.ErrNotFound) {
		c.String(http.StatusBadRequest, "unknown short URL id")
		return
	}
	if err != nil {
		log.Error().Err(err).Str("id", id).Msg("redirect: failed to look up the url")
		c.String(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}

	h.audit(c, model.ActionFollow, originalURL)

	c.Header("Location", originalURL)
	c.Status(http.StatusTemporaryRedirect)
}

// UserURLs lists every short link created by the current user.
//
// Route: GET /api/user/urls
//
// The user is taken from the auth cookie, so the request carries no body.
// Response body — a [model.UserURLItem] array:
//
//	[{"short_url": "http://localhost:8080/EwHXdJfB", "original_url": "https://practicum.yandex.ru/"}]
//
// Status codes:
//   - 200 OK — the list of links, deleted ones excluded;
//   - 204 No Content — the user has no links; the body is empty;
//   - 401 Unauthorized — {"error":"unauthorized"}; this only happens when the
//     request carries a cookie that is not authentic, because a request
//     without any cookie is given a freshly issued user by
//     middleware.AuthMiddleware;
//   - 500 Internal Server Error — {"error":"Internal Server Error"}.
func (h *URLHandler) UserURLs(c *gin.Context) {
	userID, authenticated := middleware.UserID(c)
	if !authenticated {
		log.Warn().Msg("userURLs: request carries no authentic user id")
		writeJSON(c, http.StatusUnauthorized, errorResponse{Error: "unauthorized"})
		return
	}

	records, err := h.repo.GetByUser(c.Request.Context(), userID)
	if err != nil {
		log.Error().Err(err).Msg("userURLs: failed to select the user urls")
		writeJSON(c, http.StatusInternalServerError, errorResponse{Error: http.StatusText(http.StatusInternalServerError)})
		return
	}
	if len(records) == 0 {
		c.Status(http.StatusNoContent)
		return
	}

	response := make([]model.UserURLItem, len(records))
	for i, rec := range records {
		response[i] = model.UserURLItem{ShortURL: h.shortURL(rec.ID), OriginalURL: rec.OriginalURL}
	}

	writeJSON(c, http.StatusOK, response)
}

// DeleteUserURLs schedules short links of the current user for deletion.
//
// Route: DELETE /api/user/urls
//
// Request body — a bare array of short identifiers, at most 1000 per request:
//
//	["EwHXdJfB", "RTfd56hn"]
//
// The identifiers are handed to the [Deleter] and the handler returns at once,
// before anything has been written, so a following [URLHandler.Redirect] may
// still succeed for a short while. Only links owned by the user are ever
// deleted; identifiers that belong to somebody else are ignored silently.
//
// Status codes:
//   - 202 Accepted — the identifiers have been accepted; the body is empty.
//     An empty array is accepted as well and schedules nothing;
//   - 400 Bad Request — {"error":"invalid request body"} for malformed JSON,
//     {"error":"too many ids: max 1000 per request"} for an oversized list;
//   - 401 Unauthorized — {"error":"unauthorized"}, as in [URLHandler.UserURLs].
func (h *URLHandler) DeleteUserURLs(c *gin.Context) {
	userID, authenticated := middleware.UserID(c)
	if !authenticated {
		log.Warn().Msg("deleteUserURLs: request carries no authentic user id")
		writeJSON(c, http.StatusUnauthorized, errorResponse{Error: "unauthorized"})
		return
	}

	var ids []string
	if err := json.NewDecoder(c.Request.Body).Decode(&ids); err != nil {
		log.Warn().Err(err).Msg("deleteUserURLs: failed to decode request body")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: "invalid request body"})
		return
	}
	if len(ids) > maxDeleteIDs {
		log.Warn().Int("count", len(ids)).Msg("deleteUserURLs: too many ids in a single request")
		writeJSON(c, http.StatusBadRequest, errorResponse{Error: errTooManyIDs})
		return
	}

	if len(ids) > 0 {
		h.deleter.Enqueue(userID, ids)
	}

	c.Status(http.StatusAccepted)
}

func (h *URLHandler) shortenURL(ctx context.Context, originalURL, userID string) (string, bool, error) {
	id, existed, err := h.save(ctx, originalURL, userID)
	if err != nil {
		return "", false, err
	}

	return h.shortURL(id), existed, nil
}

func (h *URLHandler) save(ctx context.Context, originalURL, userID string) (string, bool, error) {
	for attempt := 0; attempt < maxSaveAttempts; attempt++ {
		rec := repository.URLRecord{ID: generateID(), OriginalURL: originalURL, UserID: userID}

		storedID, err := h.repo.Save(ctx, rec)
		if err == nil {
			return storedID, false, nil
		}
		if errors.Is(err, repository.ErrURLConflict) {
			return storedID, true, nil
		}
		if !errors.Is(err, repository.ErrIDConflict) {
			return "", false, fmt.Errorf("failed to save the URL: %w", err)
		}
	}

	return "", false, repository.ErrIDConflict
}

func generateID() string {
	var b [idLength]byte

	v := rand.Uint64()
	for i := range b {
		b[i] = idAlphabet[v%uint64(len(idAlphabet))]
		v /= uint64(len(idAlphabet))
	}

	return string(b[:])
}
