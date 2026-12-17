package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/iriscript/url-shortener/internal/model"
	"github.com/iriscript/url-shortener/internal/repository"
)

const auditUserID = "12315134"

func TestURLHandler_AuditsShorten(t *testing.T) {
	const originalURL = "https://mylongdomain.com/my/long/path/to/shorten/"

	tests := []struct {
		name       string
		saveErr    error
		wantStatus int
	}{
		{
			name:       "created",
			wantStatus: http.StatusCreated,
		},
		{
			name:       "already shortened",
			saveErr:    repository.ErrURLConflict,
			wantStatus: http.StatusConflict,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditor := &mockAuditor{}
			repo := &mockRepository{
				saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) {
					return rec.ID, tt.saveErr
				},
			}

			client := newTestClient(newTestHTTPServerWithAuditor(t, repo, auditor))

			resp, err := client.R().
				SetCookie(&http.Cookie{Name: "auth", Value: mustToken(t, auditUserID, testSecret, time.Hour)}).
				SetHeader("Content-Type", "text/plain").
				SetBody(originalURL).
				Post("/")
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode() != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode(), tt.wantStatus)
			}

			assertSingleEvent(t, auditor, model.ActionShorten, auditUserID, originalURL)
		})
	}
}

func TestURLHandler_AuditsShortenJSON(t *testing.T) {
	const originalURL = "https://mylongdomain.com/my/long/path/to/shorten/"

	auditor := &mockAuditor{}
	repo := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
	}

	client := newTestClient(newTestHTTPServerWithAuditor(t, repo, auditor))

	resp, err := client.R().
		SetCookie(&http.Cookie{Name: "auth", Value: mustToken(t, auditUserID, testSecret, time.Hour)}).
		SetHeader("Content-Type", "application/json").
		SetBody(model.ShortenRequest{URL: originalURL}).
		Post("/api/shorten")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode() != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusCreated)
	}

	assertSingleEvent(t, auditor, model.ActionShorten, auditUserID, originalURL)
}

func TestURLHandler_AuditsRedirect(t *testing.T) {
	const originalURL = "https://mylongdomain.com/my/long/path/to/shorten/"

	auditor := &mockAuditor{}
	repo := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
		getFunc:  func(context.Context, string) (string, error) { return originalURL, nil },
	}

	client := newTestClient(newTestHTTPServerWithAuditor(t, repo, auditor))

	resp, err := client.R().
		SetCookie(&http.Cookie{Name: "auth", Value: mustToken(t, auditUserID, testSecret, time.Hour)}).
		Get("/4rSPg8ap")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode() != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusTemporaryRedirect)
	}

	// The audited URL is the original one, never the short id that was requested.
	assertSingleEvent(t, auditor, model.ActionFollow, auditUserID, originalURL)
}

func TestURLHandler_AuditsAnonymousUser(t *testing.T) {
	const originalURL = "https://go.dev/"

	auditor := &mockAuditor{}
	repo := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
	}

	client := newTestClient(newTestHTTPServerWithAuditor(t, repo, auditor))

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

	events := auditor.collected()
	if len(events) != 1 {
		t.Fatalf("got %d audit events, want 1", len(events))
	}

	// A caller without a cookie is issued a fresh id, which the event carries.
	if events[0].UserID == "" {
		t.Error("event carries no user id, want the freshly issued one")
	}
	if events[0].URL != originalURL {
		t.Errorf("event url = %q, want %q", events[0].URL, originalURL)
	}
}

func TestURLHandler_DoesNotAuditFailedRequests(t *testing.T) {
	tests := []struct {
		name       string
		repo       *mockRepository
		wantStatus int
		do         string
		body       string
	}{
		{
			name: "empty body",
			repo: &mockRepository{
				saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
			},
			wantStatus: http.StatusBadRequest,
			do:         "POST /",
			body:       "",
		},
		{
			name: "invalid json",
			repo: &mockRepository{
				saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
			},
			wantStatus: http.StatusBadRequest,
			do:         "POST /api/shorten",
			body:       "{",
		},
		{
			name: "unknown short url",
			repo: &mockRepository{
				saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
				getFunc:  func(context.Context, string) (string, error) { return "", repository.ErrNotFound },
			},
			wantStatus: http.StatusBadRequest,
			do:         "GET /4rSPg8ap",
		},
		{
			name: "deleted short url",
			repo: &mockRepository{
				saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
				getFunc:  func(context.Context, string) (string, error) { return "", repository.ErrDeleted },
			},
			wantStatus: http.StatusGone,
			do:         "GET /4rSPg8ap",
		},
		{
			name: "repository is unavailable",
			repo: &mockRepository{
				saveFunc: func(_ context.Context, _ repository.URLRecord) (string, error) {
					return "", repository.ErrClosed
				},
			},
			wantStatus: http.StatusInternalServerError,
			do:         "POST /",
			body:       "https://go.dev/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditor := &mockAuditor{}
			client := newTestClient(newTestHTTPServerWithAuditor(t, tt.repo, auditor))

			req := client.R().
				SetCookie(&http.Cookie{Name: "auth", Value: mustToken(t, auditUserID, testSecret, time.Hour)})

			var resp *resty.Response
			var err error

			switch tt.do {
			case "POST /":
				resp, err = req.SetHeader("Content-Type", "text/plain").SetBody(tt.body).Post("/")
			case "POST /api/shorten":
				resp, err = req.SetHeader("Content-Type", "application/json").SetBody(tt.body).Post("/api/shorten")
			default:
				resp, err = req.Get("/4rSPg8ap")
			}
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode() != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode(), tt.wantStatus)
			}

			if events := auditor.collected(); len(events) != 0 {
				t.Errorf("got %d audit events, want none for a failed request: %+v", len(events), events)
			}
		})
	}
}

func TestURLHandler_DoesNotAuditBatch(t *testing.T) {
	auditor := &mockAuditor{}
	repo := &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
	}

	client := newTestClient(newTestHTTPServerWithAuditor(t, repo, auditor))

	resp, err := client.R().
		SetHeader("Content-Type", "application/json").
		SetBody([]model.BatchRequestItem{{CorrelationID: "1", OriginalURL: "https://go.dev/"}}).
		Post("/api/shorten/batch")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode() != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode(), http.StatusCreated)
	}

	if events := auditor.collected(); len(events) != 0 {
		t.Errorf("got %d audit events, want none: the batch endpoint is out of the audit scope", len(events))
	}
}

func assertSingleEvent(t *testing.T, auditor *mockAuditor, action, userID, originalURL string) {
	t.Helper()

	events := auditor.collected()
	if len(events) != 1 {
		t.Fatalf("got %d audit events, want 1", len(events))
	}

	event := events[0]
	if event.Action != action {
		t.Errorf("event action = %q, want %q", event.Action, action)
	}
	if event.UserID != userID {
		t.Errorf("event user id = %q, want %q", event.UserID, userID)
	}
	if event.URL != originalURL {
		t.Errorf("event url = %q, want %q", event.URL, originalURL)
	}

	now := time.Now().Unix()
	if event.Timestamp <= 0 || event.Timestamp > now {
		t.Errorf("event ts = %d, want a unix timestamp in (0, %d]", event.Timestamp, now)
	}
}
