package middleware_test

import (
	"bytes"
	"compress/gzip"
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

	"github.com/iriscript/url-shortener/internal/auth"
	"github.com/iriscript/url-shortener/internal/router/middleware"
)

var sinkInt int

const benchSecret = "bench-secret"

func silenceLogs(b *testing.B) {
	b.Helper()

	previous := log.Logger
	log.Logger = zerolog.New(io.Discard)
	b.Cleanup(func() { log.Logger = previous })
}

func benchJSONPayload(b *testing.B, items int) []byte {
	b.Helper()

	type entry struct {
		ShortURL    string `json:"short_url"`
		OriginalURL string `json:"original_url"`
	}

	list := make([]entry, 0, items)
	for i := range items {
		list = append(list, entry{
			ShortURL:    fmt.Sprintf("http://localhost:8080/bench%03d", i),
			OriginalURL: fmt.Sprintf("https://example-shop-01.ru/catalog/electronics/item/%d?utm_source=bench", i),
		})
	}

	payload, err := json.Marshal(list)
	if err != nil {
		b.Fatalf("failed to marshal the payload: %v", err)
	}

	return payload
}

func newGzipEngine(payload []byte) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.GzipMiddleware())
	engine.POST("/echo", func(c *gin.Context) {
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
	})

	return engine
}

func BenchmarkGzipResponse(b *testing.B) {
	silenceLogs(b)

	payload := benchJSONPayload(b, 40)
	engine := newGzipEngine(payload)

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/echo", nil)
		req.Header.Set("Accept-Encoding", "gzip")

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkGzipPassthrough(b *testing.B) {
	silenceLogs(b)

	payload := benchJSONPayload(b, 40)
	engine := newGzipEngine(payload)

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/echo", nil)
		req.Header.Set("Accept-Encoding", "identity")

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkGzipRequest(b *testing.B) {
	silenceLogs(b)

	payload := benchJSONPayload(b, 40)
	engine := newGzipEngine(payload)

	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(payload); err != nil {
		b.Fatalf("failed to gzip the request body: %v", err)
	}
	if err := gz.Close(); err != nil {
		b.Fatalf("failed to close the gzip writer: %v", err)
	}
	body := compressed.Bytes()

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(body))
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Accept-Encoding", "identity")

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func newAuthEngine() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.AuthMiddleware(benchSecret))
	engine.GET("/whoami", func(c *gin.Context) {
		userID, authenticated := middleware.UserID(c)
		if !authenticated {
			c.Status(http.StatusUnauthorized)
			return
		}

		c.String(http.StatusOK, userID)
	})

	return engine
}

func BenchmarkAuthReusesCookie(b *testing.B) {
	silenceLogs(b)

	engine := newAuthEngine()

	token, err := auth.NewToken("bench-user", []byte(benchSecret), time.Hour)
	if err != nil {
		b.Fatalf("failed to mint a token: %v", err)
	}
	cookie := &http.Cookie{Name: "auth", Value: token}

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
		req.AddCookie(cookie)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkAuthIssuesCookie(b *testing.B) {
	silenceLogs(b)

	engine := newAuthEngine()

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}

func BenchmarkLogMiddleware(b *testing.B) {
	silenceLogs(b)

	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	engine.Use(middleware.LogMiddleware())
	engine.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })

	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		sinkInt = w.Code
	}
}
