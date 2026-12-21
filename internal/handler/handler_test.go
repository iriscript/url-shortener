package handler_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/iriscript/url-shortener/internal/auth"
	"github.com/iriscript/url-shortener/internal/model"
	"github.com/iriscript/url-shortener/internal/router"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/handler"
	"github.com/iriscript/url-shortener/internal/repository"
)

const (
	baseURL    = "http://localhost:8080"
	testSecret = "test-secret"
)

var shortURLPattern = regexp.MustCompile(`^` + regexp.QuoteMeta(baseURL) + `/[a-zA-Z0-9]{8}$`)

var testDeleterConfig = config.DeleterConfig{
	Workers:       1,
	MaxWriters:    4,
	TaskBuffer:    1,
	BatchSize:     100,
	FlushInterval: time.Hour,
	FlushTimeout:  time.Second,
}

func mustToken(t testing.TB, userID string, secret string, ttl time.Duration) string {
	t.Helper()

	token, err := auth.NewToken(userID, []byte(secret), ttl)
	if err != nil {
		t.Fatalf("NewToken failed: %v", err)
	}

	return token
}

type mockRepository struct {
	saveFunc      func(ctx context.Context, rec repository.URLRecord) (string, error)
	saveBatchFunc func(ctx context.Context, records []repository.URLRecord) ([]repository.URLRecord, error)
	getFunc       func(ctx context.Context, id string) (string, error)
	getByUserFunc func(ctx context.Context, userID string) ([]repository.URLRecord, error)
}

var _ handler.URLRepository = (*mockRepository)(nil)

func (m *mockRepository) Save(ctx context.Context, rec repository.URLRecord) (string, error) {
	return m.saveFunc(ctx, rec)
}

// SaveBatch falls back to repeated Save calls so that tests which only set
// saveFunc keep working.
func (m *mockRepository) SaveBatch(ctx context.Context, records []repository.URLRecord) ([]repository.URLRecord, error) {
	if m.saveBatchFunc != nil {
		return m.saveBatchFunc(ctx, records)
	}

	stored := make([]repository.URLRecord, len(records))
	for i, rec := range records {
		id, err := m.saveFunc(ctx, rec)
		if err != nil {
			return nil, err
		}

		stored[i] = repository.URLRecord{ID: id, OriginalURL: rec.OriginalURL, UserID: rec.UserID}
	}

	return stored, nil
}

func (m *mockRepository) Get(ctx context.Context, id string) (string, error) {
	return m.getFunc(ctx, id)
}

func (m *mockRepository) GetByUser(ctx context.Context, userID string) ([]repository.URLRecord, error) {
	if m.getByUserFunc == nil {
		return nil, nil
	}

	return m.getByUserFunc(ctx, userID)
}

type mockDeleter struct {
	enqueueFunc func(userID string, ids []string)
}

var _ handler.Deleter = (*mockDeleter)(nil)

func (m *mockDeleter) Enqueue(userID string, ids []string) {
	if m.enqueueFunc != nil {
		m.enqueueFunc(userID, ids)
	}
}

// mockAuditor records every published event so tests can assert on the fan-out.
type mockAuditor struct {
	mu     sync.Mutex
	events []model.AuditEvent
}

var _ handler.Auditor = (*mockAuditor)(nil)

func (m *mockAuditor) Notify(event model.AuditEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.events = append(m.events, event)
}

func (m *mockAuditor) collected() []model.AuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]model.AuditEvent(nil), m.events...)
}

func newTestHTTPServer(t testing.TB, repo handler.URLRepository) *httptest.Server {
	t.Helper()

	return newTestHTTPServerWithDeleter(t, repo, &mockDeleter{})
}

func newTestHTTPServerWithDeleter(t testing.TB, repo handler.URLRepository, del handler.Deleter) *httptest.Server {
	t.Helper()

	return newTestHTTPServerWith(t, repo, del, &mockAuditor{})
}

func newTestHTTPServerWithAuditor(t testing.TB, repo handler.URLRepository, aud handler.Auditor) *httptest.Server {
	t.Helper()

	return newTestHTTPServerWith(t, repo, &mockDeleter{}, aud)
}

func newTestHTTPServerWith(t testing.TB, repo handler.URLRepository, del handler.Deleter, aud handler.Auditor) *httptest.Server {
	t.Helper()

	h, err := handler.NewURLHandler(repo, del, aud, config.HandlerConfig{BaseURL: baseURL})
	if err != nil {
		t.Fatalf("NewURLHandler failed: %v", err)
	}

	rout := router.NewRouter(
		h,
		handler.NewPingHandler(&mockPinger{pingFunc: func(context.Context) error { return nil }}),
		config.AuthConfig{SecretKey: testSecret},
	)
	ts := httptest.NewServer(rout)
	t.Cleanup(ts.Close)

	return ts
}

func newTestServer(t testing.TB, repo handler.URLRepository) *resty.Client {
	t.Helper()

	return newTestClient(newTestHTTPServer(t, repo))
}

func newTestServerWithDeleter(t testing.TB, repo handler.URLRepository, del handler.Deleter) *resty.Client {
	t.Helper()

	return newTestClient(newTestHTTPServerWithDeleter(t, repo, del))
}

func newTestClient(ts *httptest.Server) *resty.Client {
	return resty.New().
		SetBaseURL(ts.URL).
		SetRedirectPolicy(resty.RedirectPolicyFunc(func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}))
}

func TestURLHandler_Shorten(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "valid url",
			body:       "https://practicum.yandex.ru/",
			wantStatus: http.StatusCreated,
		},
		{
			name:       "empty body",
			body:       "",
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newTestServer(t, repository.NewMemoryRepository())

			resp, err := client.R().
				SetHeader("Content-Type", "text/plain").
				SetBody(tt.body).
				Post("/")
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}

			if resp.StatusCode() != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode(), tt.wantStatus)
			}

			if tt.wantStatus != http.StatusCreated {
				return
			}

			if ct := resp.Header().Get("Content-Type"); ct != "text/plain" {
				t.Errorf("Content-Type = %q, want %q", ct, "text/plain")
			}

			body := resp.String()
			if !shortURLPattern.MatchString(body) {
				t.Errorf("body = %q, want match of %q", body, shortURLPattern.String())
			}
		})
	}
}

func TestURLHandler_Shorten_UsesRepository(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	var gotSavedID, gotSavedURL string
	mock := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) {
			gotSavedID = rec.ID
			gotSavedURL = rec.OriginalURL
			return rec.ID, nil
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().
		SetHeader("Content-Type", "text/plain").
		SetBody(originalURL).
		Post("/")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusCreated)
	}

	if gotSavedURL != originalURL {
		t.Errorf("repo.Save called with %q, want %q", gotSavedURL, originalURL)
	}

	wantBody := baseURL + "/" + gotSavedID
	if got := resp.String(); got != wantBody {
		t.Errorf("body = %q, want %q", got, wantBody)
	}
}

func TestURLHandler_Shorten_ReturnsInternalErrorWhenIDsExhausted(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	mock := &mockRepository{
		saveFunc: func(_ context.Context, _ repository.URLRecord) (string, error) {
			return "", repository.ErrIDConflict
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().
		SetHeader("Content-Type", "text/plain").
		SetBody(originalURL).
		Post("/")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusInternalServerError)
	}
}

func TestURLHandler_ShortenJSON(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "valid url",
			body:       `{"url":"https://practicum.yandex.ru/"}`,
			wantStatus: http.StatusCreated,
		},
		{
			name:       "empty url",
			body:       `{"url":""}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed json",
			body:       `{`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty body",
			body:       "",
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newTestServer(t, repository.NewMemoryRepository())

			resp, err := client.R().
				SetHeader("Content-Type", "application/json").
				SetBody(tt.body).
				Post("/api/shorten")
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}

			if resp.StatusCode() != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode(), tt.wantStatus)
			}

			if ct := resp.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want %q", ct, "application/json; charset=utf-8")
			}

			if tt.wantStatus != http.StatusCreated {
				return
			}

			var got model.ShortenResponse
			if err := json.Unmarshal(resp.Body(), &got); err != nil {
				t.Fatalf("failed to decode response %q: %v", resp.String(), err)
			}

			if !shortURLPattern.MatchString(got.Result) {
				t.Errorf("result = %q, want match of %q", got.Result, shortURLPattern.String())
			}
		})
	}
}

func TestURLHandler_ShortenJSON_UsesRepository(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	var gotSavedID, gotSavedURL string
	mock := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) {
			gotSavedID = rec.ID
			gotSavedURL = rec.OriginalURL
			return rec.ID, nil
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(model.ShortenRequest{URL: originalURL}).
		Post("/api/shorten")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusCreated)
	}

	if gotSavedURL != originalURL {
		t.Errorf("repo.Save called with %q, want %q", gotSavedURL, originalURL)
	}

	var got model.ShortenResponse
	if err := json.Unmarshal(resp.Body(), &got); err != nil {
		t.Fatalf("failed to decode response %q: %v", resp.String(), err)
	}

	wantResult := baseURL + "/" + gotSavedID
	if got.Result != wantResult {
		t.Errorf("result = %q, want %q", got.Result, wantResult)
	}
}

func TestURLHandler_ShortenJSON_ReturnsInternalErrorWhenIDsExhausted(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	mock := &mockRepository{
		saveFunc: func(_ context.Context, _ repository.URLRecord) (string, error) {
			return "", repository.ErrIDConflict
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(model.ShortenRequest{URL: originalURL}).
		Post("/api/shorten")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusInternalServerError)
	}
}

func TestURLHandler_Redirect(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"
	const knownID = "knownID1"

	tests := []struct {
		name         string
		id           string
		wantStatus   int
		wantLocation string
	}{
		{
			name:         "known id",
			id:           knownID,
			wantStatus:   http.StatusTemporaryRedirect,
			wantLocation: originalURL,
		},
		{
			name:       "unknown id",
			id:         "doesNotExist",
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := repository.NewMemoryRepository()
			if _, err := repo.Save(context.Background(), repository.URLRecord{ID: knownID, OriginalURL: originalURL}); err != nil {
				t.Fatalf("repo.Save failed: %v", err)
			}
			client := newTestServer(t, repo)

			resp, err := client.R().Get("/" + tt.id)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}

			if resp.StatusCode() != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode(), tt.wantStatus)
			}

			if loc := resp.Header().Get("Location"); loc != tt.wantLocation {
				t.Errorf("Location = %q, want %q", loc, tt.wantLocation)
			}
		})
	}
}

func TestURLHandler_Redirect_UnknownIDNeverHitsRepository(t *testing.T) {
	mock := &mockRepository{
		getFunc: func(_ context.Context, id string) (string, error) {
			return "", repository.ErrNotFound
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().Get("/anyID123")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusBadRequest)
	}
}

func TestURLHandler_Redirect_DeletedURL(t *testing.T) {
	mock := &mockRepository{
		getFunc: func(_ context.Context, id string) (string, error) {
			return "", repository.ErrDeleted
		},
	}

	client := newTestServer(t, mock)

	resp, err := client.R().Get("/deletedID1")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode() != http.StatusGone {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusGone)
	}
}

func TestURLHandler_ShortenAndRedirect_RoundTrip(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	client := newTestServer(t, repository.NewMemoryRepository())

	postResp, err := client.R().
		SetHeader("Content-Type", "text/plain").
		SetBody(originalURL).
		Post("/")
	if err != nil {
		t.Fatalf("POST request failed: %v", err)
	}

	if postResp.StatusCode() != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d", postResp.StatusCode(), http.StatusCreated)
	}

	shortURL := postResp.String()
	id := shortURL[len(baseURL+"/"):]

	getResp, err := client.R().Get("/" + id)
	if err != nil {
		t.Fatalf("GET request failed: %v", err)
	}

	if getResp.StatusCode() != http.StatusTemporaryRedirect {
		t.Fatalf("GET status = %d, want %d", getResp.StatusCode(), http.StatusTemporaryRedirect)
	}

	if loc := getResp.Header().Get("Location"); loc != originalURL {
		t.Errorf("Location = %q, want %q", loc, originalURL)
	}
}

func TestURLHandler_ShortenJSONAndRedirect_RoundTrip(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	client := newTestServer(t, repository.NewMemoryRepository())

	postResp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody(model.ShortenRequest{URL: originalURL}).
		Post("/api/shorten")
	if err != nil {
		t.Fatalf("POST request failed: %v", err)
	}

	if postResp.StatusCode() != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d", postResp.StatusCode(), http.StatusCreated)
	}

	var shortened model.ShortenResponse
	if err := json.Unmarshal(postResp.Body(), &shortened); err != nil {
		t.Fatalf("failed to decode response %q: %v", postResp.String(), err)
	}

	id := strings.TrimPrefix(shortened.Result, baseURL+"/")

	getResp, err := client.R().Get("/" + id)
	if err != nil {
		t.Fatalf("GET request failed: %v", err)
	}

	if getResp.StatusCode() != http.StatusTemporaryRedirect {
		t.Fatalf("GET status = %d, want %d", getResp.StatusCode(), http.StatusTemporaryRedirect)
	}

	if loc := getResp.Header().Get("Location"); loc != originalURL {
		t.Errorf("Location = %q, want %q", loc, originalURL)
	}
}

func TestURLHandler_ShortenJSON_Gzip(t *testing.T) {
	const originalURL = "https://practicum.yandex.ru/"

	ts := newTestHTTPServer(t, repository.NewMemoryRepository())

	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write([]byte(`{"url":"` + originalURL + `"}`)); err != nil {
		t.Fatalf("failed to compress request body: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("failed to close gzip writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/shorten", &compressed)
	if err != nil {
		t.Fatalf("failed to build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusCreated)
	}

	if enc := resp.Header.Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding = %q, want %q", enc, "gzip")
	}

	gr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("response body is not valid gzip: %v", err)
	}
	defer func() { _ = gr.Close() }()

	var got model.ShortenResponse
	if err := json.NewDecoder(gr).Decode(&got); err != nil {
		t.Fatalf("failed to decode decompressed response: %v", err)
	}

	if !shortURLPattern.MatchString(got.Result) {
		t.Errorf("result = %q, want match of %q", got.Result, shortURLPattern.String())
	}
}
