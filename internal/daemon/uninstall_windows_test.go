//go:build windows

package daemon

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
)

func writeValidTestCaddyCA(t *testing.T, paths config.Paths) (rootCertPath, rootKeyPath, thumbprint string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Caddy Local Authority - 2026 ECC Root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	sum := sha1.Sum(der)
	thumbprint = strings.ToLower(hex.EncodeToString(sum[:]))

	rootCertPath = domains.LocalCARootCertPath(paths)
	rootKeyPath = filepath.Join(filepath.Dir(rootCertPath), "root.key")
	if err := os.MkdirAll(filepath.Dir(rootCertPath), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(rootCertPath, pemBytes, 0o600); err != nil {
		t.Fatalf("WriteFile root.crt: %v", err)
	}
	if err := os.WriteFile(rootKeyPath, []byte("-----BEGIN EC PRIVATE KEY-----\nTEST\n-----END EC PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatalf("WriteFile root.key: %v", err)
	}
	return rootCertPath, rootKeyPath, thumbprint
}

func TestUninstallFullAndKeepSitesWithJunctionSafety(t *testing.T) {
	t.Run("full_uninstall_preserves_mounted_external_repo", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "sleek-home")
		pointer := filepath.Join(base, "appdata", "SleekLocal", "Press", "home.toml")
		hosts := filepath.Join(base, "hosts")
		extRepo := filepath.Join(base, "external-plugin-repo")

		paths := config.NewPaths(home)
		if err := paths.EnsureDirs(); err != nil {
			t.Fatalf("EnsureDirs: %v", err)
		}
		_ = os.MkdirAll(filepath.Dir(pointer), 0o700)
		_ = os.WriteFile(pointer, []byte("home = \""+filepath.ToSlash(home)+"\"\n"), 0o600)
		_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\r\n# BEGIN SleekLocal Press\r\n127.0.0.1 demo.test\r\n# END SleekLocal Press\r\n"), 0o644)

		// Create external plugin folder and mount via NTFS junction inside a site!
		_ = os.MkdirAll(extRepo, 0o755)
		sentinel := filepath.Join(extRepo, "important-plugin.php")
		_ = os.WriteFile(sentinel, []byte("<?php // must survive uninstall"), 0o644)

		sp := paths.SitePathsFor("demo")
		_ = sp.EnsureDirs()
		juncPath := filepath.Join(sp.PublicDir, "wp-content", "plugins", "my-plugin")
		_ = os.MkdirAll(filepath.Dir(juncPath), 0o755)
		if err := sites.CreateJunction(juncPath, extRepo); err != nil {
			t.Fatalf("CreateDirectoryJunction: %v", err)
		}

		res, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			KeepSites:         false,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            true,
			AllowElevate:      false,
		})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if !res.HomeRemoved || !res.PointerRemoved || !res.HostsCleaned {
			t.Fatalf("unexpected uninstall result: %+v", res)
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("expected isolated home removed")
		}
		if _, err := os.Stat(pointer); !os.IsNotExist(err) {
			t.Fatalf("expected isolated pointer removed")
		}
		hostsAfter, _ := os.ReadFile(hosts)
		if strings.Contains(string(hostsAfter), domains.HostsBeginMarker) || !strings.Contains(string(hostsAfter), "127.0.0.1 localhost") {
			t.Fatalf("unexpected hosts content after uninstall:\n%s", string(hostsAfter))
		}
		// CRITICAL: External mounted folder MUST survive 100% intact!
		if raw, err := os.ReadFile(sentinel); err != nil || !strings.Contains(string(raw), "must survive uninstall") {
			t.Fatalf("external mounted repo sentinel damaged or deleted! err=%v", err)
		}
	})

	t.Run("keep_sites_preserves_sites_db_secrets_blueprints_and_config", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "sleek-home")
		pointer := filepath.Join(base, "appdata", "SleekLocal", "Press", "home.toml")
		hosts := filepath.Join(base, "hosts")

		paths := config.NewPaths(home)
		_ = paths.EnsureDirs()
		_ = os.MkdirAll(filepath.Dir(pointer), 0o700)
		_ = os.WriteFile(pointer, []byte("home = \""+filepath.ToSlash(home)+"\"\n"), 0o600)
		_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\r\n"), 0o644)

		// Seed durable user data that MUST survive --keep-sites:
		siteMarker := filepath.Join(paths.SitesDir, "client-a", "sleek.site.toml")
		_ = os.MkdirAll(filepath.Dir(siteMarker), 0o700)
		_ = os.WriteFile(siteMarker, []byte("slug = \"client-a\"\n"), 0o600)

		maria114Data := filepath.Join(paths.ServicesDir, "mariadb-11.4-data", "ibdata1")
		maria118Data := filepath.Join(paths.ServicesDir, "mariadb-11.8-data", "ibdata1")
		_ = os.MkdirAll(filepath.Dir(maria114Data), 0o700)
		_ = os.MkdirAll(filepath.Dir(maria118Data), 0o700)
		_ = os.WriteFile(maria114Data, []byte("innodb-11.4"), 0o600)
		_ = os.WriteFile(maria118Data, []byte("innodb-11.8"), 0o600)

		_ = os.WriteFile(paths.SecretsFile, []byte("dpapi-encrypted-root-pw"), 0o600)
		_ = os.WriteFile(paths.ConfigFile, []byte("default_php = \"8.4\"\n"), 0o600)
		bpMarker := filepath.Join(paths.BlueprintsDir, "agency-starter.zip")
		_ = os.WriteFile(bpMarker, []byte("zip-bytes"), 0o600)

		// Seed transient runtime/cache/log artifacts that MUST be removed:
		caddyCert := filepath.Join(paths.CaddyDataDir, "root.crt")
		webviewCache := filepath.Join(paths.WebViewDir, "cache.bin")
		logFile := filepath.Join(paths.LogsDir, "slpressd.log")
		tmpFile := filepath.Join(paths.TmpDir, "scratch.tmp")
		runtimeFile := filepath.Join(paths.PHPDir, "8.4", "php.exe")
		_ = os.MkdirAll(filepath.Dir(runtimeFile), 0o700)
		_ = os.WriteFile(caddyCert, []byte("cert"), 0o600)
		_ = os.WriteFile(webviewCache, []byte("cache"), 0o600)
		_ = os.WriteFile(logFile, []byte("log"), 0o600)
		_ = os.WriteFile(tmpFile, []byte("tmp"), 0o600)
		_ = os.WriteFile(runtimeFile, []byte("exe"), 0o600)
		_ = os.WriteFile(paths.StateDB, []byte("sqlite-state"), 0o600)

		res, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			KeepSites:         true,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            true,
			AllowElevate:      false,
		})
		if err != nil {
			t.Fatalf("Uninstall --keep-sites: %v", err)
		}
		if res.HomeRemoved || res.PreservedSitesDir != paths.SitesDir || !res.PointerRemoved {
			t.Fatalf("unexpected keep-sites result: %+v", res)
		}

		// Verify all durable data survived:
		mustExist := []string{siteMarker, maria114Data, maria118Data, paths.SecretsFile, paths.ConfigFile, bpMarker}
		for _, p := range mustExist {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("expected durable path preserved under --keep-sites (%s): %v", p, err)
			}
		}

		// Verify all runtimes, caches, logs, tmp, state.db, and pointer were removed:
		mustBeGone := []string{paths.RuntimesDir, paths.LogsDir, paths.TmpDir, paths.CaddyServiceDir, paths.WebViewDir, paths.StateDB, pointer}
		for _, p := range mustBeGone {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("expected transient/runtime path removed under --keep-sites (%s), err=%v", p, err)
			}
		}
	})

	t.Run("non_interactive_blocks_protected_sites_unless_keep_sites", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "sleek-home")
		pointer := filepath.Join(base, "appdata", "SleekLocal", "Press", "home.toml")
		hosts := filepath.Join(base, "hosts")

		paths := config.NewPaths(home)
		_ = paths.EnsureDirs()
		_ = os.MkdirAll(filepath.Dir(pointer), 0o700)
		_ = os.WriteFile(pointer, []byte("home = \""+filepath.ToSlash(home)+"\"\n"), 0o600)
		_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\r\n"), 0o644)

		sp := paths.SitePathsFor("prod-client")
		_ = sp.EnsureDirs()
		_ = os.WriteFile(sp.ManifestFile, []byte("slug = \"prod-client\"\nprotected = true\n"), 0o600)

		// 1. Non-interactive without --keep-sites MUST fail closed with PROTECTED_SITE_BLOCKED.
		_, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			KeepSites:         false,
			NonInteractive:    true,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            true,
			AllowElevate:      false,
		})
		if err == nil {
			t.Fatalf("expected non-interactive uninstall with protected site to fail closed")
		}
		var apiErr *ipc.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != ipc.CodeProtectedSiteBlocked {
			t.Fatalf("expected PROTECTED_SITE_BLOCKED, got %v", err)
		}
		if _, statErr := os.Stat(sp.ManifestFile); statErr != nil {
			t.Fatalf("protected site must remain untouched after refusal: %v", statErr)
		}

		// 2. Non-interactive WITH --keep-sites MUST succeed and preserve the protected site.
		res, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			KeepSites:         true,
			NonInteractive:    true,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            true,
			AllowElevate:      false,
		})
		if err != nil {
			t.Fatalf("expected non-interactive uninstall with --keep-sites to succeed, got %v", err)
		}
		if res.PreservedSitesDir != paths.SitesDir {
			t.Fatalf("expected preserved sites dir, got %+v", res)
		}
		if _, statErr := os.Stat(sp.ManifestFile); statErr != nil {
			t.Fatalf("protected site must be preserved under --keep-sites: %v", statErr)
		}
	})

	t.Run("full_uninstall_copies_ca_recovery_outside_caddy_and_deletes_home_H1", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "sleek-home")
		pointer := filepath.Join(base, "appdata", "SleekLocal", "Press", "home.toml")
		recoveryDir := filepath.Join(base, "appdata", "SleekLocal", "Press", "ca-recovery")
		hosts := filepath.Join(base, "hosts")
		extRepo := filepath.Join(base, "external-theme")

		paths := config.NewPaths(home)
		_ = paths.EnsureDirs()
		_ = os.MkdirAll(filepath.Dir(pointer), 0o700)
		_ = os.WriteFile(pointer, []byte("home = \""+filepath.ToSlash(home)+"\"\n"), 0o600)
		_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\r\n"), 0o644)

		rootCert, rootKey, thumb := writeValidTestCaddyCA(t, paths)
		_ = os.WriteFile(filepath.Join(paths.CaddyServiceDir, "caddy.log"), []byte("log"), 0o600)
		_ = os.WriteFile(paths.StateDB, []byte("sqlite"), 0o600)

		_ = os.MkdirAll(extRepo, 0o755)
		sentinel := filepath.Join(extRepo, "style.css")
		_ = os.WriteFile(sentinel, []byte("/* Theme Name: Test */"), 0o644)
		sp := paths.SitePathsFor("demo")
		_ = sp.EnsureDirs()
		juncPath := filepath.Join(sp.PublicDir, "wp-content", "themes", "ext")
		_ = os.MkdirAll(filepath.Dir(juncPath), 0o755)
		if err := sites.CreateJunction(juncPath, extRepo); err != nil {
			t.Fatalf("CreateJunction: %v", err)
		}

		origCAFn := uninstallLocalCAFn
		t.Cleanup(func() { uninstallLocalCAFn = origCAFn })
		uninstallLocalCAFn = func(_ context.Context, _ config.Paths, allowElevate bool) (bool, string, error) {
			if allowElevate {
				t.Fatalf("expected allowElevate=false in non-admin test")
			}
			return false, "", ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"SleekLocal Press Root CA ("+thumb+") is still present in LocalMachine\\Root.",
				"Run `certutil.exe -delstore Root "+thumb+"` from an Administrator terminal.",
				false,
			)
		}

		res, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			CARecoveryDir:     recoveryDir,
			KeepSites:         false,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            false,
			AllowElevate:      false,
		})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if res.CARemoved || !res.CAStillTrusted {
			t.Fatalf("expected CARemoved=false and CAStillTrusted=true, got %+v", res)
		}
		if !res.HomeRemoved {
			t.Fatalf("H1 regression: full uninstall MUST delete SLPRESS_HOME completely when recovery copy is saved externally, got %+v", res)
		}
		// CRITICAL (H1): root.crt MUST NOT survive inside Caddy's live storage tree without root.key!
		if _, err := os.Stat(rootCert); !os.IsNotExist(err) {
			t.Fatalf("H1 regression: services\\caddy\\data\\pki\\authorities\\local\\root.crt MUST NOT survive")
		}
		if _, err := os.Stat(rootKey); !os.IsNotExist(err) {
			t.Fatalf("expected root.key deleted")
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("expected SLPRESS_HOME deleted completely on full uninstall")
		}

		wantRecoveryCert := filepath.Join(recoveryDir, "root-"+thumb+".crt")
		wantCleanupTxt := filepath.Join(recoveryDir, "CLEANUP.txt")
		if res.CAPreservedCertPath != wantRecoveryCert || res.CARecoveryCleanupPath != wantCleanupTxt {
			t.Fatalf("unexpected recovery paths: cert=%q cleanup=%q", res.CAPreservedCertPath, res.CARecoveryCleanupPath)
		}
		if _, err := os.Stat(wantRecoveryCert); err != nil {
			t.Fatalf("separate recovery cert MUST survive: %v", err)
		}
		cleanupBytes, err := os.ReadFile(wantCleanupTxt)
		if err != nil {
			t.Fatalf("CLEANUP.txt MUST survive beside recovery cert: %v", err)
		}
		if !strings.Contains(string(cleanupBytes), "certutil.exe -delstore Root "+thumb) {
			t.Fatalf("CLEANUP.txt missing exact certutil command:\n%s", string(cleanupBytes))
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("external mounted folder MUST survive: %v", err)
		}
		joinedWarn := strings.Join(res.Warnings, "\n")
		if !strings.Contains(joinedWarn, "certutil.exe -delstore Root "+thumb) || !strings.Contains(joinedWarn, wantRecoveryCert) {
			t.Fatalf("expected warning with exact certutil command and recovery path, got: %s", joinedWarn)
		}
		if strings.Contains(joinedWarn, "slpress uninstall-ca") {
			t.Fatalf("M3 regression: uninstall warning must NOT point to deleted `slpress uninstall-ca`, got: %s", joinedWarn)
		}
	})

	t.Run("keep_sites_copies_ca_recovery_outside_caddy_and_removes_caddy_dir_H1", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "sleek-home")
		pointer := filepath.Join(base, "appdata", "SleekLocal", "Press", "home.toml")
		hosts := filepath.Join(base, "hosts")

		paths := config.NewPaths(home)
		_ = paths.EnsureDirs()
		_ = os.MkdirAll(filepath.Dir(pointer), 0o700)
		_ = os.WriteFile(pointer, []byte("home = \""+filepath.ToSlash(home)+"\"\n"), 0o600)
		_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\r\n"), 0o644)

		siteMarker := filepath.Join(paths.SitesDir, "client-b", "sleek.site.toml")
		_ = os.MkdirAll(filepath.Dir(siteMarker), 0o700)
		_ = os.WriteFile(siteMarker, []byte("slug = \"client-b\"\n"), 0o600)
		mariaData := filepath.Join(paths.ServicesDir, "mariadb-11.4-data", "ibdata1")
		_ = os.MkdirAll(filepath.Dir(mariaData), 0o700)
		_ = os.WriteFile(mariaData, []byte("db"), 0o600)

		rootCert, _, thumb := writeValidTestCaddyCA(t, paths)
		caddyOther := filepath.Join(paths.CaddyServiceDir, "transient.log")
		_ = os.WriteFile(caddyOther, []byte("transient"), 0o600)

		origCAFn := uninstallLocalCAFn
		t.Cleanup(func() { uninstallLocalCAFn = origCAFn })
		uninstallLocalCAFn = func(_ context.Context, _ config.Paths, _ bool) (bool, string, error) {
			return false, "", ipc.NewError(ipc.CodeHumanConfirmRequired, "UAC cancelled; Root CA still trusted.", "Run slpress uninstall-ca.", false)
		}

		res, err := Uninstall(context.Background(), UninstallOptions{
			HomeDir:           home,
			PointerFile:       pointer,
			HostsPath:         hosts,
			KeepSites:         true,
			SkipDaemonStop:    true,
			SkipScheduledTask: true,
			SkipCA:            false,
			AllowElevate:      true,
		})
		if err != nil {
			t.Fatalf("Uninstall --keep-sites: %v", err)
		}
		wantRecoveryCert := filepath.Join(home, "ca-recovery", "root-"+thumb+".crt")
		wantCleanupTxt := filepath.Join(home, "ca-recovery", "CLEANUP.txt")
		if res.CARemoved || !res.CAStillTrusted || res.CAPreservedCertPath != wantRecoveryCert || res.CARecoveryCleanupPath != wantCleanupTxt {
			t.Fatalf("unexpected --keep-sites CA recovery result: %+v", res)
		}
		// CRITICAL (H1): services\caddy (including root.crt) MUST be deleted completely!
		if _, err := os.Stat(rootCert); !os.IsNotExist(err) {
			t.Fatalf("H1 regression: Caddy live root.crt MUST NOT survive without root.key")
		}
		if _, err := os.Stat(paths.CaddyServiceDir); !os.IsNotExist(err) {
			t.Fatalf("H1 regression: services\\caddy directory MUST be completely deleted")
		}
		// Durable user data AND separate ca-recovery bundle MUST survive!
		for _, p := range []string{siteMarker, mariaData, wantRecoveryCert, wantCleanupTxt} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("expected preserved path %s: %v", p, err)
			}
		}
		cleanupBytes, _ := os.ReadFile(wantCleanupTxt)
		if !strings.Contains(string(cleanupBytes), "certutil.exe -delstore Root "+thumb) {
			t.Fatalf("CLEANUP.txt missing exact certutil command:\n%s", string(cleanupBytes))
		}
		joinedWarn := strings.Join(res.Warnings, "\n")
		if strings.Contains(joinedWarn, "slpress uninstall-ca") {
			t.Fatalf("M3 regression: warning must NOT suggest `slpress uninstall-ca`, got: %s", joinedWarn)
		}
		if !strings.Contains(joinedWarn, "certutil.exe -delstore Root "+thumb) {
			t.Fatalf("expected certutil command in warning, got: %s", joinedWarn)
		}
	})
}
