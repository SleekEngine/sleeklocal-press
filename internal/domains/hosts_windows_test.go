//go:build windows

package domains

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"golang.org/x/sys/windows"
)

func TestHostsManagedBlockPreservesOutsideLines(t *testing.T) {
	tmp := t.TempDir()
	hostsFile := filepath.Join(tmp, "hosts")
	original := "# Existing Windows hosts\r\n127.0.0.1 localhost\r\n192.168.1.50 nas.lan\r\n"
	if err := os.WriteFile(hostsFile, []byte(original), 0o644); err != nil {
		t.Fatalf("write initial hosts: %v", err)
	}

	if err := UpdateHostsEntry(hostsFile, "alpha.test", true, tmp, false); err != nil {
		t.Fatalf("add alpha.test: %v", err)
	}
	if err := UpdateHostsEntry(hostsFile, "beta.local", true, tmp, false); err != nil {
		t.Fatalf("add beta.local: %v", err)
	}

	raw, _ := os.ReadFile(hostsFile)
	txt := string(raw)
	for _, want := range []string{"# Existing Windows hosts", "192.168.1.50 nas.lan", HostsBeginMarker, "127.0.0.1 alpha.test", "127.0.0.1 beta.local", HostsEndMarker} {
		if !strings.Contains(txt, want) {
			t.Fatalf("hosts missing %q:\n%s", want, txt)
		}
	}

	// Remove single entry.
	if err := UpdateHostsEntry(hostsFile, "alpha.test", false, tmp, false); err != nil {
		t.Fatalf("remove alpha.test: %v", err)
	}
	raw, _ = os.ReadFile(hostsFile)
	txt = string(raw)
	if strings.Contains(txt, "alpha.test") {
		t.Fatalf("alpha.test should have been removed:\n%s", txt)
	}
	if !strings.Contains(txt, "beta.local") || !strings.Contains(txt, "192.168.1.50 nas.lan") {
		t.Fatalf("expected beta.local and user entry preserved:\n%s", txt)
	}

	// Remove entire managed block.
	removed, err := RemoveAllManagedHosts(hostsFile, tmp, false)
	if err != nil || !removed {
		t.Fatalf("RemoveAllManagedHosts failed: removed=%v err=%v", removed, err)
	}
	raw, _ = os.ReadFile(hostsFile)
	txt = string(raw)
	if strings.Contains(txt, HostsBeginMarker) || strings.Contains(txt, "beta.local") {
		t.Fatalf("managed block still present:\n%s", txt)
	}
	if !strings.Contains(txt, "192.168.1.50 nas.lan") {
		t.Fatalf("user entry lost after RemoveAllManagedHosts:\n%s", txt)
	}
}

func TestBuildPrettyDomainAndOneTimeCAWarning(t *testing.T) {
	dom, err := BuildPrettyDomain("mysite", "")
	if err != nil || dom != "mysite.test" {
		t.Fatalf("expected mysite.test, got %q (%v)", dom, err)
	}
	dom2, err := BuildPrettyDomain("mysite", "local")
	if err != nil || dom2 != "mysite.local" {
		t.Fatalf("expected mysite.local, got %q (%v)", dom2, err)
	}
	if _, err := BuildPrettyDomain("mysite", "com"); err == nil {
		t.Fatalf("expected error for unsupported .com TLD")
	}

	paths := config.NewPaths(t.TempDir())
	w1 := ConsumeOneTimeCAWarning(paths)
	if w1 == "" {
		t.Fatalf("expected non-empty one-time CA warning on first call")
	}
	w2 := ConsumeOneTimeCAWarning(paths)
	if w2 != "" {
		t.Fatalf("expected empty CA warning on second call, got %q", w2)
	}
	if IsLocalCATrusted(paths) {
		t.Fatalf("expected IsLocalCATrusted=false when root.crt does not exist")
	}
}

func makeTestCertPEM(t *testing.T, cn string, isCA bool, keyUsage x509.KeyUsage, notBefore, notAfter time.Time, signerCert *x509.Certificate, signerKey *ecdsa.PrivateKey) ([]byte, *x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              keyUsage,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	if isCA {
		tmpl.MaxPathLen = 1
	}
	parent := tmpl
	parentKey := priv
	if signerCert != nil && signerKey != nil {
		parent = signerCert
		parentKey = signerKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &priv.PublicKey, parentKey)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return pemBytes, parsed, priv
}

func writeTestRootCert(t *testing.T, home string, pemBytes []byte) (config.Paths, string) {
	t.Helper()
	paths := config.NewPaths(home)
	rootCert := LocalCARootCertPath(paths)
	if err := os.MkdirAll(filepath.Dir(rootCert), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(rootCert, pemBytes, 0o600); err != nil {
		t.Fatalf("WriteFile root.crt: %v", err)
	}
	return paths, rootCert
}

func TestValidateLocalCACertAndSpecialUnicodePaths(t *testing.T) {
	now := time.Now()
	validPEM, caCert, caKey := makeTestCertPEM(
		t,
		"Caddy Local Authority - 2026 ECC Root",
		true,
		x509.KeyUsageCertSign|x509.KeyUsageCRLSign,
		now.Add(-time.Hour),
		now.Add(24*time.Hour),
		nil, nil,
	)

	// 1. Special characters (spaces, apostrophe, $, semicolon) AND non-ASCII Unicode paths must validate cleanly.
	for _, folder := range []string{"Sleek's $Test;1 Home", "Sîtés café 日本語 Home"} {
		home := filepath.Join(t.TempDir(), folder)
		paths, rootCert := writeTestRootCert(t, home, validPEM)
		v, err := ValidateLocalCACert(paths, rootCert, now)
		if err != nil {
			t.Fatalf("expected valid CA for path %q, got err: %v", folder, err)
		}
		if !IsValidSHA1Thumbprint(v.Thumbprint) {
			t.Fatalf("expected 40-char hex thumbprint, got %q", v.Thumbprint)
		}
	}

	// 2. Reject cert outside <SLPRESS_HOME>.
	home := filepath.Join(t.TempDir(), "sleek-home")
	paths, _ := writeTestRootCert(t, home, validPEM)
	outside := filepath.Join(t.TempDir(), "root.crt")
	_ = os.WriteFile(outside, validPEM, 0o600)
	if _, err := ValidateLocalCACert(paths, outside, now); err == nil {
		t.Fatalf("expected cert outside SLPRESS_HOME to be rejected")
	}

	// 3. Reject non-CA leaf cert.
	leafPEM, _, _ := makeTestCertPEM(t, "Caddy Local Authority - 2026 ECC Root", false, x509.KeyUsageDigitalSignature, now.Add(-time.Hour), now.Add(time.Hour), nil, nil)
	pLeaf, cLeaf := writeTestRootCert(t, filepath.Join(t.TempDir(), "leaf"), leafPEM)
	if _, err := ValidateLocalCACert(pLeaf, cLeaf, now); err == nil {
		t.Fatalf("expected non-CA leaf cert to be rejected")
	}

	// 4. Reject CA missing KeyUsageCertSign.
	noSignPEM, _, _ := makeTestCertPEM(t, "Caddy Local Authority - 2026 ECC Root", true, x509.KeyUsageDigitalSignature, now.Add(-time.Hour), now.Add(time.Hour), nil, nil)
	pNoSign, cNoSign := writeTestRootCert(t, filepath.Join(t.TempDir(), "nosign"), noSignPEM)
	if _, err := ValidateLocalCACert(pNoSign, cNoSign, now); err == nil {
		t.Fatalf("expected CA without KeyUsageCertSign to be rejected")
	}

	// 5. Reject non-self-signed CA (issued by a different CA).
	interPEM, _, _ := makeTestCertPEM(t, "Caddy Local Authority - Intermediate", true, x509.KeyUsageCertSign, now.Add(-time.Hour), now.Add(time.Hour), caCert, caKey)
	pInter, cInter := writeTestRootCert(t, filepath.Join(t.TempDir(), "inter"), interPEM)
	if _, err := ValidateLocalCACert(pInter, cInter, now); err == nil {
		t.Fatalf("expected non-self-signed CA to be rejected")
	}

	// 6. Reject not-yet-valid (NotBefore in future) and expired (NotAfter in past) for trust,
	//    but ALLOW expired SleekLocal CA during removal so old CAs can still be cleanly uninstalled.
	futurePEM, _, _ := makeTestCertPEM(t, "Caddy Local Authority - 2026 ECC Root", true, x509.KeyUsageCertSign, now.Add(2*time.Hour), now.Add(24*time.Hour), nil, nil)
	pFut, cFut := writeTestRootCert(t, filepath.Join(t.TempDir(), "future"), futurePEM)
	if _, err := ValidateLocalCACert(pFut, cFut, now); err == nil {
		t.Fatalf("expected NotBefore-in-future CA to be rejected")
	}

	expiredPEM, _, _ := makeTestCertPEM(t, "Caddy Local Authority - 2020 ECC Root", true, x509.KeyUsageCertSign, now.Add(-48*time.Hour), now.Add(-time.Hour), nil, nil)
	pExp, cExp := writeTestRootCert(t, filepath.Join(t.TempDir(), "expired"), expiredPEM)
	if _, err := ValidateLocalCACert(pExp, cExp, now); err == nil {
		t.Fatalf("expected expired CA to be rejected for Trust")
	}
	if _, err := ValidateLocalCACertForRemoval(pExp, cExp); err != nil {
		t.Fatalf("expected expired SleekLocal CA to remain removable: %v", err)
	}

	// 7. Reject unexpected Common Name and corrupt PEM.
	otherPEM, _, _ := makeTestCertPEM(t, "Evil Root CA", true, x509.KeyUsageCertSign, now.Add(-time.Hour), now.Add(time.Hour), nil, nil)
	pOther, cOther := writeTestRootCert(t, filepath.Join(t.TempDir(), "other"), otherPEM)
	if _, err := ValidateLocalCACert(pOther, cOther, now); err == nil {
		t.Fatalf("expected non-Caddy CN to be rejected")
	}
	pBad, cBad := writeTestRootCert(t, filepath.Join(t.TempDir(), "badpem"), []byte("not pem data"))
	if _, err := ValidateLocalCACert(pBad, cBad, now); err == nil {
		t.Fatalf("expected corrupt PEM to be rejected")
	}
}

func TestHelperEchoWinArgs(t *testing.T) {
	if os.Getenv("SLEEK_ECHO_ARGS_HELPER") != "1" {
		return
	}
	idx := -1
	for i, a := range os.Args {
		if a == "--" {
			idx = i + 1
			break
		}
	}
	if idx < 0 {
		t.Fatalf("missing -- separator in os.Args: %v", os.Args)
	}
	raw, _ := json.Marshal(os.Args[idx:])
	os.Stdout.Write(raw)
	os.Exit(0)
}

func TestJoinWindowsArgsSubprocessRoundTrip(t *testing.T) {
	if _, err := JoinWindowsArgs([]string{"bad\narg"}); err == nil {
		t.Fatalf("expected newline in argument to be rejected")
	}
	if _, err := JoinWindowsArgs([]string{"bad\x00arg"}); err == nil {
		t.Fatalf("expected NUL in argument to be rejected")
	}

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	wantArgs := []string{
		"--trust-ca-home",
		`D:\Sleek's $Test;1\Sîtés café 日本語`,
		"--expected-thumbprint",
		"2f5b685f95a78782cd35028662516cf1dcfd1ed3",
	}
	allArgs := append([]string{"-test.run=^TestHelperEchoWinArgs$", "--"}, wantArgs...)
	joined, err := JoinWindowsArgs(allArgs)
	if err != nil {
		t.Fatalf("JoinWindowsArgs: %v", err)
	}

	cmd := exec.Command(selfExe)
	cmd.Env = append(os.Environ(), "SLEEK_ECHO_ARGS_HELPER=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		CmdLine:    syscall.EscapeArg(selfExe) + " " + joined,
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helper subprocess failed: %v", err)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal helper args (%q): %v", string(out), err)
	}
	if len(got) != len(wantArgs) {
		t.Fatalf("arg count mismatch: got %v, want %v", got, wantArgs)
	}
	for i := range wantArgs {
		if got[i] != wantArgs[i] {
			t.Fatalf("arg[%d] mismatch: got %q, want %q", i, got[i], wantArgs[i])
		}
	}
}

type fakeCertStore struct {
	machine         map[string]bool
	user            map[string]bool
	requireAdminAdd bool
	requireAdminDel bool
	elevatedNow     bool
	containsErr     error
	userDeleteCalls int
}

func (f *fakeCertStore) Contains(ctx context.Context, scope CertStoreScope, thumb string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if f.containsErr != nil {
		return false, f.containsErr
	}
	thumb = strings.ToLower(thumb)
	if scope == StoreCurrentUser {
		return f.user[thumb], nil
	}
	return f.machine[thumb], nil
}

func (f *fakeCertStore) AddDER(ctx context.Context, scope CertStoreScope, derBytes []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if scope == StoreLocalMachine && f.requireAdminAdd && !f.elevatedNow {
		return errors.New("access denied")
	}
	cert, err := x509.ParseCertificate(derBytes)
	if err != nil {
		return err
	}
	sum := sha1.Sum(cert.Raw)
	thumb := strings.ToLower(hex.EncodeToString(sum[:]))
	if scope == StoreCurrentUser {
		f.user[thumb] = true
	} else {
		f.machine[thumb] = true
	}
	return nil
}

func (f *fakeCertStore) Delete(ctx context.Context, scope CertStoreScope, thumb string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	thumb = strings.ToLower(thumb)
	if scope == StoreCurrentUser {
		f.userDeleteCalls++
	}
	if scope == StoreLocalMachine && f.requireAdminDel && !f.elevatedNow {
		return errors.New("access denied")
	}
	if scope == StoreCurrentUser {
		delete(f.user, thumb)
	} else {
		delete(f.machine, thumb)
	}
	return nil
}

func TestTrustAndUninstallLocalCA_StoresAndElevationOutcomes(t *testing.T) {
	now := time.Now()
	validPEM, _, _ := makeTestCertPEM(
		t,
		"Caddy Local Authority - 2026 ECC Root",
		true,
		x509.KeyUsageCertSign|x509.KeyUsageCRLSign,
		now.Add(-time.Hour),
		now.Add(24*time.Hour),
		nil, nil,
	)
	home := filepath.Join(t.TempDir(), "Sleek's $Home;1")
	paths, rootCert := writeTestRootCert(t, home, validPEM)
	validated, err := ValidateLocalCACert(paths, rootCert, now)
	if err != nil {
		t.Fatalf("ValidateLocalCACert: %v", err)
	}
	thumb := validated.Thumbprint

	const (
		unrelatedMachineThumb = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		unrelatedUserThumb    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	store := &fakeCertStore{
		machine:         map[string]bool{unrelatedMachineThumb: true},
		user:            map[string]bool{unrelatedUserThumb: true},
		requireAdminAdd: true,
		requireAdminDel: true,
	}

	origStore := certStoreOps
	origElevate := runElevatedProcess
	origFindSleek := findSiblingSleekExe
	t.Cleanup(func() {
		certStoreOps = origStore
		runElevatedProcess = origElevate
		findSiblingSleekExe = origFindSleek
	})
	certStoreOps = store
	findSiblingSleekExe = func() string { return `D:\SleekLocal\slpress.exe` }

	// 1. TrustLocalCA -> UAC Cancelled.
	runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
		return ErrUACCancelled
	}
	if trusted, warn := TrustLocalCA(context.Background(), paths); trusted || !strings.Contains(warn, "UAC cancelled") || !strings.Contains(warn, thumb) {
		t.Fatalf("expected UAC cancel warning with thumbprint, got trusted=%v warn=%q", trusted, warn)
	}

	// 2. TrustLocalCA -> Timeout.
	runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
		return ErrElevationTimeout
	}
	if trusted, warn := TrustLocalCA(context.Background(), paths); trusted || !strings.Contains(warn, "Timed out") {
		t.Fatalf("expected timeout warning, got trusted=%v warn=%q", trusted, warn)
	}

	// 3. TrustLocalCA -> Missing process handle.
	runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
		return ErrElevationNoProcessHandle
	}
	if trusted, warn := TrustLocalCA(context.Background(), paths); trusted || !strings.Contains(warn, "process handle") {
		t.Fatalf("expected missing handle warning, got trusted=%v warn=%q", trusted, warn)
	}

	// 4. TrustLocalCA -> UAC Approved via `_elevate-net` helper.
	elevCalls := 0
	runElevatedProcess = func(ctx context.Context, _ string, args []string) error {
		elevCalls++
		store.elevatedNow = true
		defer func() { store.elevatedNow = false }()
		if len(args) != 5 || args[0] != "_elevate-net" || args[1] != "--trust-ca-home" || args[3] != "--expected-thumbprint" {
			t.Fatalf("unexpected elevate args: %v", args)
		}
		return ExecuteElevatedNetHelper(ctx, ElevateNetOptions{
			TrustCAHome:        args[2],
			ExpectedThumbprint: args[4],
		})
	}
	if trusted, warn := TrustLocalCA(context.Background(), paths); !trusted || warn != "" {
		t.Fatalf("expected approved TrustLocalCA to succeed, got trusted=%v warn=%q", trusted, warn)
	}
	if !store.machine[thumb] || !store.machine[unrelatedMachineThumb] {
		t.Fatalf("expected SleekLocal and unrelated root certs in LocalMachine store: %+v", store.machine)
	}

	// 5. TrustLocalCA when already trusted -> 0 UAC calls!
	if trusted, warn := TrustLocalCA(context.Background(), paths); !trusted || warn != "" || elevCalls != 1 {
		t.Fatalf("expected already-trusted fast path with 0 extra UAC calls, got trusted=%v warn=%q calls=%d", trusted, warn, elevCalls)
	}

	// Also seed CurrentUser copy to verify dual-store cleanup!
	store.user[thumb] = true

	// 6. Non-interactive UninstallLocalCA (allowElevate=false) -> MUST skip CurrentUser deletion (M4)
	//    and leave LocalMachine untouched, failing closed with HUMAN_CONFIRM_REQUIRED and both certutil commands!
	store.userDeleteCalls = 0
	removed, _, uErr := UninstallLocalCA(context.Background(), paths, false)
	if removed || uErr == nil {
		t.Fatalf("expected non-admin UninstallLocalCA to fail when cert is still trusted, got removed=%v err=%v", removed, uErr)
	}
	var apiErr *ipc.APIError
	if !errors.As(uErr, &apiErr) || apiErr.Code != ipc.CodeHumanConfirmRequired ||
		!strings.Contains(apiErr.Message, thumb) ||
		!strings.Contains(apiErr.Hint, "certutil.exe -delstore Root "+thumb) ||
		!strings.Contains(apiErr.Hint, "certutil.exe -user -delstore Root "+thumb) {
		t.Fatalf("unexpected non-admin UninstallLocalCA error: %v", uErr)
	}
	if store.userDeleteCalls != 0 || !store.user[thumb] {
		t.Fatalf("expected CurrentUser deletion skipped when allowElevate=false (M4), calls=%d present=%v", store.userDeleteCalls, store.user[thumb])
	}
	if !store.user[unrelatedUserThumb] || !store.machine[unrelatedMachineThumb] {
		t.Fatalf("unrelated root certificates MUST remain untouched!")
	}

	// 7. UninstallLocalCA with UAC cancelled -> refuses to report removed=true!
	runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
		return ErrUACCancelled
	}
	if removed, _, uErr := UninstallLocalCA(context.Background(), paths, true); removed || uErr == nil || !strings.Contains(uErr.Error(), "UAC was cancelled") {
		t.Fatalf("expected UAC-cancelled UninstallLocalCA failure, got removed=%v err=%v", removed, uErr)
	}

	// 8. UninstallLocalCA with UAC approved -> removes exact thumbprint from LocalMachine, preserves unrelated certs!
	store.user[thumb] = true
	runElevatedProcess = func(ctx context.Context, _ string, args []string) error {
		store.elevatedNow = true
		defer func() { store.elevatedNow = false }()
		if len(args) != 3 || args[0] != "_elevate-net" || args[1] != "--untrust-ca-thumbprint" {
			t.Fatalf("unexpected untrust elevate args: %v", args)
		}
		return ExecuteElevatedNetHelper(ctx, ElevateNetOptions{
			UntrustCAThumbprint: args[2],
		})
	}
	removed, msg, uErr := UninstallLocalCA(context.Background(), paths, true)
	if !removed || uErr != nil || !strings.Contains(msg, thumb) {
		t.Fatalf("expected approved UninstallLocalCA success, got removed=%v msg=%q err=%v", removed, msg, uErr)
	}
	if store.machine[thumb] || store.user[thumb] {
		t.Fatalf("expected SleekLocal thumbprint completely absent from both stores")
	}
	if !store.machine[unrelatedMachineThumb] || !store.user[unrelatedUserThumb] {
		t.Fatalf("unrelated root certificates MUST survive exact-thumbprint removal!")
	}

	// 9. ExecuteElevatedNetHelper security boundary checks.
	if err := ExecuteElevatedNetHelper(context.Background(), ElevateNetOptions{}); err == nil {
		t.Fatalf("expected empty ExecuteElevatedNetHelper to fail")
	}
	if err := ExecuteElevatedNetHelper(context.Background(), ElevateNetOptions{HostsAdd: "evil.com"}); err == nil {
		t.Fatalf("expected invalid domain to be rejected")
	}
	if err := ExecuteElevatedNetHelper(context.Background(), ElevateNetOptions{TrustCAHome: home, ExpectedThumbprint: "0000000000000000000000000000000000000000"}); err == nil {
		t.Fatalf("expected mismatched thumbprint to be rejected")
	}
	if err := ExecuteElevatedNetHelper(context.Background(), ElevateNetOptions{UntrustCAThumbprint: "not-a-thumbprint"}); err == nil {
		t.Fatalf("expected invalid untrust thumbprint to be rejected")
	}
}

func TestUninstallLocalCA_FailClosedOnExpiredContextAndStoreError(t *testing.T) {
	now := time.Now()
	validPEM, _, _ := makeTestCertPEM(
		t,
		"Caddy Local Authority - 2026 ECC Root",
		true,
		x509.KeyUsageCertSign|x509.KeyUsageCRLSign,
		now.Add(-time.Hour),
		now.Add(24*time.Hour),
		nil, nil,
	)
	home := filepath.Join(t.TempDir(), "sleek-m1")
	paths, rootCert := writeTestRootCert(t, home, validPEM)
	validated, err := ValidateLocalCACert(paths, rootCert, now)
	if err != nil {
		t.Fatalf("ValidateLocalCACert: %v", err)
	}
	thumb := validated.Thumbprint

	origStore := certStoreOps
	origElevate := runElevatedProcess
	origFindSleek := findSiblingSleekExe
	t.Cleanup(func() {
		certStoreOps = origStore
		runElevatedProcess = origElevate
		findSiblingSleekExe = origFindSleek
	})
	findSiblingSleekExe = func() string { return `D:\SleekLocal\slpress.exe` }

	t.Run("M1a_context_already_expired_before_UninstallLocalCA", func(t *testing.T) {
		store := &fakeCertStore{
			machine:         map[string]bool{thumb: true},
			user:            map[string]bool{},
			requireAdminDel: true,
		}
		certStoreOps = store
		elevCalls := 0
		runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
			elevCalls++
			return ErrElevationTimeout
		}

		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		removed, msg, uErr := UninstallLocalCA(expiredCtx, paths, true)
		if removed || uErr == nil {
			t.Fatalf("M1a regression: expired context MUST fail closed, got removed=%v msg=%q err=%v", removed, msg, uErr)
		}
		if !store.machine[thumb] {
			t.Fatalf("expected cert still present in LocalMachine store")
		}
		if elevCalls != 0 {
			t.Fatalf("expected no elevation attempt on already-expired context, got %d", elevCalls)
		}
	})

	t.Run("M1b_context_expires_while_waiting_on_UAC_then_cancelled", func(t *testing.T) {
		store := &fakeCertStore{
			machine:         map[string]bool{thumb: true},
			user:            map[string]bool{},
			requireAdminDel: true,
		}
		certStoreOps = store

		ctx, cancel := context.WithCancel(context.Background())
		runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
			// Simulate caller context expiring while the UAC dialog is open, then user presses No.
			cancel()
			return ErrUACCancelled
		}

		removed, msg, uErr := UninstallLocalCA(ctx, paths, true)
		if removed || uErr == nil {
			t.Fatalf("M1b regression: UAC cancel after context expiry MUST fail closed, got removed=%v msg=%q err=%v", removed, msg, uErr)
		}
		if !store.machine[thumb] {
			t.Fatalf("expected cert still present in LocalMachine store")
		}
		if !strings.Contains(uErr.Error(), "UAC was cancelled") {
			t.Fatalf("expected UAC cancelled error, got: %v", uErr)
		}
	})

	t.Run("M1c_store_contains_error_never_reports_absent_or_removed", func(t *testing.T) {
		store := &fakeCertStore{
			machine:         map[string]bool{thumb: true},
			user:            map[string]bool{},
			requireAdminDel: true,
			containsErr:     errors.New("certutil failed with 0x80070005"),
		}
		certStoreOps = store
		runElevatedProcess = func(_ context.Context, _ string, _ []string) error {
			return nil
		}

		removed, msg, uErr := UninstallLocalCA(context.Background(), paths, false)
		if removed || uErr == nil {
			t.Fatalf("M1c regression: Contains error MUST fail closed, got removed=%v msg=%q err=%v", removed, msg, uErr)
		}
	})

	t.Run("M4_headless_skips_CurrentUser_deletion_and_gives_manual_command", func(t *testing.T) {
		store := &fakeCertStore{
			machine:         map[string]bool{},
			user:            map[string]bool{thumb: true},
			requireAdminDel: true,
		}
		certStoreOps = store

		removed, msg, uErr := UninstallLocalCA(context.Background(), paths, false)
		if removed || uErr == nil {
			t.Fatalf("M4 regression: CurrentUser removal with allowElevate=false MUST fail closed, got removed=%v msg=%q err=%v", removed, msg, uErr)
		}
		if store.userDeleteCalls != 0 || !store.user[thumb] {
			t.Fatalf("M4 regression: CurrentUser Delete must NOT be called when allowElevate=false (calls=%d present=%v)", store.userDeleteCalls, store.user[thumb])
		}
		var apiErr *ipc.APIError
		if !errors.As(uErr, &apiErr) || apiErr.Code != ipc.CodeHumanConfirmRequired || !strings.Contains(apiErr.Hint, "certutil.exe -user -delstore Root "+thumb) {
			t.Fatalf("expected HUMAN_CONFIRM_REQUIRED with certutil -user command, got %v", uErr)
		}
	})
}

func TestCrypt32InMemoryAddAndVerifiedDelete(t *testing.T) {
	// Verify L3: systemCertutilPath resolves an absolute System32 path.
	certutilPath, err := systemCertutilPath()
	if err != nil {
		t.Fatalf("systemCertutilPath: %v", err)
	}
	if !filepath.IsAbs(certutilPath) || !strings.EqualFold(filepath.Base(certutilPath), "certutil.exe") {
		t.Fatalf("unexpected systemCertutilPath: %q", certutilPath)
	}
	if _, err := os.Stat(certutilPath); err != nil {
		t.Fatalf("expected certutil.exe at %q: %v", certutilPath, err)
	}

	// Verify L1 & L2 against an ephemeral RAM-only Windows CERT_STORE_PROV_MEMORY store
	// (zero side effects on LocalMachine\Root or CurrentUser\Root).
	memStore, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_MEMORY,
		0,
		0,
		0,
		0,
	)
	if err != nil {
		t.Fatalf("CertOpenStore(MEMORY): %v", err)
	}
	defer windows.CertCloseStore(memStore, 0)

	now := time.Now()
	_, caddyCert, _ := makeTestCertPEM(
		t,
		"Caddy Local Authority - 2026 ECC Root",
		true,
		x509.KeyUsageCertSign|x509.KeyUsageCRLSign,
		now.Add(-time.Hour),
		now.Add(24*time.Hour),
		nil, nil,
	)
	_, corpCert, _ := makeTestCertPEM(
		t,
		"Corporate Inspection Root CA",
		true,
		x509.KeyUsageCertSign|x509.KeyUsageCRLSign,
		now.Add(-time.Hour),
		now.Add(24*time.Hour),
		nil, nil,
	)

	caddySum := sha1.Sum(caddyCert.Raw)
	caddyThumb := strings.ToLower(hex.EncodeToString(caddySum[:]))
	corpSum := sha1.Sum(corpCert.Raw)
	corpThumb := strings.ToLower(hex.EncodeToString(corpSum[:]))

	// L2: In-process DER import without re-reading disk.
	if err := addEncodedCertToStore(memStore, caddyCert.Raw); err != nil {
		t.Fatalf("addEncodedCertToStore(caddy): %v", err)
	}
	if err := addEncodedCertToStore(memStore, corpCert.Raw); err != nil {
		t.Fatalf("addEncodedCertToStore(corp): %v", err)
	}

	// L1: Must REFUSE to delete non-SleekLocal Press Root CA even when given its exact SHA-1 thumbprint!
	if err := deleteVerifiedCertFromStore(memStore, corpThumb); err == nil {
		t.Fatalf("L1 regression: deleteVerifiedCertFromStore MUST refuse non-Caddy root CA")
	}

	// Verify corporate cert is still in memStore.
	corpBlob := windows.CryptDataBlob{Size: uint32(len(corpSum)), Data: &corpSum[0]}
	foundCorp, err := windows.CertFindCertificateInStore(
		memStore,
		windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
		0,
		windows.CERT_FIND_SHA1_HASH,
		unsafe.Pointer(&corpBlob),
		nil,
	)
	if err != nil || foundCorp == nil {
		t.Fatalf("expected corporate cert to remain untouched in memory store, err=%v", err)
	}
	_ = windows.CertFreeCertificateContext(foundCorp)

	// L1: Must cleanly delete the verified Caddy Local Authority root CA.
	if err := deleteVerifiedCertFromStore(memStore, caddyThumb); err != nil {
		t.Fatalf("deleteVerifiedCertFromStore(caddy): %v", err)
	}
	caddyBlob := windows.CryptDataBlob{Size: uint32(len(caddySum)), Data: &caddySum[0]}
	foundCaddy, findErr := windows.CertFindCertificateInStore(
		memStore,
		windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
		0,
		windows.CERT_FIND_SHA1_HASH,
		unsafe.Pointer(&caddyBlob),
		nil,
	)
	if foundCaddy != nil {
		_ = windows.CertFreeCertificateContext(foundCaddy)
		t.Fatalf("expected Caddy root CA to be deleted from memory store")
	}
	if !errors.Is(findErr, windows.Errno(windows.CRYPT_E_NOT_FOUND)) {
		t.Fatalf("expected CRYPT_E_NOT_FOUND after delete, got %v", findErr)
	}
}

func TestHelperShortChildExit(t *testing.T) {
	if os.Getenv("SLEEK_SHORT_CHILD_HELPER") != "1" {
		return
	}
	time.Sleep(200 * time.Millisecond)
	os.Exit(0)
}

func TestDefaultRunElevatedProcess_WaitsForChildAfterPreUACTimeout(t *testing.T) {
	origShellExec := shellExecuteExFn
	origChildTimeout := defaultElevatedChildTimeout
	t.Cleanup(func() {
		shellExecuteExFn = origShellExec
		defaultElevatedChildTimeout = origChildTimeout
	})

	// 1. Pre-UAC already-expired context MUST fail fast before invoking ShellExecuteExW.
	called := false
	shellExecuteExFn = func(_ *shellExecuteInfoW) (bool, error) {
		called = true
		return true, nil
	}
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	if err := defaultRunElevatedProcess(expiredCtx, `C:\Windows\System32\certutil.exe`, []string{"-?"}); !errors.Is(err, ErrElevationTimeout) {
		t.Fatalf("expected ErrElevationTimeout for pre-expired ctx, got %v", err)
	}
	if called {
		t.Fatalf("expected ShellExecuteExW not to be called on pre-expired context")
	}

	// 2. Context expires while user is reading the UAC prompt, then user approves and child launches.
	//    defaultRunElevatedProcess MUST wait for the launched child using a fresh post-UAC deadline!
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	defaultElevatedChildTimeout = 10 * time.Second

	var spawnedCmd *exec.Cmd
	t.Cleanup(func() {
		if spawnedCmd != nil && spawnedCmd.Process != nil {
			_ = spawnedCmd.Wait()
		}
	})

	uacCtx, cancelUAC := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelUAC()

	shellExecuteExFn = func(sei *shellExecuteInfoW) (bool, error) {
		// Simulate user approving UAC AFTER uacCtx has already expired.
		time.Sleep(90 * time.Millisecond)
		cmd := exec.Command(selfExe, "-test.run=^TestHelperShortChildExit$")
		cmd.Env = append(os.Environ(), "SLEEK_SHORT_CHILD_HELPER=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := cmd.Start(); err != nil {
			return false, err
		}
		spawnedCmd = cmd
		h, openErr := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
		if openErr != nil {
			return false, openErr
		}
		sei.hProcess = h
		return true, nil
	}

	if err := defaultRunElevatedProcess(uacCtx, selfExe, []string{"-test.run=^TestHelperShortChildExit$"}); err != nil {
		t.Fatalf("expected defaultRunElevatedProcess to wait for just-launched child after pre-UAC ctx expiry, got: %v", err)
	}
}
