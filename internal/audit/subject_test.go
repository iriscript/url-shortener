package audit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/iriscript/url-shortener/internal/audit"
	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/model"
)

var errSinkFailed = errors.New("sink failed")

var testSubjectConfig = config.AuditConfig{Buffer: 8, Timeout: time.Second}

// fakeObserver records the events delivered to it and can fail on purpose.
type fakeObserver struct {
	name     string
	err      error
	closeErr error

	mu     sync.Mutex
	events []model.AuditEvent
	closed bool
}

var _ audit.Observer = (*fakeObserver)(nil)

func (f *fakeObserver) Name() string {
	return f.name
}

func (f *fakeObserver) Notify(_ context.Context, event model.AuditEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.events = append(f.events, event)

	return f.err
}

func (f *fakeObserver) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed = true

	return f.closeErr
}

func (f *fakeObserver) collected() []model.AuditEvent {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]model.AuditEvent(nil), f.events...)
}

func (f *fakeObserver) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.closed
}

// blockingObserver holds the dispatch loop until release is closed. When
// entered is set, it reports there that a delivery has started.
type blockingObserver struct {
	release chan struct{}
	entered chan struct{}
}

var _ audit.Observer = (*blockingObserver)(nil)

func (b *blockingObserver) Name() string { return "blocking" }

func (b *blockingObserver) Notify(ctx context.Context, _ model.AuditEvent) error {
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		default:
		}
	}

	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func stopSubject(t *testing.T, s *audit.Subject) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := s.Stop(ctx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestSubject_NotifiesEverySubscriber(t *testing.T) {
	first := &fakeObserver{name: "first"}
	second := &fakeObserver{name: "second"}

	subject := audit.NewSubject(testSubjectConfig)
	subject.Subscribe(first)
	subject.Subscribe(second)

	want := []model.AuditEvent{
		{Timestamp: 1, Action: model.ActionShorten, UserID: "u1", URL: "https://go.dev/"},
		{Timestamp: 2, Action: model.ActionFollow, UserID: "u1", URL: "https://go.dev/"},
	}
	for _, event := range want {
		subject.Notify(event)
	}

	// Stop drains the queue, so once it returns every event has been delivered.
	stopSubject(t, subject)

	for _, observer := range []*fakeObserver{first, second} {
		got := observer.collected()
		if len(got) != len(want) {
			t.Fatalf("%s got %d events, want %d", observer.name, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s event %d = %+v, want %+v", observer.name, i, got[i], want[i])
			}
		}
	}
}

func TestSubject_FailingObserverDoesNotStopTheRest(t *testing.T) {
	failing := &fakeObserver{name: "failing", err: errSinkFailed}
	healthy := &fakeObserver{name: "healthy"}

	subject := audit.NewSubject(testSubjectConfig)
	subject.Subscribe(failing)
	subject.Subscribe(healthy)

	subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})
	stopSubject(t, subject)

	if got := len(healthy.collected()); got != 1 {
		t.Errorf("healthy sink got %d events, want 1", got)
	}
}

func TestSubject_WithoutObserversDropsEvents(t *testing.T) {
	subject := audit.NewSubject(testSubjectConfig)

	subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})

	stopSubject(t, subject)
}

func TestSubject_NotifyAfterStopIsNoOp(t *testing.T) {
	observer := &fakeObserver{name: "sink"}

	subject := audit.NewSubject(testSubjectConfig)
	subject.Subscribe(observer)

	stopSubject(t, subject)

	subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})

	if got := len(observer.collected()); got != 0 {
		t.Errorf("sink got %d events after Stop, want 0", got)
	}
}

func TestSubject_StopClosesObserversAndIsIdempotent(t *testing.T) {
	observer := &fakeObserver{name: "sink"}

	subject := audit.NewSubject(testSubjectConfig)
	subject.Subscribe(observer)

	stopSubject(t, subject)

	if !observer.isClosed() {
		t.Error("Stop did not close the sink")
	}

	stopSubject(t, subject)
}

func TestSubject_NotifyDoesNotBlockOnAFullBuffer(t *testing.T) {
	release := make(chan struct{})

	subject := audit.NewSubject(config.AuditConfig{Buffer: 1, Timeout: 5 * time.Second})
	subject.Subscribe(&blockingObserver{release: release})

	done := make(chan struct{})
	go func() {
		defer close(done)

		// Far more events than the buffer holds; none of them may block.
		for i := range 100 {
			subject.Notify(model.AuditEvent{Timestamp: int64(i), Action: model.ActionShorten, URL: "https://go.dev/"})
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Notify blocked while the buffer was full")
	}

	close(release)
	stopSubject(t, subject)
}

func TestSubject_FileSinkGetsEveryEventWhenTheQueueOverflows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	file, err := audit.NewFileObserver(path)
	if err != nil {
		t.Fatalf("failed to create the file sink: %v", err)
	}

	release := make(chan struct{})
	entered := make(chan struct{}, 1)

	subject := audit.NewSubject(config.AuditConfig{Buffer: 1, Timeout: 5 * time.Second})
	subject.Subscribe(&blockingObserver{release: release, entered: entered})
	subject.Subscribe(file)

	want := []model.AuditEvent{
		{Timestamp: 1, Action: model.ActionShorten, UserID: "u1", URL: "https://go.dev/1"},
		{Timestamp: 2, Action: model.ActionShorten, UserID: "u1", URL: "https://go.dev/2"},
		{Timestamp: 3, Action: model.ActionFollow, UserID: "u1", URL: "https://go.dev/3"},
	}

	subject.Notify(want[0])

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the slow sink never started handling the first event")
	}

	subject.Notify(want[1])
	subject.Notify(want[2])

	close(release)
	stopSubject(t, subject)

	got := readEvents(t, path)
	if len(got) != len(want) {
		t.Fatalf("the file sink got %d of %d events", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSubject_StopTimeoutDoesNotCancelTheRelease(t *testing.T) {
	release := make(chan struct{})
	sink := &fakeObserver{name: "sink"}

	subject := audit.NewSubject(config.AuditConfig{Buffer: 1, Timeout: 5 * time.Second})
	subject.Subscribe(&blockingObserver{release: release})
	subject.Subscribe(sink)

	subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	if err := subject.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop error = %v, want %v", err, context.DeadlineExceeded)
	}
	if sink.isClosed() {
		t.Fatal("the sink was closed while the dispatch was still running")
	}

	close(release)

	// The worker owns the shutdown, so the expired context above only gave up
	// waiting; the sinks are still released and a later Stop reports it.
	stopSubject(t, subject)

	if !sink.isClosed() {
		t.Error("the sink stayed open after the dispatch had finished")
	}
	if got := len(sink.collected()); got != 1 {
		t.Errorf("sink got %d events, want 1", got)
	}
}

func TestSubject_DeliversEveryEventWhenASinkFallsBehind(t *testing.T) {
	release := make(chan struct{})
	sink := &fakeObserver{name: "sink"}

	subject := audit.NewSubject(config.AuditConfig{Buffer: 1, Timeout: 5 * time.Second})
	subject.Subscribe(&blockingObserver{release: release})
	subject.Subscribe(sink)

	const total = 50
	for i := range total {
		subject.Notify(model.AuditEvent{Timestamp: int64(i), Action: model.ActionShorten, URL: "https://go.dev/"})
	}

	close(release)
	stopSubject(t, subject)

	got := sink.collected()
	if len(got) != total {
		t.Fatalf("sink got %d events, want %d", len(got), total)
	}
	for i, event := range got {
		if event.Timestamp != int64(i) {
			t.Fatalf("event %d has timestamp %d, want %d", i, event.Timestamp, i)
		}
	}
}

func TestSubject_CloseErrorReachesEveryStopCaller(t *testing.T) {
	sink := &fakeObserver{name: "sink", closeErr: errSinkFailed}

	subject := audit.NewSubject(testSubjectConfig)
	subject.Subscribe(sink)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := subject.Stop(ctx); !errors.Is(err, errSinkFailed) {
		t.Fatalf("first Stop error = %v, want %v", err, errSinkFailed)
	}
	if err := subject.Stop(ctx); !errors.Is(err, errSinkFailed) {
		t.Errorf("second Stop error = %v, want %v", err, errSinkFailed)
	}
}

func TestNew_SubscribesOnlyTheConfiguredSinks(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name      string
		file      string
		remote    bool
		wantPosts int
	}{
		{
			name: "no sink configured",
		},
		{
			name: "file sink only",
			file: filepath.Join(dir, "file-only.log"),
		},
		{
			name:      "remote sink only",
			remote:    true,
			wantPosts: 1,
		},
		{
			name:      "both sinks",
			file:      filepath.Join(dir, "both.log"),
			remote:    true,
			wantPosts: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			posts := make(chan struct{}, 8)
			probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				posts <- struct{}{}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(probe.Close)

			cfg := config.AuditConfig{Buffer: 8, Timeout: time.Second, File: tt.file}
			if tt.remote {
				cfg.URL = probe.URL
			}

			subject, err := audit.New(cfg)
			if err != nil {
				t.Fatalf("New failed: %v", err)
			}

			subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})
			stopSubject(t, subject)

			if tt.file != "" {
				if got := readEvents(t, tt.file); len(got) != 1 {
					t.Errorf("audit file has %d lines, want 1", len(got))
				}
			}

			if got := len(posts); got != tt.wantPosts {
				t.Errorf("remote sink got %d requests, want %d", got, tt.wantPosts)
			}
		})
	}
}

func TestNew_WithoutAPathCreatesNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")

	subject, err := audit.New(config.AuditConfig{Buffer: 8, Timeout: time.Second})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	subject.Notify(model.AuditEvent{Timestamp: 1, Action: model.ActionShorten, URL: "https://go.dev/"})
	stopSubject(t, subject)

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("os.Stat(%q) error = %v, want %v: no audit file may appear when AUDIT_FILE is unset", path, err, os.ErrNotExist)
	}
}

func TestNew_RejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.AuditConfig
	}{
		{
			name: "negative buffer",
			cfg:  config.AuditConfig{Buffer: -1, Timeout: time.Second},
		},
		{
			name: "remote sink without a timeout",
			cfg:  config.AuditConfig{Buffer: 8, URL: "http://localhost:0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := audit.New(tt.cfg); err == nil {
				t.Error("New returned nil error, want a validation error")
			}
		})
	}
}
