package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/iriscript/url-shortener/internal/model"
)

const (
	auditDirPerm  = 0o755
	auditFilePerm = 0o600
)

// FileObserver appends every event as its own JSON line to the end of a file.
type FileObserver struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	encoder *json.Encoder
}

var _ Observer = (*FileObserver)(nil)

func NewFileObserver(path string) (*FileObserver, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, auditDirPerm); err != nil {
			return nil, fmt.Errorf("audit: failed to create the audit directory: %w", err)
		}
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, auditFilePerm)
	if err != nil {
		return nil, fmt.Errorf("audit: failed to open the audit file: %w", err)
	}

	return &FileObserver{path: path, file: file, encoder: json.NewEncoder(file)}, nil
}

func (o *FileObserver) Name() string {
	return "file"
}

func (o *FileObserver) Notify(_ context.Context, event model.AuditEvent) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.file == nil {
		return ErrClosed
	}

	// Encode writes a trailing newline, so every event lands on its own line.
	if err := o.encoder.Encode(event); err != nil {
		return fmt.Errorf("audit: failed to write the event: %w", err)
	}

	return nil
}

func (o *FileObserver) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.file == nil {
		return nil
	}

	err := o.file.Close()
	o.file = nil
	o.encoder = nil

	if err != nil {
		return fmt.Errorf("audit: failed to close the audit file: %w", err)
	}

	return nil
}
