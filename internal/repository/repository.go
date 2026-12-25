// Package repository stores the short links of the service.
//
// Three interchangeable implementations share one contract —
// Save, SaveBatch, Get, GetByUser and MarkDeleted: [MemoryRepository] keeps
// everything in process memory, [FileRepository] additionally appends every
// record to a JSON-lines file, and [PostgresRepository] delegates to PostgreSQL.
// cmd/shortener picks one at start-up: PostgreSQL when a DSN is configured, the
// file store when a path is configured, the in-memory store otherwise.
//
// Deletion is soft: a deleted record stays in the store and is reported with
// [ErrDeleted] instead of being removed, so a short identifier is never handed
// out twice.
package repository

import (
	"context"
	"errors"
	"sync"

	"github.com/iriscript/url-shortener/internal/model"
)

// Errors the repositories report. Callers are expected to match them with
// errors.Is, because each implementation wraps its own driver errors.
var (
	// ErrIDConflict means the generated short identifier is already taken.
	// The caller is expected to generate a new one and retry.
	ErrIDConflict = errors.New("id already exists")
	// ErrURLConflict means the original URL has been shortened before. Save
	// returns it together with the identifier of the existing record, which is
	// what lets the handlers answer 409 with a usable short link.
	ErrURLConflict = errors.New("original url already exists")
	// ErrClosed means the repository has already been closed and no longer
	// accepts writes. Only [FileRepository] can report it.
	ErrClosed = errors.New("repository is closed")
	// ErrNotFound means no record is stored under the requested identifier.
	ErrNotFound = errors.New("short url not found")
	// ErrDeleted means the record exists but has been deleted by its owner.
	ErrDeleted = errors.New("short url deleted")
)

// URLRecord is one stored short link.
type URLRecord struct {
	// ID is the short identifier, without the base URL.
	ID string
	// OriginalURL is the address the short link resolves to.
	OriginalURL string
	// UserID is the user who created the link. It is empty for a record saved
	// without an identified user.
	UserID string
}

const noUser int32 = -1

type urlEntry struct {
	originalURL string
	user        int32
	deleted     bool
}

// MemoryRepository keeps every short link in process memory. It is safe for
// concurrent use and loses its contents when the process exits. Build one with
// [NewMemoryRepository].
type MemoryRepository struct {
	mu     sync.Mutex
	byID   map[string]urlEntry
	byURL  map[string]string
	byUser map[string][]string

	users     []string
	userIndex map[string]int32
}

// NewMemoryRepository builds an empty in-memory repository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		byID:      make(map[string]urlEntry),
		byURL:     make(map[string]string),
		byUser:    make(map[string][]string),
		userIndex: make(map[string]int32),
	}
}

func (r *MemoryRepository) internUser(userID string) int32 {
	if idx, ok := r.userIndex[userID]; ok {
		return idx
	}

	idx := int32(len(r.users))
	r.users = append(r.users, userID)
	r.userIndex[userID] = idx

	return idx
}

// Save stores rec and returns the identifier it is stored under.
//
// It returns the identifier of the existing record together with
// [ErrURLConflict] when rec.OriginalURL has been shortened before, and
// [ErrIDConflict] when rec.ID is taken.
func (r *MemoryRepository) Save(_ context.Context, rec URLRecord) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if existingID, exists := r.byURL[rec.OriginalURL]; exists {
		return existingID, ErrURLConflict
	}
	if _, exists := r.byID[rec.ID]; exists {
		return "", ErrIDConflict
	}

	r.store(rec)

	return rec.ID, nil
}

// SaveBatch stores records and returns them, in the same order, with the
// identifiers they are stored under; a record whose original URL is already
// known keeps the existing identifier instead of the one passed in.
//
// The batch is all-or-nothing: a collision on any identifier, whether with a
// stored record or within records itself, stores none of them and reports
// [ErrIDConflict].
func (r *MemoryRepository) SaveBatch(_ context.Context, records []URLRecord) ([]URLRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	stored := make([]URLRecord, len(records))
	seen := make(map[string]struct{}, len(records))

	for i, rec := range records {
		if existingID, exists := r.byURL[rec.OriginalURL]; exists {
			stored[i] = URLRecord{ID: existingID, OriginalURL: rec.OriginalURL, UserID: rec.UserID}
			continue
		}
		if _, exists := r.byID[rec.ID]; exists {
			return nil, ErrIDConflict
		}
		if _, duplicate := seen[rec.ID]; duplicate {
			return nil, ErrIDConflict
		}

		seen[rec.ID] = struct{}{}
		stored[i] = rec
	}

	for _, rec := range stored {
		if _, alreadyStored := r.byID[rec.ID]; alreadyStored {
			continue
		}

		r.store(rec)
	}

	return stored, nil
}

// Get returns the original URL stored under id. It reports [ErrNotFound] for an
// unknown identifier and [ErrDeleted] for a deleted one.
func (r *MemoryRepository) Get(_ context.Context, id string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.byID[id]
	if !ok {
		return "", ErrNotFound
	}
	if entry.deleted {
		return "", ErrDeleted
	}

	return entry.originalURL, nil
}

// GetByUser returns every record created by userID, deleted ones excluded. A
// user with no records yields an empty slice and no error.
func (r *MemoryRepository) GetByUser(_ context.Context, userID string) ([]URLRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	ids := r.byUser[userID]
	records := make([]URLRecord, 0, len(ids))
	for _, id := range ids {
		entry, ok := r.byID[id]
		if !ok || entry.deleted {
			continue
		}

		records = append(records, URLRecord{ID: id, OriginalURL: entry.originalURL, UserID: userID})
	}

	return records, nil
}

// MarkDeleted marks the given records deleted. A record is only touched when
// its stored owner matches the UserID of the request; unknown identifiers and
// identifiers owned by somebody else are skipped silently, so a caller cannot
// probe for links of other users.
//
// Deleting a link also releases its original URL, which may therefore be
// shortened again under a new identifier.
func (r *MemoryRepository) MarkDeleted(_ context.Context, records []model.DeleteRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, rec := range records {
		entry, ok := r.byID[rec.ID]
		if !ok {
			continue
		}
		if entry.user == noUser || r.users[entry.user] != rec.UserID {
			continue
		}
		if entry.deleted {
			continue
		}

		entry.deleted = true
		r.byID[rec.ID] = entry

		if r.byURL[entry.originalURL] == rec.ID {
			delete(r.byURL, entry.originalURL)
		}
	}

	return nil
}

// store indexes a record that is known to be absent. The caller must hold the mutex.
func (r *MemoryRepository) store(rec URLRecord) {
	entry := urlEntry{originalURL: rec.OriginalURL, user: noUser}

	if rec.UserID != "" {
		entry.user = r.internUser(rec.UserID)
		r.byUser[rec.UserID] = append(r.byUser[rec.UserID], rec.ID)
	}

	r.byID[rec.ID] = entry
	r.byURL[rec.OriginalURL] = rec.ID
}
