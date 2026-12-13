package model

const (
	ActionShorten = "shorten"
	ActionFollow  = "follow"
)

type AuditEvent struct {
	Timestamp int64  `json:"ts"`
	Action    string `json:"action"`
	UserID    string `json:"user_id,omitempty"`
	URL       string `json:"url"`
}
