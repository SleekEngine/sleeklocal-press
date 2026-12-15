package sites

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

func TestRedactDBRowsCoversUsersOptionsAndMeta(t *testing.T) {
	cols := []string{"user_login", "user_pass", "user_activation_key", "option_name", "option_value", "meta_key", "meta_value"}
	rows := []map[string]any{
		{
			"user_login":          "admin",
			"user_pass":           "$wp$2y$10$abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGH123456789",
			"user_activation_key": "1730000000:$P$B123456789012345678901234567890",
			"option_name":         "stripe_api_key",
			"option_value":        "sk_live_9876543210abcdef",
			"meta_key":            "session_tokens",
			"meta_value":          "a:1:{s:64:\"deadbeef\";a:1:{}}",
		},
		{
			"user_login":          "editor",
			"user_pass":           "",
			"user_activation_key": "",
			"option_name":         "blogname",
			"option_value":        "My WordPress Site",
			"meta_key":            "nickname",
			"meta_value":          "Dev",
		},
	}

	n := RedactDBRows(cols, rows)
	if n < 4 {
		t.Fatalf("expected >= 4 redacted cells, got %d", n)
	}
	if rows[0]["user_pass"] != RedactedMarker {
		t.Fatalf("user_pass not redacted: %v", rows[0]["user_pass"])
	}
	if rows[0]["user_activation_key"] != RedactedMarker {
		t.Fatalf("user_activation_key not redacted: %v", rows[0]["user_activation_key"])
	}
	if rows[0]["option_value"] != RedactedMarker {
		t.Fatalf("stripe_api_key option_value not redacted: %v", rows[0]["option_value"])
	}
	if rows[0]["meta_value"] != RedactedMarker {
		t.Fatalf("session_tokens meta_value not redacted: %v", rows[0]["meta_value"])
	}
	if rows[1]["option_value"] != "My WordPress Site" {
		t.Fatalf("benign blogname should NOT be redacted, got: %v", rows[1]["option_value"])
	}
	if rows[1]["meta_value"] != "Dev" {
		t.Fatalf("benign nickname should NOT be redacted, got: %v", rows[1]["meta_value"])
	}
}

func TestRedactWPCLIAndLogs(t *testing.T) {
	out, changed := RedactWPCLIOutput([]string{"option", "get", "my_stripe_secret_key"}, "sk_test_1234567890abcdef\n")
	if !changed || strings.TrimSpace(out) != RedactedMarker {
		t.Fatalf("expected redacted option get, got changed=%v out=%q", changed, out)
	}

	benign, changed := RedactWPCLIOutput([]string{"option", "get", "blogname"}, "SleekLocal Demo\n")
	if changed || strings.TrimSpace(benign) != "SleekLocal Demo" {
		t.Fatalf("expected benign option untouched, got changed=%v out=%q", changed, benign)
	}

	logOut, logChanged := RedactLogContent("PHP Warning: failed auth Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.secret with api_key=supersecret123")
	if !logChanged || strings.Contains(logOut, "supersecret123") || strings.Contains(logOut, "eyJhbGci") {
		t.Fatalf("expected log secrets redacted, got %q", logOut)
	}

	// wp config list JSON/TSV/table must redact DB_PASSWORD and WP salts.
	cfgJSON := `[{"name":"DB_NAME","value":"sleek_alpha","type":"constant"},{"name":"DB_PASSWORD","value":"32b4f90e1ae46b8500d9","type":"constant"},{"name":"AUTH_SALT","value":"my-super-long-auth-salt-1234","type":"constant"}]`
	outJSON, chJSON := RedactWPCLIOutput([]string{"config", "list", "--format=json"}, cfgJSON)
	if !chJSON || strings.Contains(outJSON, "32b4f90e1ae46b8500d9") || strings.Contains(outJSON, "my-super-long-auth-salt-1234") || !strings.Contains(outJSON, "sleek_alpha") {
		t.Fatalf("config list JSON redaction failed: changed=%v out=%q", chJSON, outJSON)
	}
	cfgTSV := "name\tvalue\ttype\nDB_NAME\tsleek_alpha\tconstant\nDB_PASSWORD\t32b4f90e1ae46b8500d9\tconstant\nNONCE_KEY\tnonce-secret-9999\tconstant\n"
	outTSV, chTSV := RedactWPCLIOutput([]string{"config", "list", "--format=tsv"}, cfgTSV)
	if !chTSV || strings.Contains(outTSV, "32b4f90e1ae46b8500d9") || strings.Contains(outTSV, "nonce-secret-9999") || !strings.Contains(outTSV, "sleek_alpha") {
		t.Fatalf("config list TSV redaction failed: changed=%v out=%q", chTSV, outTSV)
	}
	cfgTable := "+-------------+----------------------+----------+\n| name        | value                | type     |\n+-------------+----------------------+----------+\n| DB_NAME     | sleek_alpha          | constant |\n| DB_PASSWORD | 32b4f90e1ae46b8500d9 | constant |\n+-------------+----------------------+----------+\n"
	outTable, chTable := RedactWPCLIOutput([]string{"config", "list"}, cfgTable)
	if !chTable || strings.Contains(outTable, "32b4f90e1ae46b8500d9") || !strings.Contains(outTable, "sleek_alpha") {
		t.Fatalf("config list table redaction failed: changed=%v out=%q", chTable, outTable)
	}

	// Exact known-secret redaction strips bare unlabelled passwords in logs/stdout.
	bareLog := "Notice: plain echo 32b4f90e1ae46b8500d9 in debug.log"
	redBare, chBare := RedactLogWithKnownSecrets(bareLog, []string{"32b4f90e1ae46b8500d9"})
	if !chBare || strings.Contains(redBare, "32b4f90e1ae46b8500d9") {
		t.Fatalf("expected bare known secret redacted, got changed=%v out=%q", chBare, redBare)
	}

	// MCP blocks eval, eval-file, shell, --exec, --require when allow_ai_secrets=false.
	for _, blocked := range [][]string{
		{"eval", "echo DB_PASSWORD;"},
		{"--allow-root", "eval", "echo 1;"},
		{"eval-file", "dump.php"},
		{"shell"},
		{"option", "get", "blogname", "--exec=echo DB_PASSWORD;"},
		{"--require=evil.php", "core", "version"},
	} {
		if _, isBlocked := IsBlockedMCPWPCLICommand(blocked); !isBlocked {
			t.Fatalf("expected MCP WP-CLI command %v to be blocked", blocked)
		}
	}
	for _, allowed := range [][]string{
		{"plugin", "list", "--format=json"},
		{"option", "get", "blogname"},
		{"post", "list", "--search=eval"},
	} {
		if cmd, isBlocked := IsBlockedMCPWPCLICommand(allowed); isBlocked {
			t.Fatalf("expected benign MCP WP-CLI command %v to be allowed, blocked as %q", allowed, cmd)
		}
	}
}

func TestExportDiagnosticsBundleRedactsSecrets(t *testing.T) {
	tmp := t.TempDir()
	paths := config.NewPaths(tmp)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	// Seed fake site with wp-config.php containing DB_PASSWORD + AUTH_KEY + a debug.log echoing both + stripe key.
	siteDir := filepath.Join(paths.SitesDir, "demo-site")
	pubDir := filepath.Join(siteDir, "public")
	wpContent := filepath.Join(pubDir, "wp-content")
	if err := os.MkdirAll(wpContent, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	fakeDBPass := "SuperSecretLocalDBPass9911!"
	fakeSalt := "UniqueVeryLongWordPressAuthSalt998877665544332211"
	fakeStripe := "sk_" + "live_" + "00112233445566778899aabb"
	wpCfg := "<?php\ndefine('DB_PASSWORD', '" + fakeDBPass + "');\ndefine('AUTH_KEY', '" + fakeSalt + "');\n"
	_ = os.WriteFile(filepath.Join(pubDir, "wp-config.php"), []byte(wpCfg), 0o600)
	_ = os.WriteFile(filepath.Join(wpContent, "debug.log"), []byte("Warning: db fail with "+fakeDBPass+" salt="+fakeSalt+" stripe="+fakeStripe+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(paths.LogsDir, "slpressd.log"), []byte("startup ok Authorization: Bearer secret-token-xyz\n"), 0o600)

	zipOut := filepath.Join(tmp, "diag.zip")
	res, err := ExportDiagnosticsBundle(paths, map[string]any{"ok": true}, zipOut)
	if err != nil {
		t.Fatalf("ExportDiagnosticsBundle: %v", err)
	}
	if res.FilesIncluded < 3 || res.RedactedFiles < 2 {
		t.Fatalf("unexpected bundle stats: %+v", res)
	}

	zr, err := zip.OpenReader(zipOut)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		body := string(raw)
		for _, secret := range []string{fakeDBPass, fakeSalt, fakeStripe, "secret-token-xyz"} {
			if strings.Contains(body, secret) {
				t.Fatalf("secret %q leaked into diagnostics entry %s", secret, f.Name)
			}
		}
	}
}
