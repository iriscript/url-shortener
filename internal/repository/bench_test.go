package repository_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/iriscript/url-shortener/internal/model"
	"github.com/iriscript/url-shortener/internal/repository"
)

var (
	sinkString  string
	sinkRecords []repository.URLRecord
)

const benchUserID = "bench-user"

func benchURL(i int) string {
	return fmt.Sprintf("https://example-shop-01.ru/catalog/electronics/item/%d?utm_source=bench", i)
}

func benchID(i int) string {
	return fmt.Sprintf("bench%07d", i)
}

func seedMemory(b *testing.B, n int) *repository.MemoryRepository {
	b.Helper()

	repo := repository.NewMemoryRepository()
	ctx := context.Background()

	for i := range n {
		_, err := repo.Save(ctx, repository.URLRecord{
			ID:          benchID(i),
			OriginalURL: benchURL(i),
			UserID:      fmt.Sprintf("user-%d", i%8),
		})
		if err != nil {
			b.Fatalf("failed to seed the repository: %v", err)
		}
	}

	return repo
}

func BenchmarkMemorySave(b *testing.B) {
	ctx := context.Background()
	repo := repository.NewMemoryRepository()
	i := 0

	b.ReportAllocs()
	for b.Loop() {
		id, err := repo.Save(ctx, repository.URLRecord{
			ID: benchID(i), OriginalURL: benchURL(i), UserID: benchUserID,
		})
		if err != nil {
			b.Fatalf("Save failed: %v", err)
		}
		sinkString = id
		i++
	}
}

func BenchmarkMemoryGet(b *testing.B) {
	const seeded = 10000

	ctx := context.Background()
	repo := seedMemory(b, seeded)
	i := 0

	b.ReportAllocs()
	for b.Loop() {
		url, err := repo.Get(ctx, benchID(i%seeded))
		if err != nil {
			b.Fatalf("Get failed: %v", err)
		}
		sinkString = url
		i++
	}
}

func BenchmarkMemoryGetParallel(b *testing.B) {
	const seeded = 10000

	ctx := context.Background()
	repo := seedMemory(b, seeded)

	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if _, err := repo.Get(ctx, benchID(i%seeded)); err != nil {
				b.Errorf("Get failed: %v", err)
				return
			}
			i++
		}
	})
}

func BenchmarkMemoryGetByUser(b *testing.B) {
	for _, seeded := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("seeded=%d", seeded), func(b *testing.B) {
			ctx := context.Background()
			repo := seedMemory(b, seeded)

			b.ReportAllocs()
			for b.Loop() {
				records, err := repo.GetByUser(ctx, "user-0")
				if err != nil {
					b.Fatalf("GetByUser failed: %v", err)
				}
				sinkRecords = records
			}
		})
	}
}

func BenchmarkMemorySaveBatch(b *testing.B) {
	const size = 100

	ctx := context.Background()
	repo := repository.NewMemoryRepository()
	batch := make([]repository.URLRecord, size)
	offset := 0

	b.ReportAllocs()
	for b.Loop() {
		for i := range batch {
			n := offset + i
			batch[i] = repository.URLRecord{ID: benchID(n), OriginalURL: benchURL(n), UserID: benchUserID}
		}

		stored, err := repo.SaveBatch(ctx, batch)
		if err != nil {
			b.Fatalf("SaveBatch failed: %v", err)
		}
		sinkRecords = stored
		offset += size
	}
}

func BenchmarkMemoryMarkDeleted(b *testing.B) {
	const size = 100

	const seeded = 100000

	ctx := context.Background()
	repo := seedMemory(b, seeded)
	batch := make([]model.DeleteRecord, size)
	offset := 0

	b.ReportAllocs()
	for b.Loop() {
		for i := range batch {
			n := (offset + i) % seeded
			batch[i] = model.DeleteRecord{ID: benchID(n), UserID: fmt.Sprintf("user-%d", n%8)}
		}

		if err := repo.MarkDeleted(ctx, batch); err != nil {
			b.Fatalf("MarkDeleted failed: %v", err)
		}
		offset += size
	}
}

func BenchmarkFileSave(b *testing.B) {
	ctx := context.Background()

	repo, err := repository.NewFileRepository(filepath.Join(b.TempDir(), "urls.json"))
	if err != nil {
		b.Fatalf("failed to open the file repository: %v", err)
	}
	b.Cleanup(func() {
		if err := repo.Close(); err != nil {
			b.Errorf("failed to close the file repository: %v", err)
		}
	})

	i := 0

	b.ReportAllocs()
	for b.Loop() {
		id, err := repo.Save(ctx, repository.URLRecord{
			ID: benchID(i), OriginalURL: benchURL(i), UserID: benchUserID,
		})
		if err != nil {
			b.Fatalf("Save failed: %v", err)
		}
		sinkString = id
		i++
	}
}

func BenchmarkFileGet(b *testing.B) {
	const seeded = 5000

	ctx := context.Background()

	repo, err := repository.NewFileRepository(filepath.Join(b.TempDir(), "urls.json"))
	if err != nil {
		b.Fatalf("failed to open the file repository: %v", err)
	}
	b.Cleanup(func() {
		if err := repo.Close(); err != nil {
			b.Errorf("failed to close the file repository: %v", err)
		}
	})

	for i := range seeded {
		if _, err := repo.Save(ctx, repository.URLRecord{
			ID: benchID(i), OriginalURL: benchURL(i), UserID: benchUserID,
		}); err != nil {
			b.Fatalf("failed to seed the file repository: %v", err)
		}
	}

	i := 0

	b.ReportAllocs()
	for b.Loop() {
		url, err := repo.Get(ctx, benchID(i%seeded))
		if err != nil {
			b.Fatalf("Get failed: %v", err)
		}
		sinkString = url
		i++
	}
}
