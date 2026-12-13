package repository_test

import (
	"context"
	"errors"
	"testing"

	"github.com/iriscript/url-shortener/internal/model"
	"github.com/iriscript/url-shortener/internal/repository"
)

func TestMemoryRepository_MarkDeletedIgnoresUnownedRecords(t *testing.T) {
	ctx := context.Background()
	repo := repository.NewMemoryRepository()

	const id = "unowned1"
	const originalURL = "https://example.com/unowned"

	if _, err := repo.Save(ctx, repository.URLRecord{ID: id, OriginalURL: originalURL}); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	for _, userID := range []string{"", "someone-else"} {
		if err := repo.MarkDeleted(ctx, []model.DeleteRecord{{ID: id, UserID: userID}}); err != nil {
			t.Fatalf("MarkDeleted failed for user %q: %v", userID, err)
		}

		got, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get failed after a delete request from user %q: %v", userID, err)
		}
		if got != originalURL {
			t.Fatalf("unexpected url after a delete request from user %q: got %q, want %q", userID, got, originalURL)
		}
	}
}

func TestMemoryRepository_MarkDeletedHonoursTheOwner(t *testing.T) {
	ctx := context.Background()
	repo := repository.NewMemoryRepository()

	const id = "owned001"
	const userID = "owner-1"

	if _, err := repo.Save(ctx, repository.URLRecord{
		ID: id, OriginalURL: "https://example.com/owned", UserID: userID,
	}); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := repo.MarkDeleted(ctx, []model.DeleteRecord{{ID: id, UserID: userID}}); err != nil {
		t.Fatalf("MarkDeleted failed: %v", err)
	}

	if _, err := repo.Get(ctx, id); !errors.Is(err, repository.ErrDeleted) {
		t.Fatalf("unexpected error after deletion: got %v, want %v", err, repository.ErrDeleted)
	}
}

func TestMemoryRepository_GetDistinguishesMissingFromDeleted(t *testing.T) {
	ctx := context.Background()
	repo := repository.NewMemoryRepository()

	if _, err := repo.Get(ctx, "nosuchid"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("unexpected error for an unknown id: got %v, want %v", err, repository.ErrNotFound)
	}
}
