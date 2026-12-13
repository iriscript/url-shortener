package middleware_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/iriscript/url-shortener/internal/router/middleware"
)

func TestGzipMiddleware_ConcurrentResponsesAreNotCorrupted(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.GzipMiddleware())
	engine.GET("/payload/:size", func(c *gin.Context) {
		size := len(c.Param("size"))
		body := strings.Repeat(c.Param("size"), 200*size)
		c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(body))
	})

	const workers = 24
	const perWorker = 40

	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)

		go func(worker int) {
			defer wg.Done()

			token := fmt.Sprintf("%d", worker%10)
			want := strings.Repeat(token, 200*len(token))

			for range perWorker {
				req := httptest.NewRequest(http.MethodGet, "/payload/"+token, nil)
				req.Header.Set("Accept-Encoding", "gzip")

				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)

				if rec.Code != http.StatusOK {
					t.Errorf("unexpected status: got %d, want %d", rec.Code, http.StatusOK)
					return
				}
				if encoding := rec.Header().Get("Content-Encoding"); encoding != "gzip" {
					t.Errorf("unexpected Content-Encoding: got %q, want %q", encoding, "gzip")
					return
				}

				gr, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Errorf("failed to open the gzip reader: %v", err)
					return
				}

				got, err := io.ReadAll(gr)
				if err != nil {
					t.Errorf("failed to decompress the response: %v", err)
					return
				}
				if err := gr.Close(); err != nil {
					t.Errorf("failed to close the gzip reader: %v", err)
					return
				}

				if string(got) != want {
					t.Errorf("corrupted body: got %d bytes, want %d bytes", len(got), len(want))
					return
				}
			}
		}(w)
	}

	wg.Wait()
}

func TestGzipMiddleware_ConcurrentRequestsAreNotCorrupted(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.GzipMiddleware())
	engine.POST("/echo", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		c.Data(http.StatusOK, "text/plain", body)
	})

	const workers = 24
	const perWorker = 40

	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)

		go func(worker int) {
			defer wg.Done()

			want := strings.Repeat(fmt.Sprintf("payload-%02d;", worker), 50)

			var compressed bytes.Buffer
			gz := gzip.NewWriter(&compressed)
			if _, err := gz.Write([]byte(want)); err != nil {
				t.Errorf("failed to gzip the request body: %v", err)
				return
			}
			if err := gz.Close(); err != nil {
				t.Errorf("failed to close the gzip writer: %v", err)
				return
			}
			body := compressed.Bytes()

			for range perWorker {
				req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(body))
				req.Header.Set("Content-Encoding", "gzip")
				req.Header.Set("Content-Type", "text/plain")

				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)

				if rec.Code != http.StatusOK {
					t.Errorf("unexpected status: got %d, want %d", rec.Code, http.StatusOK)
					return
				}
				if got := rec.Body.String(); got != want {
					t.Errorf("corrupted decompressed body: got %q, want %q", got, want)
					return
				}
			}
		}(w)
	}

	wg.Wait()
}

func TestGzipMiddleware_RejectedBodyDoesNotPoisonThePool(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.GzipMiddleware())
	engine.POST("/echo", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		c.Data(http.StatusOK, "text/plain", body)
	})

	const want = "a valid compressed payload"

	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write([]byte(want)); err != nil {
		t.Fatalf("failed to gzip the request body: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("failed to close the gzip writer: %v", err)
	}
	valid := compressed.Bytes()

	for i := range 50 {
		if i%2 == 0 {
			req := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader("not gzip at all"))
			req.Header.Set("Content-Encoding", "gzip")

			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected a malformed body to be rejected: got %d, want %d", rec.Code, http.StatusBadRequest)
			}

			continue
		}

		req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(valid))
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Content-Type", "text/plain")

		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status: got %d, want %d", rec.Code, http.StatusOK)
		}
		if got := rec.Body.String(); got != want {
			t.Fatalf("unexpected body: got %q, want %q", got, want)
		}
	}
}
