package ipc

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWriteJSONAndErrorEnvelope(t *testing.T) {
	var okBuf bytes.Buffer
	if err := WriteJSON(&okBuf, map[string]string{"status": "ready"}); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	var okParsed map[string]any
	if err := json.Unmarshal(okBuf.Bytes(), &okParsed); err != nil {
		t.Fatalf("unmarshal ok JSON: %v", err)
	}
	if okParsed["schema"] != float64(1) || okParsed["ok"] != true {
		t.Fatalf("unexpected ok envelope: %v", okParsed)
	}

	var errBuf bytes.Buffer
	apiErr := NewError(CodePortInUse, "Port 18003 is used by node.exe", "Run `slpress port mysite auto`.", false)
	if err := WriteErrorJSON(&errBuf, apiErr); err != nil {
		t.Fatalf("WriteErrorJSON failed: %v", err)
	}
	var errParsed map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &errParsed); err != nil {
		t.Fatalf("unmarshal error JSON: %v", err)
	}
	if errParsed["schema"] != float64(1) || errParsed["ok"] != false || errParsed["code"] != CodePortInUse || errParsed["retryable"] != false {
		t.Fatalf("unexpected error envelope: %v", errParsed)
	}
}
