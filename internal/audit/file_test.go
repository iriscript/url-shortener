package audit_test

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iriscript/url-shortener/internal/audit"
	"github.com/iriscript/url-shortener/internal/model"
)

func readEvents(t *testing.T, path string) []model.AuditEvent {
	t.Helper()

	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("failed to open the audit file: %v", err)
	}
	defer func() { _ = file.Close() }()

	var events []model.AuditEvent

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			t.Fatalf("audit file contains a blank line")
		}

		var event model.AuditEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("line %q is not valid JSON: %v", line, err)
		}

		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("failed to read the audit file: %v", err)
	}

	return events
}

func TestFileObserver_WritesOneJSONLinePerEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	observer, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("NewFileObserver failed: %v", err)
	}

	want := []model.AuditEvent{
		{Timestamp: 1700000000, Action: model.ActionShorten, UserID: "12315134", URL: "https://mylongdomain.com/my/long/path/"},
		{Timestamp: 1700000001, Action: model.ActionFollow, UserID: "12315134", URL: "https://go.dev/"},
	}
	for _, event := range want {
		if err := observer.Notify(context.Background(), event); err != nil {
			t.Fatalf("Notify failed: %v", err)
		}
	}

	if err := observer.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	got := readEvents(t, path)
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestFileObserver_AppendsToAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "audit.log")

	first, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("NewFileObserver failed: %v", err)
	}
	if err := first.Notify(context.Background(), model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://first.example/"}); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	second, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("NewFileObserver failed on reopen: %v", err)
	}
	if err := second.Notify(context.Background(), model.AuditEvent{Timestamp: 2, Action: model.ActionFollow, URL: "https://second.example/"}); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	got := readEvents(t, path)
	if len(got) != 2 {
		t.Fatalf("got %d lines, want 2 (the reopened sink must append, not truncate)", len(got))
	}
	if got[0].URL != "https://first.example/" || got[1].URL != "https://second.example/" {
		t.Errorf("events = %+v, want the first event followed by the second", got)
	}
}

func TestFileObserver_OmitsEmptyUserID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	observer, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("NewFileObserver failed: %v", err)
	}
	if err := observer.Notify(context.Background(), model.AuditEvent{Timestamp: 1, Action: model.ActionFollow, URL: "https://go.dev/"}); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	if err := observer.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read the audit file: %v", err)
	}
	if strings.Contains(string(raw), "user_id") {
		t.Errorf("line = %q, want no user_id key when the user is unknown", strings.TrimSpace(string(raw)))
	}
}

func TestFileObserver_NotifyAfterCloseFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	observer, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("NewFileObserver failed: %v", err)
	}
	if err := observer.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if err := observer.Notify(context.Background(), model.AuditEvent{Action: model.ActionShorten}); err == nil {
		t.Error("Notify after Close returned nil, want an error")
	}
}

func TestFileObserver_Name(t *testing.T) {
	observer, err := audit.NewFileObserver(filepath.Join(t.TempDir(), "audit.log"))
	if err != nil {
		t.Fatalf("NewFileObserver failed: %v", err)
	}
	t.Cleanup(func() { _ = observer.Close() })

	if got := observer.Name(); got != "file" {
		t.Errorf("Name() = %q, want %q", got, "file")
	}
}
