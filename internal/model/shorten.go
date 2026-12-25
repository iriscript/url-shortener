// Package model holds the data types shared by the HTTP layer, the storage layer
// and the audit sinks of the URL shortener.
//
// The types whose fields carry json tags are the wire format of the API: they
// are decoded from request bodies and encoded into response bodies by the
// handlers in internal/handler, so their tags are part of the public contract of
// the service.
package model

// ShortenRequest is the body of POST /api/shorten.
type ShortenRequest struct {
	// URL is the address to shorten. An empty value is rejected with 400.
	URL string `json:"url"`
}

// ShortenResponse is the body returned by POST /api/shorten, both for a link
// that has just been created (201) and for one that already existed (409).
type ShortenResponse struct {
	// Result is the ready-to-use short link, base URL included.
	Result string `json:"result"`
}

// BatchRequestItem is one entry of the array POST /api/shorten/batch accepts.
type BatchRequestItem struct {
	// CorrelationID is the caller's own key for the entry. The service does not
	// interpret it and only echoes it back in the matching
	// [BatchResponseItem].
	CorrelationID string `json:"correlation_id"`
	// OriginalURL is the address to shorten. An empty value rejects the whole
	// batch with 400.
	OriginalURL string `json:"original_url"`
}

// BatchResponseItem is one entry of the array POST /api/shorten/batch returns.
// The entries come back in the order of the request.
type BatchResponseItem struct {
	// CorrelationID repeats the key from the matching [BatchRequestItem].
	CorrelationID string `json:"correlation_id"`
	// ShortURL is the ready-to-use short link. Entries that carry the same
	// OriginalURL get the same ShortURL.
	ShortURL string `json:"short_url"`
}

// UserURLItem is one entry of the array GET /api/user/urls returns.
type UserURLItem struct {
	// ShortURL is the ready-to-use short link, base URL included.
	ShortURL string `json:"short_url"`
	// OriginalURL is the address the short link resolves to.
	OriginalURL string `json:"original_url"`
}
