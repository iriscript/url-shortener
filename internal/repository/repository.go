package repository

import (
	"context"
	"errors"
	"sync"

	"github.com/iriscript/url-shortener/internal/model"
)

var (
	ErrIDConflict  = errors.New("id already exists")
	ErrURLConflict = errors.New("original url already exists")
	ErrClosed      = errors.New("repository is closed")
	ErrNotFound    = errors.New("short url not found")
	ErrDeleted     = errors.New("short url deleted")
)

type URLRecord struct {
	ID          string
	OriginalURL string
	UserID      string
}

const noUser int32 = -1

type urlEntry struct {
	originalURL string
	user        int32
	deleted     bool
}

type MemoryRepository struct {
	mu     sync.Mutex
	byID   map[string]urlEntry
	byURL  map[string]string
	byUser map[string][]string

	users     []string
	userIndex map[string]int32
}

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
