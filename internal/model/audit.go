package model

// Actions an [AuditEvent] can report.
const (
	// ActionShorten marks the creation of a single short link, by either
	// POST / or POST /api/shorten. Batch creation is not audited.
	ActionShorten = "shorten"
	// ActionFollow marks a short link that has been followed through
	// GET /{id}.
	ActionFollow = "follow"
)

// AuditEvent is one audited request. The handlers publish events to
// audit.Subject, which fans them out to the configured sinks; the file sink
// writes events in exactly this JSON shape, one per line.
type AuditEvent struct {
	// Timestamp is the Unix time, in seconds, at which the request was handled.
	Timestamp int64 `json:"ts"`
	// Action is what happened: [ActionShorten] or [ActionFollow].
	Action string `json:"action"`
	// UserID is the user behind the request. It is omitted for a request that
	// carries no identified user.
	UserID string `json:"user_id,omitempty"`
	// URL is the original, long URL the action concerned.
	URL string `json:"url"`
}
