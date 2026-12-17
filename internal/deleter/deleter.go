// Package deleter deletes short links in the background.
//
// handler.URLHandler.DeleteUserURLs hands identifiers to [Deleter.Enqueue] and
// answers 202 straight away; the actual storage write happens later. Inside, the
// records of all requests are funnelled into one channel, collected into batches
// of config.DeleterConfig.BatchSize — or flushed early once FlushInterval has
// passed — and written by Workers goroutines, so a client deleting a thousand
// links costs the storage a handful of statements instead of a thousand.
//
// The number of goroutines feeding the channel is capped by MaxWriters, which
// keeps a flood of delete requests from spawning unbounded goroutines.
package deleter

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/model"
)

// Repository is the storage contract the deleter needs. It is satisfied by every
// repository in internal/repository.
type Repository interface {
	// MarkDeleted marks the records deleted, skipping the ones whose stored
	// owner does not match the UserID of the record.
	MarkDeleted(ctx context.Context, records []model.DeleteRecord) error
}

// Deleter batches deletion requests and writes them to a [Repository] from
// background goroutines. Build one with [New] and release it with
// [Deleter.Stop].
type Deleter struct {
	repo    Repository
	cfg     config.DeleterConfig
	tasks   chan model.DeleteRecord
	batches chan []model.DeleteRecord
	slots   chan struct{}
	done    chan struct{}
	wg      sync.WaitGroup
	writers sync.WaitGroup

	mu     sync.Mutex
	closed bool
}

// New builds a deleter over repo and starts its background goroutines. It fails
// if cfg has a negative TaskBuffer or any other field that is not positive. The
// returned deleter must be stopped with [Deleter.Stop], otherwise its goroutines
// and the records still buffered are left behind.
func New(repo Repository, cfg config.DeleterConfig) (*Deleter, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	d := &Deleter{
		repo:    repo,
		cfg:     cfg,
		tasks:   make(chan model.DeleteRecord, cfg.TaskBuffer),
		batches: make(chan []model.DeleteRecord, cfg.Workers),
		slots:   make(chan struct{}, cfg.MaxWriters),
		done:    make(chan struct{}),
	}

	d.wg.Add(cfg.Workers)
	for range cfg.Workers {
		go d.run()
	}

	go d.batch()

	go func() {
		d.wg.Wait()
		close(d.done)
	}()

	return d, nil
}

func validateConfig(cfg config.DeleterConfig) error {
	if cfg.Workers <= 0 {
		return fmt.Errorf("deleter: workers must be positive, got %d", cfg.Workers)
	}
	if cfg.MaxWriters <= 0 {
		return fmt.Errorf("deleter: max writers must be positive, got %d", cfg.MaxWriters)
	}
	if cfg.TaskBuffer < 0 {
		return fmt.Errorf("deleter: task buffer must not be negative, got %d", cfg.TaskBuffer)
	}
	if cfg.BatchSize <= 0 {
		return fmt.Errorf("deleter: batch size must be positive, got %d", cfg.BatchSize)
	}
	if cfg.FlushInterval <= 0 {
		return fmt.Errorf("deleter: flush interval must be positive, got %s", cfg.FlushInterval)
	}
	if cfg.FlushTimeout <= 0 {
		return fmt.Errorf("deleter: flush timeout must be positive, got %s", cfg.FlushTimeout)
	}

	return nil
}

// Enqueue schedules the identifiers for deletion on behalf of userID.
//
// Empty identifiers are dropped, and an all-empty list schedules nothing. The
// call returns before anything has been written, so a short link may still
// resolve for a short while afterwards. Enqueue blocks only while MaxWriters
// writers are already busy, and becomes a no-op once [Deleter.Stop] has been
// called.
func (d *Deleter) Enqueue(userID string, ids []string) {
	records := make([]model.DeleteRecord, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}

		records = append(records, model.DeleteRecord{ID: id, UserID: userID})
	}

	if len(records) == 0 {
		return
	}

	d.slots <- struct{}{}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		<-d.slots

		return
	}
	d.writers.Add(1)
	d.mu.Unlock()

	go d.write(records)
}

func (d *Deleter) write(records []model.DeleteRecord) {
	defer d.writers.Done()
	defer func() { <-d.slots }()

	for _, rec := range records {
		d.tasks <- rec
	}
}

func (d *Deleter) batch() {
	ticker := time.NewTicker(d.cfg.FlushInterval)
	defer ticker.Stop()
	defer close(d.batches)

	buf := make([]model.DeleteRecord, 0, d.cfg.BatchSize)

	for {
		select {
		case rec, ok := <-d.tasks:
			if !ok {
				d.send(buf)
				return
			}

			buf = append(buf, rec)
			if len(buf) >= d.cfg.BatchSize {
				buf = d.send(buf)
			}

		case <-ticker.C:
			buf = d.send(buf)
		}
	}
}

func (d *Deleter) send(buf []model.DeleteRecord) []model.DeleteRecord {
	if len(buf) == 0 {
		return buf
	}

	d.batches <- buf

	return make([]model.DeleteRecord, 0, d.cfg.BatchSize)
}

func (d *Deleter) run() {
	defer d.wg.Done()

	for buf := range d.batches {
		d.flush(buf)
	}
}

func (d *Deleter) flush(buf []model.DeleteRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.FlushTimeout)
	defer cancel()

	if err := d.repo.MarkDeleted(ctx, buf); err != nil {
		log.Error().Err(err).Int("count", len(buf)).Msg("deleter: failed to flush the delete batch")
	}
}

// Stop refuses further work, waits for the records already enqueued to be
// written and shuts the background goroutines down. It returns the error of ctx
// if the shutdown does not finish in time, leaving the remaining records
// unwritten.
func (d *Deleter) Stop(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()

	drained := make(chan struct{})
	go func() {
		d.writers.Wait()
		close(drained)
	}()

	select {
	case <-drained:
	case <-ctx.Done():
		return ctx.Err()
	}

	close(d.tasks)

	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
