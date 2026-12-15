package ipc

import (
	"encoding/json"
	"fmt"
	"io"
)

// SchemaVersion is the unified JSON contract version for all CLI --json and MCP responses.
const SchemaVersion = 1

// Canonical SleekLocal error codes.
const (
	CodeProtectedSiteBlocked = "PROTECTED_SITE_BLOCKED"
	CodeSiteBusy             = "SITE_BUSY"
	CodeSiteNotFound         = "SITE_NOT_FOUND"
	CodeInvalidSlug          = "INVALID_SLUG"
	CodePortInUse            = "PORT_IN_USE"
	CodeRuntimeMissing       = "RUNTIME_MISSING"
	CodeOffline              = "OFFLINE"
	CodeDaemonUnreachable    = "DAEMON_UNREACHABLE"
	CodeSandboxBlocked       = "SANDBOX_BLOCKED"
	CodeTimeout              = "TIMEOUT"
	CodeJobRunning           = "JOB_RUNNING"
	CodeHumanConfirmRequired = "HUMAN_CONFIRM_REQUIRED"

	// Additional structured operational error codes.
	CodeInitRequired     = "INIT_REQUIRED"
	CodeInvalidArgument  = "INVALID_ARGUMENT"
	CodeChecksumMismatch = "CHECKSUM_MISMATCH"
	CodeSignatureInvalid = "SIGNATURE_INVALID"
	CodeInternalError    = "INTERNAL_ERROR"
)

// APIError is the unified error envelope returned by all CLI --json commands and MCP tools.
type APIError struct {
	Schema    int    `json:"schema"`
	OK        bool   `json:"ok"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
	Retryable bool   `json:"retryable"`
}

// Error implements the standard error interface.
func (e *APIError) Error() string {
	if e.Hint != "" {
		return fmt.Sprintf("[%s] %s (hint: %s)", e.Code, e.Message, e.Hint)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

// NewError creates a canonical schema-1 APIError.
func NewError(code, message, hint string, retryable bool) *APIError {
	return &APIError{
		Schema:    SchemaVersion,
		OK:        false,
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: retryable,
	}
}

// Response is the unified schema-1 JSON success envelope.
type Response struct {
	Schema int `json:"schema"`
	OK     bool `json:"ok"`
	Data   any `json:"data,omitempty"`
}

// WriteJSON encodes a schema-1 success envelope to w.
func WriteJSON(w io.Writer, data any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(Response{
		Schema: SchemaVersion,
		OK:     true,
		Data:   data,
	})
}

// WriteErrorJSON encodes a schema-1 error envelope to w.
func WriteErrorJSON(w io.Writer, apiErr *APIError) error {
	if apiErr == nil {
		apiErr = NewError(CodeInternalError, "unknown error", "Run `slpress doctor` to inspect installation state.", false)
	}
	apiErr.Schema = SchemaVersion
	apiErr.OK = false
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(apiErr)
}

// AsAPIError extracts an *APIError or wraps an arbitrary error as INTERNAL_ERROR.
func AsAPIError(err error) *APIError {
	if err == nil {
		return nil
	}
	if apiErr, ok := err.(*APIError); ok {
		apiErr.Schema = SchemaVersion
		apiErr.OK = false
		return apiErr
	}
	return NewError(CodeInternalError, err.Error(), "Run `slpress doctor` to diagnose the workspace.", false)
}
