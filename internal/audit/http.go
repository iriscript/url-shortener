package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/iriscript/url-shortener/internal/model"
)

// HTTPObserver posts every event to a remote audit server.
type HTTPObserver struct {
	url    string
	client *http.Client
}

var _ Observer = (*HTTPObserver)(nil)

func NewHTTPObserver(url string, timeout time.Duration) *HTTPObserver {
	return &HTTPObserver{url: url, client: &http.Client{Timeout: timeout}}
}

func (o *HTTPObserver) Name() string {
	return "http"
}

func (o *HTTPObserver) Notify(ctx context.Context, event model.AuditEvent) error {
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("audit: failed to marshal the event: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("audit: failed to build the audit request: %w", err)
	}
	req.Header.Set("Content-Type", contentTypeJSON)

	resp, err := o.client.Do(req)
	if err != nil {
		return fmt.Errorf("audit: failed to send the event: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("%w: %s", ErrRemoteRejected, resp.Status)
	}

	return nil
}
