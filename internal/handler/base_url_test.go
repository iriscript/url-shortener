package handler_test

import (
	"strings"
	"testing"

	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/handler"
)

func TestShortLinkPrefix_Accepts(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{name: "bare host", baseURL: "http://localhost:8080", want: "http://localhost:8080/"},
		{name: "trailing slash", baseURL: "http://localhost:8080/", want: "http://localhost:8080/"},
		{name: "repeated trailing slashes", baseURL: "http://localhost:8080///", want: "http://localhost:8080/"},
		{name: "surrounding spaces", baseURL: "  http://localhost:8080  ", want: "http://localhost:8080/"},
		{name: "path", baseURL: "https://example.com/s", want: "https://example.com/s/"},
		{name: "path with trailing slash", baseURL: "https://example.com/s/", want: "https://example.com/s/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := handler.ShortLinkPrefix(tt.baseURL)
			if err != nil {
				t.Fatalf("ShortLinkPrefix(%q) failed: %v", tt.baseURL, err)
			}
			if got != tt.want {
				t.Errorf("ShortLinkPrefix(%q) = %q, want %q", tt.baseURL, got, tt.want)
			}
		})
	}
}

func TestShortLinkPrefix_Rejects(t *testing.T) {
	tests := []struct {
		name     string
		baseURL  string
		wantHint string
	}{
		{name: "query", baseURL: "https://example.com/s?src=test", wantHint: "query"},
		{name: "empty query", baseURL: "https://example.com/s?", wantHint: "query"},
		{name: "fragment", baseURL: "https://example.com/s#frag", wantHint: "fragment"},
		{name: "no scheme", baseURL: "example.com/s", wantHint: "scheme and a host"},
		{name: "no host", baseURL: "http:///s", wantHint: "scheme and a host"},
		{name: "opaque", baseURL: "localhost:8080", wantHint: "opaque"},
		{name: "empty", baseURL: "", wantHint: "scheme and a host"},
		{name: "unparsable", baseURL: "://bad", wantHint: "invalid base URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := handler.ShortLinkPrefix(tt.baseURL)
			if err == nil {
				t.Fatalf("ShortLinkPrefix(%q) = %q, want an error", tt.baseURL, got)
			}
			if !strings.Contains(err.Error(), tt.wantHint) {
				t.Errorf("ShortLinkPrefix(%q) error = %q, want it to mention %q", tt.baseURL, err, tt.wantHint)
			}
		})
	}
}

func TestNewURLHandler_RejectsABaseURLWithAQuery(t *testing.T) {
	h, err := handler.NewURLHandler(
		&mockRepository{},
		&mockDeleter{},
		&mockAuditor{},
		config.HandlerConfig{BaseURL: "https://example.com/s?src=test"},
	)
	if err == nil {
		t.Fatal("NewURLHandler accepted a base URL carrying a query")
	}
	if h != nil {
		t.Error("NewURLHandler returned a handler alongside the error")
	}
}
