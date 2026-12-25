package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/iriscript/url-shortener/internal/audit"
	"github.com/iriscript/url-shortener/internal/model"
)

const testTimeout = time.Second

func TestHTTPObserver_PostsTheEvent(t *testing.T) {
	type captured struct {
		method      string
		path        string
		contentType string
		event       model.AuditEvent
	}

	got := make(chan captured, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read the request body: %v", err)
		}

		var event model.AuditEvent
		if err := json.Unmarshal(body, &event); err != nil {
			t.Errorf("body %q is not valid JSON: %v", body, err)
		}

		got <- captured{
			method:      r.Method,
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			event:       event,
		}

		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(ts.Close)

	want := model.AuditEvent{
		Timestamp: 1700000000,
		Action:    model.ActionShorten,
		UserID:    "12315134",
		URL:       "https://mylongdomain.com/my/long/path/to/shorten/",
	}

	observer := audit.NewHTTPObserver(ts.URL+"/audit", testTimeout)
	if err := observer.Notify(context.Background(), want); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}

	select {
	case c := <-got:
		if c.method != http.MethodPost {
			t.Errorf("method = %q, want %q", c.method, http.MethodPost)
		}
		if c.path != "/audit" {
			t.Errorf("path = %q, want %q", c.path, "/audit")
		}
		if c.contentType != "application/json" {
			t.Errorf("Content-Type = %q, want %q", c.contentType, "application/json")
		}
		if c.event != want {
			t.Errorf("event = %+v, want %+v", c.event, want)
		}
	case <-time.After(testTimeout):
		t.Fatal("the remote sink received no request")
	}
}

func TestHTTPObserver_ReportsRejectedEvent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)

	observer := audit.NewHTTPObserver(ts.URL, testTimeout)

	err := observer.Notify(context.Background(), model.AuditEvent{Action: model.ActionShorten, URL: "https://go.dev/"})
	if !errors.Is(err, audit.ErrRemoteRejected) {
		t.Fatalf("Notify error = %v, want %v", err, audit.ErrRemoteRejected)
	}
}

func TestHTTPObserver_ReportsUnreachableServer(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := ts.URL
	ts.Close()

	observer := audit.NewHTTPObserver(url, testTimeout)

	if err := observer.Notify(context.Background(), model.AuditEvent{Action: model.ActionFollow}); err == nil {
		t.Error("Notify against a closed server returned nil, want an error")
	}
}

func TestHTTPObserver_Name(t *testing.T) {
	if got := audit.NewHTTPObserver("http://localhost:0", testTimeout).Name(); got != "http" {
		t.Errorf("Name() = %q, want %q", got, "http")
	}
}
