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
	wake      chan struct{}
	done      chan struct{}
	stopOnce  sync.Once
	mu        sync.Mutex
	observers []Observer
	queue     []model.AuditEvent
	closed    bool
	closeErr  error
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
		cfg:  cfg,
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}

	if cfg.Buffer > 0 {
		s.queue = make([]model.AuditEvent, 0, cfg.Buffer)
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

// Notify publishes an event. It never blocks the caller and never drops the
// event: the queue grows past cfg.Buffer when a sink falls behind, so every
// event still reaches every subscribed sink, in publication order.
func (s *Subject) Notify(event model.AuditEvent) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		return
	}
	s.queue = append(s.queue, event)
	backlog := len(s.queue)
	s.mu.Unlock()

	if s.cfg.Buffer > 0 && backlog == s.cfg.Buffer+1 {
		log.Warn().Str("action", event.Action).Int("backlog", backlog).
			Msg("audit: event backlog has outgrown the configured buffer")
	}

	s.signal()
}

func (s *Subject) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Subject) run() {
	var spare []model.AuditEvent

	for {
		batch, closed := s.take(spare)
		for _, event := range batch {
			s.dispatch(event)
		}

		// The batch has been delivered, so its array can serve as the next
		// queue; that keeps the configured capacity instead of reallocating.
		spare = batch[:0]

		if len(batch) > 0 {
			continue
		}
		if closed {
			break
		}

		<-s.wake
	}

	s.closeErr = s.closeObservers()
	close(s.done)
}

func (s *Subject) take(spare []model.AuditEvent) ([]model.AuditEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	batch := s.queue
	s.queue = spare[:0]

	return batch, s.closed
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

// Stop asks the Subject to drain the published events and close every sink that
// needs it, then waits for that to finish. Notify becomes a no-op right away.
//
// Draining and closing belong to the background worker, so an expired ctx only
// stops the waiting, never the release of the sinks: Stop then reports
// ctx.Err(), and a later call — with a context of its own — waits for the same
// shutdown and reports its result. Every caller sees the same close error.
func (s *Subject) Stop(ctx context.Context) error {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		s.signal()
	})

	select {
	case <-s.done:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Subject) closeObservers() error {
	var errs []error

	for _, o := range s.snapshot() {
		closer, ok := o.(io.Closer)
		if !ok {
			continue
		}

		if err := closer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("audit: failed to close the %s sink: %w", o.Name(), err))
		}
	}

	return errors.Join(errs...)
}
