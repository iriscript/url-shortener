package handler_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/handler"
	"github.com/iriscript/url-shortener/internal/repository"
	"github.com/iriscript/url-shortener/internal/router"
)

// The examples run the real router — middleware chain included — against a
// repository stub that hands out fixed short identifiers, so every response
// printed below is reproducible. A real deployment stores the links in
// internal/repository, where the identifiers are random eight-character strings.
const (
	exampleOriginalURL = "https://practicum.yandex.ru/"
	exampleSecondURL   = "https://go.dev/"
)

// exampleIDs are the identifiers the stub repository hands out, in order.
var exampleIDs = []string{"EwHXdJfB", "RTfd56hn", "6qxTVvsy"}

type exampleRepository struct{}

var _ handler.URLRepository = exampleRepository{}

func (exampleRepository) Save(context.Context, repository.URLRecord) (string, error) {
	return exampleIDs[0], nil
}

func (exampleRepository) SaveBatch(_ context.Context, records []repository.URLRecord) ([]repository.URLRecord, error) {
	stored := make([]repository.URLRecord, len(records))
	for i, rec := range records {
		stored[i] = repository.URLRecord{
			ID:          exampleIDs[i%len(exampleIDs)],
			OriginalURL: rec.OriginalURL,
			UserID:      rec.UserID,
		}
	}

	return stored, nil
}

func (exampleRepository) Get(context.Context, string) (string, error) {
	return exampleOriginalURL, nil
}

func (exampleRepository) GetByUser(_ context.Context, userID string) ([]repository.URLRecord, error) {
	return []repository.URLRecord{
		{ID: exampleIDs[0], OriginalURL: exampleOriginalURL, UserID: userID},
		{ID: exampleIDs[1], OriginalURL: exampleSecondURL, UserID: userID},
	}, nil
}

type exampleDeleter struct{}

var _ handler.Deleter = exampleDeleter{}

func (exampleDeleter) Enqueue(string, []string) {}

// newExampleServer starts the whole service — handlers, routes and middleware —
// over the stub repository. The auditor is nil, which is how a service started
// without audit destinations is wired.
func newExampleServer() *httptest.Server {
	h, err := handler.NewURLHandler(
		exampleRepository{},
		exampleDeleter{},
		nil,
		config.HandlerConfig{BaseURL: baseURL},
	)
	if err != nil {
		panic(err)
	}

	rout := router.NewRouter(
		h,
		handler.NewPingHandler(&mockPinger{pingFunc: func(context.Context) error { return nil }}),
		config.AuthConfig{SecretKey: testSecret},
	)

	return httptest.NewServer(rout)
}

// noRedirectClient returns a client that reports a redirect instead of following
// it, so the 307 of GET /{id} can be observed.
func noRedirectClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// POST / takes the original URL as the whole request body and answers with the
// short link as plain text.
func ExampleURLHandler_Shorten() {
	srv := newExampleServer()
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/", "text/plain", strings.NewReader(exampleOriginalURL))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(resp.Header.Get("Content-Type"))
	fmt.Println(string(body))

	// Output:
	// 201
	// text/plain
	// http://localhost:8080/EwHXdJfB
}

// POST /api/shorten takes the URL in a JSON object and answers with the short
// link in another one.
func ExampleURLHandler_ShortenJSON() {
	srv := newExampleServer()
	defer srv.Close()

	request := strings.NewReader(`{"url":"https://practicum.yandex.ru/"}`)

	resp, err := http.Post(srv.URL+"/api/shorten", "application/json", request)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(resp.Header.Get("Content-Type"))
	fmt.Println(string(body))

	// Output:
	// 201
	// application/json; charset=utf-8
	// {"result":"http://localhost:8080/EwHXdJfB"}
}

// A request body sent with Content-Encoding: gzip is decompressed by the
// middleware, and a JSON answer is compressed back when the client advertises
// Accept-Encoding: gzip.
func ExampleURLHandler_ShortenJSON_gzip() {
	srv := newExampleServer()
	defer srv.Close()

	var compressed bytes.Buffer

	gw := gzip.NewWriter(&compressed)
	if _, err := gw.Write([]byte(`{"url":"https://practicum.yandex.ru/"}`)); err != nil {
		fmt.Println(err)
		return
	}
	if err := gw.Close(); err != nil {
		fmt.Println(err)
		return
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/shorten", &compressed)
	if err != nil {
		fmt.Println(err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	// Accept-Encoding was set by hand, so the transport leaves the body
	// compressed and the caller unpacks it.
	gr, err := gzip.NewReader(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer gr.Close()

	body, err := io.ReadAll(gr)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(resp.Header.Get("Content-Encoding"))
	fmt.Println(string(body))

	// Output:
	// 201
	// gzip
	// {"result":"http://localhost:8080/EwHXdJfB"}
}

// POST /api/shorten/batch shortens many URLs at once and echoes every
// correlation_id back, in the order of the request.
func ExampleURLHandler_ShortenBatch() {
	srv := newExampleServer()
	defer srv.Close()

	request := strings.NewReader(`[
		{"correlation_id":"1","original_url":"https://practicum.yandex.ru/"},
		{"correlation_id":"2","original_url":"https://go.dev/"}
	]`)

	resp, err := http.Post(srv.URL+"/api/shorten/batch", "application/json", request)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(string(body))

	// Output:
	// 201
	// [{"correlation_id":"1","short_url":"http://localhost:8080/EwHXdJfB"},{"correlation_id":"2","short_url":"http://localhost:8080/RTfd56hn"}]
}

// GET /{id} answers 307 and puts the original URL into the Location header.
func ExampleURLHandler_Redirect() {
	srv := newExampleServer()
	defer srv.Close()

	resp, err := noRedirectClient().Get(srv.URL + "/EwHXdJfB")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	fmt.Println(resp.StatusCode)
	fmt.Println(resp.Header.Get("Location"))

	// Output:
	// 307
	// https://practicum.yandex.ru/
}

// GET /api/user/urls lists the links of the user behind the auth cookie. A
// client that sends no cookie is given a fresh user, so the request is still
// authorized.
func ExampleURLHandler_UserURLs() {
	srv := newExampleServer()
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/user/urls")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(string(body))

	// Output:
	// 200
	// [{"short_url":"http://localhost:8080/EwHXdJfB","original_url":"https://practicum.yandex.ru/"},{"short_url":"http://localhost:8080/RTfd56hn","original_url":"https://go.dev/"}]
}

// DELETE /api/user/urls takes a bare array of short identifiers and answers 202
// before anything has been deleted.
func ExampleURLHandler_DeleteUserURLs() {
	srv := newExampleServer()
	defer srv.Close()

	req, err := http.NewRequest(
		http.MethodDelete,
		srv.URL+"/api/user/urls",
		strings.NewReader(`["EwHXdJfB","RTfd56hn"]`),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(resp.StatusCode)
	fmt.Println(len(body))

	// Output:
	// 202
	// 0
}

// GET /ping reports whether the database behind the service answers.
func ExamplePingHandler_Ping() {
	srv := newExampleServer()
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/ping")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()

	fmt.Println(resp.StatusCode)

	// Output:
	// 200
}
