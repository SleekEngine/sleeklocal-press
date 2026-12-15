//go:build windows

package sites

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// TestHelperHoldLock is a subprocess helper invoked by TestSiteLockContentionAndCrashAutoRelease.
func TestHelperHoldLock(t *testing.T) {
	lockPath := os.Getenv("SLEEK_TEST_HOLD_LOCK_PATH")
	readyFile := os.Getenv("SLEEK_TEST_HOLD_LOCK_READY")
	if lockPath == "" {
		return
	}
	lk, err := AcquireSiteLock(context.Background(), "helper-site", lockPath, "slpress wp helper", uint32(os.Getpid()), 5*time.Second)
	if err != nil {
		t.Fatalf("helper acquire lock: %v", err)
	}
	defer lk.Release()
	if readyFile != "" {
		_ = os.WriteFile(readyFile, []byte("locked"), 0o600)
	}
	// Hold until killed by parent test.
	time.Sleep(30 * time.Second)
}

func TestSiteLockContentionAndCrashAutoRelease(t *testing.T) {
	tmp := t.TempDir()
	lockPath := filepath.Join(tmp, ".sleek.lock")
	readyFile := filepath.Join(tmp, "ready")

	// Launch child process that acquires the Win32 LockFileEx lock and holds it.
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	cmd.Env = append(os.Environ(),
		"SLEEK_TEST_HOLD_LOCK_PATH="+lockPath,
		"SLEEK_TEST_HOLD_LOCK_READY="+readyFile,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock holder subprocess: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	// Wait until child signals lock is held.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("lock holder subprocess did not become ready")
	}

	// Attempt to acquire from parent with short timeout -> must return SITE_BUSY naming child PID & command!
	_, err := AcquireSiteLock(context.Background(), "demo-site", lockPath, "slpress start", uint32(os.Getpid()), 300*time.Millisecond)
	if err == nil {
		t.Fatalf("expected SITE_BUSY while child holds LockFileEx")
	}
	var apiErr *ipc.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != ipc.CodeSiteBusy {
		t.Fatalf("expected SITE_BUSY APIError, got: %v", err)
	}
	if !strings.Contains(apiErr.Message, "slpress wp helper") {
		t.Fatalf("expected SITE_BUSY message to name holder command, got: %s", apiErr.Message)
	}

	// Abruptly kill child (simulating crash/power cut) — Windows MUST auto-release LockFileEx immediately!
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill child: %v", err)
	}
	_, _ = cmd.Process.Wait()

	// Immediately acquire lock with zero manual cleanup -> must succeed!
	lk, err := AcquireSiteLock(context.Background(), "demo-site", lockPath, "slpress start", uint32(os.Getpid()), 1*time.Second)
	if err != nil {
		t.Fatalf("expected lock to auto-release after crash, got: %v", err)
	}
	if err := lk.Release(); err != nil {
		t.Fatalf("release lock: %v", err)
	}
}

func TestJunctionCreateUnmountAndSafeRemoveSiteDir(t *testing.T) {
	tmp := t.TempDir()
	extDir := filepath.Join(tmp, "external-plugin-repo")
	extNested := filepath.Join(extDir, "includes")
	if err := os.MkdirAll(extNested, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel1 := filepath.Join(extDir, "my-plugin.php")
	sentinel2 := filepath.Join(extNested, "core.php")
	if err := os.WriteFile(sentinel1, []byte("<?php // sentinel 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel2, []byte("<?php // sentinel 2"), 0o600); err != nil {
		t.Fatal(err)
	}

	siteRoot := filepath.Join(tmp, "sites", "demo")
	pluginsDir := filepath.Join(siteRoot, "public", "wp-content", "plugins")
	if err := os.MkdirAll(pluginsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteRoot, "public", "index.php"), []byte("<?php"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(pluginsDir, "my-plugin")
	if err := CreateJunction(linkPath, extDir); err != nil {
		t.Fatalf("CreateJunction (zero Admin): %v", err)
	}

	isRP, err := IsReparsePoint(linkPath)
	if err != nil || !isRP {
		t.Fatalf("expected IsReparsePoint=true, got isRP=%v err=%v", isRP, err)
	}
	target, err := ReadJunctionTarget(linkPath)
	if err != nil {
		t.Fatalf("ReadJunctionTarget: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(target), filepath.Clean(extDir)) {
		t.Fatalf("junction target mismatch: got %q want %q", target, extDir)
	}

	// Verify file is visible through junction.
	if b, err := os.ReadFile(filepath.Join(linkPath, "my-plugin.php")); err != nil || string(b) != "<?php // sentinel 1" {
		t.Fatalf("read through junction failed: %q err=%v", string(b), err)
	}

	// RemoveJunctionOnly must refuse a real regular directory!
	regularDir := filepath.Join(pluginsDir, "regular-plugin")
	if err := os.MkdirAll(regularDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RemoveJunctionOnly(regularDir); err == nil {
		t.Fatalf("expected RemoveJunctionOnly to refuse regular directory")
	}

	// Test SafeRemoveSiteDir: must remove siteRoot + junction, while keeping extDir and sentinels 100% intact!
	if err := SafeRemoveSiteDir(siteRoot); err != nil {
		t.Fatalf("SafeRemoveSiteDir: %v", err)
	}
	if _, err := os.Stat(siteRoot); !os.IsNotExist(err) {
		t.Fatalf("expected siteRoot to be removed, stat err=%v", err)
	}
	if b, err := os.ReadFile(sentinel1); err != nil || string(b) != "<?php // sentinel 1" {
		t.Fatalf("CRITICAL: external sentinel1 damaged after SafeRemoveSiteDir: %v", err)
	}
	if b, err := os.ReadFile(sentinel2); err != nil || string(b) != "<?php // sentinel 2" {
		t.Fatalf("CRITICAL: external sentinel2 damaged after SafeRemoveSiteDir: %v", err)
	}
}

func TestDetectSiteFromCWDSingleAndAmbiguousFailClosed(t *testing.T) {
	tmp := t.TempDir()
	paths := config.NewPaths(filepath.Join(tmp, "home"))
	pluginA := filepath.Join(tmp, "repos", "plugin-a")
	pluginShared := filepath.Join(tmp, "repos", "shared-plugin")
	subShared := filepath.Join(pluginShared, "src", "blocks")
	_ = os.MkdirAll(pluginA, 0o700)
	_ = os.MkdirAll(subShared, 0o700)

	manifests := []config.SiteManifest{
		{
			Slug: "site-one",
			Mounts: []config.MountRecord{
				{Name: "plugin-a", Type: "plugin", SourceDir: pluginA},
				{Name: "shared", Type: "plugin", SourceDir: pluginShared},
			},
		},
		{
			Slug: "site-two",
			Mounts: []config.MountRecord{
				{Name: "shared", Type: "plugin", SourceDir: pluginShared},
			},
		},
	}

	// Single match -> succeeds.
	got, err := DetectSiteFromCWD(pluginA, manifests, paths)
	if err != nil || got != "site-one" {
		t.Fatalf("expected site-one, got %q err=%v", got, err)
	}

	// Ambiguous match (subdirectory of shared plugin mounted on 2 sites) -> MUST fail closed!
	if _, err := DetectSiteFromCWD(subShared, manifests, paths); err == nil {
		t.Fatalf("expected ambiguous CWD detection to fail closed")
	} else if !strings.Contains(err.Error(), "site-one") || !strings.Contains(err.Error(), "site-two") {
		t.Fatalf("expected ambiguous error to list both sites, got: %v", err)
	}

	// Unrelated directory -> fails cleanly.
	if _, err := DetectSiteFromCWD(tmp, manifests, paths); err == nil {
		t.Fatalf("expected unrelated CWD to fail")
	}
}

func TestMUPluginsAndWPConfigGeneration(t *testing.T) {
	tmp := t.TempDir()
	paths := config.NewPaths(tmp)
	sp := paths.SitePathsFor("alpha-site")
	if err := sp.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	if err := InstallMUPlugins(sp); err != nil {
		t.Fatalf("InstallMUPlugins: %v", err)
	}

	// Host key must exist strictly outside public/.
	if strings.HasPrefix(strings.ToLower(sp.HostKeyFile), strings.ToLower(sp.PublicDir)) {
		t.Fatalf("host key must be outside public/: %s", sp.HostKeyFile)
	}
	if _, err := os.Stat(sp.HostKeyFile); err != nil {
		t.Fatalf("host key missing: %v", err)
	}

	autoLogin, err := os.ReadFile(filepath.Join(sp.PublicDir, "wp-content", "mu-plugins", "sleek-autologin.php"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(autoLogin), "GPL-2.0-or-later") || !strings.Contains(string(autoLogin), "SLEEK_HOST_KEY") {
		t.Fatalf("sleek-autologin.php missing GPL header or host key gate")
	}

	mailTag, err := os.ReadFile(filepath.Join(sp.PublicDir, "wp-content", "mu-plugins", "sleek-mail-tag.php"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mailTag), "GPL-2.0-or-later") || !strings.Contains(string(mailTag), "X-Sleek-Site") {
		t.Fatalf("sleek-mail-tag.php missing GPL header or X-Sleek-Site header")
	}

	if err := WriteWPConfig(sp.PublicDir, WPConfigOptions{
		DBMode:     "mariadb",
		DBName:     "sleek_alpha-site",
		DBUser:     "sleek_alpha-site",
		DBPassword: "secret",
		DBHost:     "127.0.0.1:3307",
	}); err != nil {
		t.Fatalf("WriteWPConfig: %v", err)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(sp.PublicDir, "wp-config.php"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(cfgRaw)
	for _, want := range []string{
		"define( 'WP_DEBUG', true );",
		"define( 'WP_DEBUG_LOG', true );",
		"define( 'WP_DEBUG_DISPLAY', false );",
		"define( 'DB_NAME', 'sleek_alpha-site' );",
		"define( 'AUTH_KEY',",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("wp-config.php missing %q", want)
		}
	}
}
