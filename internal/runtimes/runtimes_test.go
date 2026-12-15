package runtimes

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

func TestMinisignDualKeyVerificationAndTamperRejection(t *testing.T) {
	k1, err := GenerateMinisignKeyPair()
	if err != nil {
		t.Fatalf("GenerateMinisignKeyPair k1: %v", err)
	}
	k2, err := GenerateMinisignKeyPair()
	if err != nil {
		t.Fatalf("GenerateMinisignKeyPair k2: %v", err)
	}
	pubKeys := []string{
		FormatMinisignPublicKey(k1.KeyID, k1.PublicKey),
		FormatMinisignPublicKey(k2.KeyID, k2.PublicKey),
	}

	payload := []byte(`{"schema_version":1,"entries":[]}`)

	// Key 1 (current) succeeds.
	sig1, err := SignMinisign(payload, k1, "test", "key:current")
	if err != nil {
		t.Fatalf("SignMinisign k1: %v", err)
	}
	idx, comment, err := VerifyMinisignAny(payload, sig1, pubKeys)
	if err != nil || idx != 0 || comment != "key:current" {
		t.Fatalf("VerifyMinisignAny k1 = (%d, %q, %v)", idx, comment, err)
	}

	// Key 2 (spare rotation key) succeeds.
	sig2, err := SignMinisign(payload, k2, "test", "key:spare")
	if err != nil {
		t.Fatalf("SignMinisign k2: %v", err)
	}
	idx2, comment2, err := VerifyMinisignAny(payload, sig2, pubKeys)
	if err != nil || idx2 != 1 || comment2 != "key:spare" {
		t.Fatalf("VerifyMinisignAny k2 = (%d, %q, %v)", idx2, comment2, err)
	}

	// Tampered payload MUST fail.
	tampered := []byte(`{"schema_version":1,"entries":[{"id":"evil"}]}`)
	if _, _, err := VerifyMinisignAny(tampered, sig1, pubKeys); err == nil {
		t.Fatalf("expected tampered payload to fail minisign verification")
	}

	// Untrusted third key MUST fail.
	k3, _ := GenerateMinisignKeyPair()
	sig3, _ := SignMinisign(payload, k3, "evil", "evil")
	if _, _, err := VerifyMinisignAny(payload, sig3, pubKeys); err == nil {
		t.Fatalf("expected untrusted key signature to fail verification")
	}
}

func TestTrimFiltersPHPAndMariaDB(t *testing.T) {
	// PHP trim checks (including php_sockets.dll & php_gettext.dll for WordPress Site Health).
	phpKeep := []string{
		"php.exe", "php-cgi.exe", "php8.dll",
		"ext/php_mysqli.dll", "ext/php_opcache.dll", "ext/php_zip.dll",
		"ext/php_sockets.dll", "ext/php_gettext.dll",
	}
	for _, f := range phpKeep {
		if ok, _ := ShouldExtractEntry("php", f); !ok {
			t.Errorf("expected PHP file %q to be kept", f)
		}
	}
	phpDrop := []string{"dev/php8.lib", "extras/ssl/openssl.cnf", "phpdbg.exe", "ext/php_oci8_19.dll", "ext/php_pgsql.dll", "php8.pdb"}
	for _, f := range phpDrop {
		if ok, _ := ShouldExtractEntry("php", f); ok {
			t.Errorf("expected PHP file %q to be dropped", f)
		}
	}

	// MariaDB trim checks.
	mdbKeep := []string{
		"mariadb-11.4.14-winx64/bin/mariadbd.exe",
		"mariadb-11.4.14-winx64/bin/mariadb.exe",
		"mariadb-11.4.14-winx64/bin/mariadb-dump.exe",
		"mariadb-11.4.14-winx64/bin/mariadb-install-db.exe",
		"mariadb-11.4.14-winx64/bin/mariadb-admin.exe",
		"mariadb-11.4.14-winx64/bin/vcruntime140.dll",
		"mariadb-11.4.14-winx64/share/english/errmsg.sys",
		"mariadb-11.4.14-winx64/share/charsets/Index.xml",
	}
	for _, f := range mdbKeep {
		if ok, rel := ShouldExtractEntry("mariadb", f); !ok || rel == "" {
			t.Errorf("expected MariaDB file %q to be kept", f)
		}
	}
	mdbDrop := []string{
		"mariadb-11.4.14-winx64/mysql-test/main/select.test",
		"mariadb-11.4.14-winx64/lib/mariadbclient.lib",
		"mariadb-11.4.14-winx64/include/mysql.h",
		"mariadb-11.4.14-winx64/bin/mariadbd.pdb",
		"mariadb-11.4.14-winx64/bin/mariadb-test.exe",
	}
	for _, f := range mdbDrop {
		if ok, _ := ShouldExtractEntry("mariadb", f); ok {
			t.Errorf("expected MariaDB file %q to be dropped", f)
		}
	}
}

func TestExtractZipTrimmedAndZipSlipProtection(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "sample-php.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	entries := map[string]string{
		"php.exe":          "binary-data",
		"ext/php_curl.dll": "curl-ext",
		"ext/php_oci8.dll": "dropped-ext-payload-0000000000",
		"dev/header.h":     "dropped-dev-payload-0000000000",
		"../evil.txt":      "should-be-blocked",
	}
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	_ = f.Close()

	dest := filepath.Join(tmp, "out")
	stats, err := ExtractZipTrimmed(zipPath, dest, "php")
	if err != nil {
		t.Fatalf("ExtractZipTrimmed failed: %v", err)
	}
	if stats.FilesExtracted != 2 || stats.FilesSkipped != 3 || stats.SavedBytes <= 0 {
		t.Fatalf("unexpected extract stats: %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(dest, "php.exe")); err != nil {
		t.Fatalf("expected php.exe extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "evil.txt")); err == nil {
		t.Fatalf("zip-slip file should never be written")
	}
}

func TestTrimFiltersImagick(t *testing.T) {
	keep := []string{
		"php_imagick.dll",
		"CORE_RL_MagickCore_.dll",
		"IM_MOD_RL_jpeg_.dll",
		"IM_MOD_RL_webp_.dll",
		"FILTER_analyze_.dll",
		"config/delegates.xml",
		"LICENSE",
	}
	for _, f := range keep {
		if ok, _ := ShouldExtractEntry("imagick", f); !ok {
			t.Errorf("expected Imagick file %q to be kept", f)
		}
	}
	drop := []string{
		"php_imagick.pdb",
		"CORE_RL_MagickCore_.pdb",
		"examples/captcha.php",
		"tests/001_imagick_readImage.phpt",
	}
	for _, f := range drop {
		if ok, _ := ShouldExtractEntry("imagick", f); ok {
			t.Errorf("expected Imagick file %q to be dropped", f)
		}
	}
}

func TestExtractZipTrimmedWithProgressCallbacks(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "wp-sample.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	const totalFiles = 325
	for i := 0; i < totalFiles; i++ {
		w, err := zw.Create(fmt.Sprintf("wordpress/file-%03d.php", i))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("<?php // ok"))
	}
	_ = zw.Close()
	_ = f.Close()

	var calls [][2]int
	dest := filepath.Join(tmp, "public")
	stats, err := ExtractZipTrimmedWithProgress(zipPath, dest, "strip_top", func(extracted, total int) {
		calls = append(calls, [2]int{extracted, total})
	})
	if err != nil {
		t.Fatalf("ExtractZipTrimmedWithProgress failed: %v", err)
	}
	if stats.FilesExtracted != totalFiles {
		t.Fatalf("expected %d extracted files, got %d", totalFiles, stats.FilesExtracted)
	}
	// Expect callbacks at 150, 300, and 325.
	want := [][2]int{{150, totalFiles}, {300, totalFiles}, {totalFiles, totalFiles}}
	if len(calls) != len(want) {
		t.Fatalf("expected %d progress callbacks (%v), got %d (%v)", len(want), want, len(calls), calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("callback[%d] = %v, want %v", i, calls[i], want[i])
		}
	}
}

func TestInitDefaultsParallelWorkersAndOrder(t *testing.T) {
	if !ipc.IsAllowedOp(ipc.OpSystemInitRuntimes) {
		t.Fatalf("expected %s to be in IPC allowedOps", ipc.OpSystemInitRuntimes)
	}

	makeZipBytes := func(files map[string]string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, body := range files {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(body))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	payloads := map[string][]byte{
		"/caddy.zip": makeZipBytes(map[string]string{
			"caddy.exe": "caddy-binary-payload",
		}),
		"/php.zip": makeZipBytes(map[string]string{
			"php.exe":          "php-binary-payload",
			"ext/php_curl.dll": "curl-ext",
		}),
		"/mariadb.zip": makeZipBytes(map[string]string{
			"mariadb-11.4.14-winx64/bin/mariadbd.exe": "mariadb-binary-payload",
		}),
		"/wpcli.phar":  []byte("wp-cli-phar-payload"),
		"/adminer.php": []byte("<?php // adminer"),
		"/wp-core.zip": []byte("wordpress-core-zip-payload"),
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		time.Sleep(60 * time.Millisecond)
		body, ok := payloads[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	shaHex := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}

	manifest := &Manifest{
		SchemaVersion: 1,
		Entries: []RuntimeEntry{
			{ID: "caddy", Kind: "caddy", Branch: "2", Version: "2.11.9", Default: true, URL: srv.URL + "/caddy.zip", SHA256: shaHex(payloads["/caddy.zip"]), ArchiveType: "zip", TrimProfile: "caddy"},
			{ID: "php-8.4", Kind: "php", Branch: "8.4", Version: "8.4.28", Default: true, URL: srv.URL + "/php.zip", SHA256: shaHex(payloads["/php.zip"]), ArchiveType: "zip", TrimProfile: "php"},
			{ID: "mariadb-11.4", Kind: "mariadb", Branch: "11.4", Version: "11.4.14", Default: true, URL: srv.URL + "/mariadb.zip", SHA256: shaHex(payloads["/mariadb.zip"]), ArchiveType: "zip", TrimProfile: "mariadb"},
			{ID: "wp-cli", Kind: "wp-cli", Branch: "3", Version: "3.0.1", Default: true, URL: srv.URL + "/wpcli.phar", SHA256: shaHex(payloads["/wpcli.phar"]), ArchiveType: "file", TrimProfile: "none"},
			{ID: "adminer", Kind: "adminer", Branch: "6", Version: "6.3.2", Default: true, URL: srv.URL + "/adminer.php", SHA256: shaHex(payloads["/adminer.php"]), ArchiveType: "file", TrimProfile: "none"},
			{ID: "wp-core", Kind: "wp-core", Branch: "latest", Version: "7.2", Default: true, URL: srv.URL + "/wp-core.zip", SHA256: shaHex(payloads["/wp-core.zip"]), ArchiveType: "file", TrimProfile: "none"},
		},
	}

	paths := config.NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(paths, manifest, nil)
	mgr.HTTPClient = srv.Client()

	var lastPct int
	var events []RuntimeProgressEvent
	results, err := mgr.InitDefaultsWithProgress(context.Background(), func(ev RuntimeProgressEvent) {
		events = append(events, ev)
		if ev.Percent > lastPct {
			lastPct = ev.Percent
		}
	})
	if err != nil {
		t.Fatalf("InitDefaultsWithProgress failed: %v", err)
	}
	if len(results) != 6 {
		t.Fatalf("expected 6 results, got %d", len(results))
	}
	// Verify manifest ordering is preserved despite parallel downloads.
	for i, e := range manifest.Entries {
		if results[i].ID != e.ID {
			t.Fatalf("result[%d].ID = %q, want %q", i, results[i].ID, e.ID)
		}
		if results[i].Status != "installed" {
			t.Fatalf("result[%d].Status = %q, want installed", i, results[i].Status)
		}
	}
	if peak := maxInFlight.Load(); peak < 2 || peak > DefaultInitConcurrency {
		t.Fatalf("expected parallel concurrency in [2, %d], got peak=%d", DefaultInitConcurrency, peak)
	}
	if lastPct != 100 {
		t.Fatalf("expected final progress 100%%, got %d%% (%d events)", lastPct, len(events))
	}

	// Second run should hit offline cache for all 6 entries.
	cached, err := mgr.InitDefaults(context.Background())
	if err != nil {
		t.Fatalf("second InitDefaults (cached) failed: %v", err)
	}
	for i, r := range cached {
		if r.Status != "cached" {
			t.Fatalf("cached[%d].Status = %q, want cached", i, r.Status)
		}
	}
}

func TestDownloadProgressAndStallFailoverToArchiveURL(t *testing.T) {
	payload := bytes.Repeat([]byte("SleekLocalMariaDBTestPayload0123"), 4096) // ~128 KB
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var primaryHits atomic.Int32
	var archiveHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stalled-mirror":
			primaryHits.Add(1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:1024])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			// Simulate a stalled community mirror until client aborts.
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		case "/archive-mirror":
			archiveHits.Add(1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	entry := RuntimeEntry{
		ID:          "wp-cli",
		Kind:        "wp-cli",
		Branch:      "3",
		Version:     "3.0.1",
		Default:     true,
		URL:         srv.URL + "/stalled-mirror",
		ArchiveURL:  srv.URL + "/archive-mirror",
		SHA256:      wantSHA,
		ArchiveType: "file",
		TrimProfile: "none",
	}
	manifest := &Manifest{SchemaVersion: 1, Entries: []RuntimeEntry{entry}}

	paths := config.NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(paths, manifest, nil)
	mgr.HTTPClient = srv.Client()
	mgr.StallTimeout = 250 * time.Millisecond

	var sawProgress bool
	var maxDownloaded int64
	var sawTotal int64
	res, err := mgr.EnsureInstalledWithProgress(context.Background(), entry, func(ev RuntimeProgressEvent) {
		if ev.State == "downloading" && ev.DownloadedBytes > 0 {
			sawProgress = true
			if ev.DownloadedBytes > maxDownloaded {
				maxDownloaded = ev.DownloadedBytes
			}
			if ev.TotalBytes > sawTotal {
				sawTotal = ev.TotalBytes
			}
		}
	})
	if err != nil {
		t.Fatalf("expected stall failover to archive_url to succeed, got err: %v", err)
	}
	if primaryHits.Load() != 1 || archiveHits.Load() != 1 {
		t.Fatalf("expected 1 primary hit + 1 archive fallback hit, got primary=%d archive=%d", primaryHits.Load(), archiveHits.Load())
	}
	if res.SourceURL != entry.ArchiveURL {
		t.Fatalf("expected SourceURL=%q, got %q", entry.ArchiveURL, res.SourceURL)
	}
	if !sawProgress || maxDownloaded != int64(len(payload)) || sawTotal != int64(len(payload)) {
		t.Fatalf("expected live progress events up to %d bytes, got sawProgress=%v maxDownloaded=%d sawTotal=%d",
			len(payload), sawProgress, maxDownloaded, sawTotal)
	}
}
