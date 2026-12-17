// Package audit implements request auditing with the observer pattern: handlers
// publish events to a Subject, which fans them out to every subscribed Observer.
package audit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/rs/zerolog/log"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/model"
)

const contentTypeJSON = "application/json"

var (
	// ErrClosed means the sink has already been closed and no longer accepts
	// events.
	ErrClosed = errors.New("audit sink is closed")
	// ErrRemoteRejected means the remote audit server answered the event with a
	// 4xx or 5xx status.
	ErrRemoteRejected = errors.New("remote audit server rejected the event")
)

// Observer is an audit sink the Subject delivers events to.
type Observer interface {
	Name() string
	Notify(ctx context.Context, event model.AuditEvent) error
}

// Subject is the audit event source. It owns the list of observers and delivers
// events to them from a background worker so handlers never wait on a sink.
type Subject struct {
	cfg       config.AuditConfig
	events    chan model.AuditEvent
	done      chan struct{}
	mu        sync.Mutex
	observers []Observer
	closed    bool
}

// New builds a Subject and subscribes the sinks enabled by cfg: the file sink
// when cfg.File is set, the remote sink when cfg.URL is set. With neither set
// the Subject has no observers and auditing is effectively disabled.
func New(cfg config.AuditConfig) (*Subject, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	s := NewSubject(cfg)

	if cfg.File != "" {
		file, err := NewFileObserver(cfg.File)
		if err != nil {
			return nil, err
		}

		s.Subscribe(file)
		log.Info().Str("auditFile", cfg.File).Msg("Audit events are written to a file")
	}

	if cfg.URL != "" {
		s.Subscribe(NewHTTPObserver(cfg.URL, cfg.Timeout))
		log.Info().Str("auditURL", cfg.URL).Msg("Audit events are sent to a remote server")
	}

	return s, nil
}

// NewSubject starts a Subject without any observers.
func NewSubject(cfg config.AuditConfig) *Subject {
	s := &Subject{
		cfg:    cfg,
		events: make(chan model.AuditEvent, cfg.Buffer),
		done:   make(chan struct{}),
	}

	go s.run()

	return s
}

func validateConfig(cfg config.AuditConfig) error {
	if cfg.Buffer < 0 {
		return fmt.Errorf("audit: buffer must not be negative, got %d", cfg.Buffer)
	}
	if cfg.URL != "" && cfg.Timeout <= 0 {
		return fmt.Errorf("audit: timeout must be positive, got %s", cfg.Timeout)
	}

	return nil
}

// Subscribe registers one more audit sink.
func (s *Subject) Subscribe(o Observer) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.observers = append(s.observers, o)
}

// Notify publishes an event. It never blocks the caller: once the buffer is full
// the event is dropped so that a slow sink cannot stall request handling.
func (s *Subject) Notify(event model.AuditEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return
	}

	select {
	case s.events <- event:
	default:
		log.Warn().Str("action", event.Action).Msg("audit: event buffer is full, dropping the event")
	}
}

func (s *Subject) run() {
	defer close(s.done)

	for event := range s.events {
		s.dispatch(event)
	}
}

func (s *Subject) dispatch(event model.AuditEvent) {
	for _, o := range s.snapshot() {
		// The request context is gone by now, so delivery gets its own deadline.
		ctx, cancel := s.deliveryContext()
		err := o.Notify(ctx, event)
		cancel()

		if err != nil {
			log.Error().Err(err).Str("observer", o.Name()).Str("action", event.Action).
				Msg("audit: failed to deliver the event")
		}
	}
}

func (s *Subject) deliveryContext() (context.Context, context.CancelFunc) {
	if s.cfg.Timeout <= 0 {
		return context.WithCancel(context.Background())
	}

	return context.WithTimeout(context.Background(), s.cfg.Timeout)
}

func (s *Subject) snapshot() []Observer {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]Observer(nil), s.observers...)
}

// Stop drains the already published events and closes every sink that needs it.
// Notify becomes a no-op once Stop has been called.
func (s *Subject) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		return nil
	}
	s.closed = true
	close(s.events)
	s.mu.Unlock()

	select {
	case <-s.done:
	case <-ctx.Done():
		return ctx.Err()
	}

	return s.closeObservers()
}

func (s *Subject) closeObservers() error {
	for _, o := range s.snapshot() {
		closer, ok := o.(io.Closer)
		if !ok {
			continue
		}

		if err := closer.Close(); err != nil {
			return fmt.Errorf("audit: failed to close the %s sink: %w", o.Name(), err)
		}
	}

	return nil
}
