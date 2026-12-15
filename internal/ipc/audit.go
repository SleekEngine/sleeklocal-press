package ipc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditEntry is one append-only security/lifecycle record written to <SLPRESS_HOME>\logs\audit.log.
type AuditEntry struct {
	Timestamp string `json:"ts"`
	Event     string `json:"event"`
	CallerPID uint32 `json:"caller_pid"`
	Slug      string `json:"slug,omitempty"`
	Details   string `json:"details,omitempty"`
}

// AuditLogger appends structured JSON lines to <SLPRESS_HOME>\logs\audit.log.
type AuditLogger struct {
	mu   sync.Mutex
	path string
}

// NewAuditLogger constructs an AuditLogger for auditLogPath.
func NewAuditLogger(auditLogPath string) *AuditLogger {
	return &AuditLogger{path: auditLogPath}
}

// Path returns the underlying audit log path.
func (a *AuditLogger) Path() string {
	return a.path
}

// Log appends one audit entry atomically under a mutex.
func (a *AuditLogger) Log(event string, callerPID uint32, slug, details string) error {
	if a == nil || a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return fmt.Errorf("create audit log dir: %w", err)
	}
	entry := AuditEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Event:     event,
		CallerPID: callerPID,
		Slug:      slug,
		Details:   details,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open audit.log: %w", err)
	}
	_, wErr := f.Write(line)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}
