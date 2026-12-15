//go:build windows

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/tray"
)

func TestIsProtectedReadOnlyWPCLIC4(t *testing.T) {
	allowed := [][]string{
		{"core", "version"},
		{"option", "get", "blogname"},
		{"option", "get", "blogname", "--format=json"},
		{"post", "list", "--status", "publish", "--fields", "ID,post_title", "--format", "json"},
		{"post", "list", "--status=publish", "--count"},
		{"user", "list", "--field=user_login"},
		{"plugin", "list", "--format=json"},
		{"--version"},
		{"--info"},
	}
	for _, args := range allowed {
		if !isProtectedReadOnlyWPCLI(args) {
			t.Errorf("expected read-only command %v to be ALLOWED", args)
		}
	}

	blocked := [][]string{
		{"option", "get", "blogname", "--exec=system('calc');"},
		{"option", "get", "blogname", "--exec", "echo 1;"},
		{"option", "get", "blogname", "--require=evil.php"},
		{"option", "get", "blogname", "--require", "C:\\evil.php"},
		{"core", "version", "--path=C:\\other"},
		{"core", "version", "--ssh=user@host"},
		{"core", "version", "--http=http://evil"},
		{"core", "version", "--url=https://evil.test"},
		{"core", "version", "--user=admin"},
		{"core", "version", "--skip-plugins=good"},
		{"core", "version", "--skip-themes"},
		{"core", "version", "--allow-root"},
		{"option", "update", "blogname", "hacked"},
		{"eval", "echo 1;"},
		{"db", "query", "DROP TABLE wp_posts"},
		{"post", "list", "--format"}, // missing value
		{"post", "list", "--format", "--exec=bad"},
		{},
	}
	for _, args := range blocked {
		if isProtectedReadOnlyWPCLI(args) {
			t.Errorf("expected dangerous/mutating command %v to be BLOCKED", args)
		}
	}
}

func TestIsExpectedSiblingExeH2(t *testing.T) {
	self := `C:\Users\Alice\AppData\Local\Programs\SleekLocal\slpressd.exe`
	if !isExpectedSiblingExe(self, `C:\Users\Alice\AppData\Local\Programs\SleekLocal\slpress-desktop.exe`, "slpress-desktop.exe") {
		t.Fatalf("expected exact sibling slpress-desktop.exe to pass")
	}
	if !isExpectedSiblingExe(self, `c:\users\alice\appdata\local\programs\sleeklocal\SLPRESS-DESKTOP.EXE`, "slpress-desktop.exe") {
		t.Fatalf("expected case-insensitive sibling path to pass on Windows")
	}
	// Spoofed binary with matching basename in another directory MUST be rejected!
	if isExpectedSiblingExe(self, `C:\Temp\evil\slpress-desktop.exe`, "slpress-desktop.exe") {
		t.Fatalf("expected spoofed slpress-desktop.exe outside slpressd folder to be REJECTED")
	}
	if isExpectedSiblingExe(self, `C:\Users\Alice\AppData\Local\Programs\SleekLocal\evil.exe`, "slpress-desktop.exe") {
		t.Fatalf("expected unrelated exe in same folder to be REJECTED")
	}
}

func TestProtectChallengeOutOfBandDoesNotLeakOverIPCH2(t *testing.T) {
	var capturedCode string
	tray.SetProtectChallengeTestHook(func(slug, code, expiresAt string) {
		capturedCode = code
	})
	defer tray.SetProtectChallengeTestHook(nil)

	delivery := tray.ShowProtectChallengeOutOfBand("prod-site", "AB12CD", "2026-12-13T12:00:00Z")
	if delivery != "test_hook" || capturedCode != "AB12CD" {
		t.Fatalf("expected test hook delivery with code AB12CD, got delivery=%q code=%q", delivery, capturedCode)
	}

	res := ipc.SiteProtectChallengeResult{
		Slug:      "prod-site",
		ExpiresAt: "2026-12-13T12:00:00Z",
		Delivery:  delivery,
		Message:   "Read code from Windows dialog.",
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal SiteProtectChallengeResult: %v", err)
	}
	if strings.Contains(string(raw), "challenge_code") || strings.Contains(string(raw), "AB12CD") {
		t.Fatalf("SiteProtectChallengeResult MUST NEVER expose challenge code over IPC: %s", string(raw))
	}
}
