//go:build windows

package sites

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripMariaDBSandboxDirective(t *testing.T) {
	in := "/*M!999999\\- enable the sandbox mode */ \r\n-- MariaDB dump 10.19\r\nCREATE TABLE wp_options (id INT);\r\n"
	got := string(StripMariaDBSandboxDirective([]byte(in)))
	if strings.Contains(got, "sandbox mode") {
		t.Fatalf("expected sandbox directive stripped, got:\n%s", got)
	}
	if !strings.HasPrefix(got, "-- MariaDB dump 10.19") {
		t.Fatalf("expected remaining SQL preserved, got:\n%s", got)
	}

	// Non-sandbox SQL must remain untouched.
	plain := "-- MySQL dump 10.13\nCREATE TABLE wp_posts (id INT);\n"
	if gotPlain := string(StripMariaDBSandboxDirective([]byte(plain))); gotPlain != plain {
		t.Fatalf("plain SQL mutated: got %q want %q", gotPlain, plain)
	}

	// Streaming file helper check with UTF-8 BOM.
	tmp := filepath.Join(t.TempDir(), "export.sql")
	bomIn := append([]byte{0xEF, 0xBB, 0xBF}, []byte(in)...)
	if err := os.WriteFile(tmp, bomIn, 0o600); err != nil {
		t.Fatalf("write tmp sql: %v", err)
	}
	if err := stripMariaDBSandboxFile(tmp); err != nil {
		t.Fatalf("stripMariaDBSandboxFile: %v", err)
	}
	after, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if strings.Contains(string(after), "sandbox mode") || !strings.Contains(string(after), "CREATE TABLE wp_options") {
		t.Fatalf("unexpected file content after strip:\n%s", string(after))
	}
}
