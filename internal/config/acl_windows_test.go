//go:build windows

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProtectHomeACLH1(t *testing.T) {
	home := filepath.Join(t.TempDir(), "sleek-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := ProtectHomeACL(home); err != nil {
		t.Fatalf("ProtectHomeACL: %v", err)
	}

	sd, err := windows.GetNamedSecurityInfo(home, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	sddl := sd.String()
	if !strings.Contains(sddl, "D:P") {
		t.Fatalf("expected protected DACL (D:P), got SDDL: %s", sddl)
	}
	if strings.Contains(sddl, ";AU)") || strings.Contains(sddl, ";WD)") || strings.Contains(sddl, ";BU)") {
		t.Fatalf("expected Authenticated Users / Everyone / Users stripped from DACL, got SDDL: %s", sddl)
	}
	if !strings.Contains(sddl, ";;;SY)") || !strings.Contains(sddl, ";;;BA)") {
		t.Fatalf("expected SYSTEM and Administrators ACEs in DACL, got SDDL: %s", sddl)
	}

	// Verify current user can still write and read files inside protected home.
	testFile := filepath.Join(home, "probe.txt")
	if err := os.WriteFile(testFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write inside protected home failed: %v", err)
	}
}
