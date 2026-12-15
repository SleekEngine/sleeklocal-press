package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
)

func TestDualKeyRuntimesUpdateAndSelfUpdateSwap(t *testing.T) {
	currKP, err := runtimes.GenerateMinisignKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	spareKP, err := runtimes.GenerateMinisignKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	rogueKP, err := runtimes.GenerateMinisignKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	pubKeys := []string{
		runtimes.FormatMinisignPublicKey(currKP.KeyID, currKP.PublicKey),
		runtimes.FormatMinisignPublicKey(spareKP.KeyID, spareKP.PublicKey),
	}

	manifestJSON := []byte(`{"schema_version":1,"updated_at":"2026-12-13T00:00:00Z","entries":[{"id":"caddy","kind":"caddy","branch":"2","version":"2.11.9","default":true,"status":"stable","url":"https://example.invalid/caddy.zip","archive_url":"https://example.invalid/caddy.zip","sha256":"ad93112d335ee687100c4c9f11bced16ca590377976b7fe7883882b9e797e472","archive_type":"zip","trim_profile":"caddy"}]}`)
	sigCurrent, err := runtimes.SignMinisign(manifestJSON, currKP, "current", "key:current")
	if err != nil {
		t.Fatal(err)
	}
	sigSpare, err := runtimes.SignMinisign(manifestJSON, spareKP, "spare", "key:spare")
	if err != nil {
		t.Fatal(err)
	}
	sigRogue, err := runtimes.SignMinisign(manifestJSON, rogueKP, "rogue", "key:rogue")
	if err != nil {
		t.Fatal(err)
	}

	newSleekBytes := []byte("NEW-SLEEK-BINARY-V2")
	newSleekdBytes := []byte("NEW-slpressd-BINARY-V2")
	sumSleek := sha256.Sum256(newSleekBytes)
	sumSleekd := sha256.Sum256(newSleekdBytes)
	checksumsTxt := []byte(fmt.Sprintf("%s  slpress.exe\n%s  slpressd.exe\n",
		hex.EncodeToString(sumSleek[:]),
		hex.EncodeToString(sumSleekd[:]),
	))
	csSigCurr, err := runtimes.SignMinisign(checksumsTxt, currKP, "cs-curr", "release:v2-curr")
	if err != nil {
		t.Fatal(err)
	}
	csSigSpare, err := runtimes.SignMinisign(checksumsTxt, spareKP, "cs-spare", "release:v2-spare")
	if err != nil {
		t.Fatal(err)
	}

	activeManifestSig := sigCurrent
	activeChecksumsSig := csSigCurr

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runtimes.json":
			_, _ = w.Write(manifestJSON)
		case "/runtimes.json.minisig":
			_, _ = w.Write(activeManifestSig)
		case "/checksums.txt":
			_, _ = w.Write(checksumsTxt)
		case "/checksums.txt.minisig":
			_, _ = w.Write(activeChecksumsSig)
		case "/slpress.exe":
			_, _ = w.Write(newSleekBytes)
		case "/slpressd.exe":
			_, _ = w.Write(newSleekdBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	paths := config.NewPaths(home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	// 1. Update runtimes.json signed with Key 1 (current).
	res1, err := UpdateRuntimesManifest(context.Background(), paths, srv.URL+"/runtimes.json", pubKeys, srv.Client())
	if err != nil {
		t.Fatalf("runtimes update (current key) failed: %v", err)
	}
	if res1.VerifiedKeyIndex != 1 || res1.VerifiedKeyLabel != "current" {
		t.Fatalf("expected key #1 (current), got %+v", res1)
	}

	// 2. Update runtimes.json signed with Key 2 (spare).
	activeManifestSig = sigSpare
	res2, err := UpdateRuntimesManifest(context.Background(), paths, srv.URL+"/runtimes.json", pubKeys, srv.Client())
	if err != nil {
		t.Fatalf("runtimes update (spare key) failed: %v", err)
	}
	if res2.VerifiedKeyIndex != 2 || res2.VerifiedKeyLabel != "spare" {
		t.Fatalf("expected key #2 (spare), got %+v", res2)
	}

	// 3. Reject rogue untrusted key.
	activeManifestSig = sigRogue
	if _, err := UpdateRuntimesManifest(context.Background(), paths, srv.URL+"/runtimes.json", pubKeys, srv.Client()); err == nil {
		t.Fatalf("expected untrusted rogue signature to be rejected")
	}

	// 4. Stage + Apply self-update signed with spare key (Key #2).
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "slpress.exe"), []byte("OLD-SLEEK-V1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "slpressd.exe"), []byte("OLD-slpressd-V1"), 0o700); err != nil {
		t.Fatal(err)
	}

	activeChecksumsSig = csSigSpare
	staged, err := StageSelfUpdate(context.Background(), paths, binDir, srv.URL, pubKeys, srv.Client())
	if err != nil {
		t.Fatalf("StageSelfUpdate (spare key) failed: %v", err)
	}
	if staged.VerifiedKeyIndex != 2 || len(staged.Binaries) != 2 {
		t.Fatalf("unexpected staged metadata: %+v", staged)
	}
	// Live binaries must still be V1 until ApplyStagedSwap is called (deferred apply).
	if raw, _ := os.ReadFile(filepath.Join(binDir, "slpress.exe")); string(raw) != "OLD-SLEEK-V1" {
		t.Fatalf("expected slpress.exe untouched before apply, got %q", string(raw))
	}

	swap, err := ApplyStagedSwap(paths)
	if err != nil {
		t.Fatalf("ApplyStagedSwap failed: %v", err)
	}
	if len(swap.Swapped) != 2 || len(swap.OldArtifacts) != 2 {
		t.Fatalf("unexpected swap result: %+v", swap)
	}
	if raw, _ := os.ReadFile(filepath.Join(binDir, "slpress.exe")); string(raw) != "NEW-SLEEK-BINARY-V2" {
		t.Fatalf("slpress.exe not swapped: %q", string(raw))
	}
	if raw, _ := os.ReadFile(filepath.Join(binDir, "slpressd.exe")); string(raw) != "NEW-slpressd-BINARY-V2" {
		t.Fatalf("slpressd.exe not swapped: %q", string(raw))
	}
	if raw, _ := os.ReadFile(filepath.Join(binDir, "slpress.exe.old")); string(raw) != "OLD-SLEEK-V1" {
		t.Fatalf("slpress.exe.old backup missing: %q", string(raw))
	}

	// 5. Verify primary SHA256SUMS.txt + SHA256SUMS.txt.minisig flow works with key #1 (current).
	sumsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write(checksumsTxt)
		case "/SHA256SUMS.txt.minisig":
			_, _ = w.Write(csSigCurr)
		case "/slpress.exe":
			_, _ = w.Write(newSleekBytes)
		case "/slpressd.exe":
			_, _ = w.Write(newSleekdBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer sumsSrv.Close()

	stagedSums, err := StageSelfUpdate(context.Background(), paths, binDir, sumsSrv.URL, pubKeys, sumsSrv.Client())
	if err != nil {
		t.Fatalf("StageSelfUpdate (SHA256SUMS.txt) failed: %v", err)
	}
	if stagedSums.VerifiedKeyIndex != 1 || stagedSums.VerifiedKeyLabel != "current" || len(stagedSums.Binaries) != 2 {
		t.Fatalf("unexpected SHA256SUMS staged metadata: %+v", stagedSums)
	}
}
