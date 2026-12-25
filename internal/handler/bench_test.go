package handler_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/handler"
	"github.com/iriscript/url-shortener/internal/repository"
	"github.com/iriscript/url-shortener/internal/router"
)

var (
	sinkInt    int
	sinkString string
)

func silenceLogs(b *testing.B) {
	b.Helper()

	previous := log.Logger
	log.Logger = zerolog.New(io.Discard)
	b.Cleanup(func() { log.Logger = previous })
}

func newBenchRouter(b *testing.B, repo handler.URLRepository) http.Handler {
	b.Helper()

	gin.SetMode(gin.ReleaseMode)

	h, err := handler.NewURLHandler(repo, &mockDeleter{}, &mockAuditor{}, config.HandlerConfig{BaseURL: baseURL})
	if err != nil {
		b.Fatalf("NewURLHandler failed: %v", err)
	}

	return router.NewRouter(
		h,
		handler.NewPingHandler(&mockPinger{pingFunc: func(context.Context) error { return nil }}),
		config.AuthConfig{SecretKey: testSecret},
	)
}

func benchCookie(b *testing.B, userID string) *http.Cookie {
	b.Helper()

	return &http.Cookie{Name: "auth", Value: mustToken(b, userID, testSecret, time.Hour)}
}

func noopRepository() *mockRepository {
	return &mockRepository{
		saveFunc: func(_ context.Context, rec repository.URLRecord) (string, error) { return rec.ID, nil },
		saveBatchFunc: func(_ context.Context, records []repository.URLRecord) ([]repository.URLRecord, error) {
			return records, nil
		},
		getFunc: func(context.Context, string) (string, error) { return "https://example.com/target", nil },
	}
}

func BenchmarkShortenPlain(b *testing.B) {
	silenceLogs(b)

	rout := newBenchRouter(b, noopRepository())
	body := []byte("https://example-shop-01.ru/catalog/electronics/item/42?utm_source=bench")
	cookie := benchCookie(b, "bench-user")

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req.Header.Set("Content-Type", "text/plain")
		req.AddCookie(cookie)

		w := httptest.NewRecorder()
		rout.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkShortenJSON(b *testing.B) {
	silenceLogs(b)

	rout := newBenchRouter(b, noopRepository())
	body := []byte(`{"url":"https://example-shop-01.ru/catalog/electronics/item/42?utm_source=bench"}`)
	cookie := benchCookie(b, "bench-user")

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/api/shorten", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)

		w := httptest.NewRecorder()
		rout.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkShortenJSONGzip(b *testing.B) {
	silenceLogs(b)

	rout := newBenchRouter(b, noopRepository())
	raw := []byte(`{"url":"https://example-shop-01.ru/catalog/electronics/item/42?utm_source=bench"}`)

	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(raw); err != nil {
		b.Fatalf("failed to gzip the request body: %v", err)
	}
	if err := gz.Close(); err != nil {
		b.Fatalf("failed to close the gzip writer: %v", err)
	}
	body := compressed.Bytes()
	cookie := benchCookie(b, "bench-user")

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/api/shorten", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Accept-Encoding", "gzip")
		req.AddCookie(cookie)

		w := httptest.NewRecorder()
		rout.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkShortenBatch(b *testing.B) {
	for _, size := range []int{10, 100} {
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			silenceLogs(b)

			rout := newBenchRouter(b, noopRepository())

			items := make([]map[string]string, 0, size)
			for i := range size {
				items = append(items, map[string]string{
					"correlation_id": fmt.Sprintf("corr-%d", i),
					"original_url":   fmt.Sprintf("https://example-shop-01.ru/catalog/item/%d?utm_source=bench", i),
				})
			}
			body, err := json.Marshal(items)
			if err != nil {
				b.Fatalf("failed to marshal the batch: %v", err)
			}
			cookie := benchCookie(b, "bench-user")

			b.ReportAllocs()
			for b.Loop() {
				req := httptest.NewRequest(http.MethodPost, "/api/shorten/batch", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(cookie)

				w := httptest.NewRecorder()
				rout.ServeHTTP(w, req)
				sinkInt = w.Code
			}
		})
	}
}

func BenchmarkRedirect(b *testing.B) {
	silenceLogs(b)

	repo := repository.NewMemoryRepository()
	id, err := repo.Save(context.Background(), repository.URLRecord{
		ID: "benchid1", OriginalURL: "https://example.com/target", UserID: "bench-user",
	})
	if err != nil {
		b.Fatalf("failed to seed the repository: %v", err)
	}

	rout := newBenchRouter(b, repo)
	cookie := benchCookie(b, "bench-user")

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/"+id, nil)
		req.AddCookie(cookie)

		w := httptest.NewRecorder()
		rout.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkUserURLs(b *testing.B) {
	for _, size := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			silenceLogs(b)

			const userID = "bench-user"

			records := make([]repository.URLRecord, 0, size)
			for i := range size {
				records = append(records, repository.URLRecord{
					ID:          fmt.Sprintf("bench%03d", i),
					OriginalURL: fmt.Sprintf("https://example-shop-01.ru/catalog/item/%d?utm_source=bench", i),
					UserID:      userID,
				})
			}

			repo := &mockRepository{
				getByUserFunc: func(context.Context, string) ([]repository.URLRecord, error) { return records, nil },
			}

			rout := newBenchRouter(b, repo)
			cookie := benchCookie(b, userID)

			b.ReportAllocs()
			for b.Loop() {
				req := httptest.NewRequest(http.MethodGet, "/api/user/urls", nil)
				req.AddCookie(cookie)

				w := httptest.NewRecorder()
				rout.ServeHTTP(w, req)
				sinkInt = w.Code
			}
		})
	}
}

func BenchmarkGenerateID(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkString = handler.GenerateID()
	}
}
