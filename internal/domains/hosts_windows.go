//go:build windows

package domains

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"golang.org/x/sys/windows"
)

func configPathsForElevation(home string) config.Paths {
	return config.NewPaths(home)
}

const (
	HostsBeginMarker = "# BEGIN SleekLocal Press"
	HostsEndMarker   = "# END SleekLocal Press"

	// DefaultWindowsHostsPath is the standard Windows hosts file location.
	DefaultWindowsHostsPath = `C:\Windows\System32\drivers\etc\hosts`

	// LocalCAWarningText is displayed once in plain English when enabling opt-in local HTTPS.
	LocalCAWarningText = "SleekLocal Press installs a local-only Root CA in your Windows trust store (private key stored strictly inside <SLPRESS_HOME>\\services\\caddy\\data with user-only permissions) so https://*.test sites work without browser warnings. You can remove it anytime with `slpress uninstall-ca`."
)

// ParseManagedHosts extracts the domain -> IP entries inside `# BEGIN SleekLocal Press` / `# END SleekLocal Press`.
func ParseManagedHosts(content string) map[string]string {
	out := make(map[string]string)
	inBlock := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == HostsBeginMarker {
			inBlock = true
			continue
		}
		if trimmed == HostsEndMarker {
			inBlock = false
			continue
		}
		if !inBlock || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 2 {
			ip := fields[0]
			for _, host := range fields[1:] {
				out[strings.ToLower(host)] = ip
			}
		}
	}
	return out
}

// RenderHostsWithManagedBlock strictly updates ONLY content between `# BEGIN SleekLocal Press` and `# END SleekLocal Press`,
// preserving all user lines outside those markers verbatim. When entries is empty, removes the managed block cleanly.
func RenderHostsWithManagedBlock(existing string, entries map[string]string) string {
	lineEnding := "\r\n"
	if !strings.Contains(existing, "\r\n") && strings.Contains(existing, "\n") {
		lineEnding = "\n"
	}

	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var preserved []string
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == HostsBeginMarker {
			inBlock = true
			continue
		}
		if trimmed == HostsEndMarker {
			inBlock = false
			continue
		}
		if !inBlock {
			preserved = append(preserved, line)
		}
	}

	// Trim excess trailing blank lines while preserving user formatting.
	for len(preserved) > 0 && strings.TrimSpace(preserved[len(preserved)-1]) == "" {
		preserved = preserved[:len(preserved)-1]
	}

	if len(entries) > 0 {
		domains := make([]string, 0, len(entries))
		for d := range entries {
			d = strings.ToLower(strings.TrimSpace(d))
			if d != "" {
				domains = append(domains, d)
			}
		}
		sort.Strings(domains)
		if len(preserved) > 0 {
			preserved = append(preserved, "")
		}
		preserved = append(preserved, HostsBeginMarker)
		for _, d := range domains {
			ip := entries[d]
			if ip == "" {
				ip = "127.0.0.1"
			}
			preserved = append(preserved, fmt.Sprintf("%s %s", ip, d))
		}
		preserved = append(preserved, HostsEndMarker)
	}

	if len(preserved) == 0 {
		return ""
	}
	return strings.Join(preserved, lineEnding) + lineEnding
}

// UpdateHostsEntry adds or removes domain inside `# BEGIN SleekLocal Press` / `# END SleekLocal Press` in hostsPath.
// If hostsPath is the system hosts file and cannot be written directly (non-elevated process),
// it invokes the constrained native elevated helper via ShellExecuteExW unless allowElevate is false.
func UpdateHostsEntry(hostsPath, domain string, add bool, tmpDir string, allowElevate bool) error {
	if hostsPath == "" {
		hostsPath = DefaultWindowsHostsPath
	}
	existingBytes, err := os.ReadFile(hostsPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read hosts file %s: %w", hostsPath, err)
	}
	existing := string(existingBytes)
	managed := ParseManagedHosts(existing)
	key := strings.ToLower(strings.TrimSpace(domain))
	if add {
		if key != "" {
			managed[key] = "127.0.0.1"
		}
	} else {
		delete(managed, key)
	}
	updated := RenderHostsWithManagedBlock(existing, managed)
	if updated == existing {
		return nil
	}
	var elevArgs []string
	if key != "" {
		if add {
			elevArgs = []string{"_elevate-net", "--hosts-add", key}
		} else {
			elevArgs = []string{"_elevate-net", "--hosts-remove", key}
		}
	}
	return writeHostsContent(hostsPath, []byte(updated), elevArgs, allowElevate)
}

// RemoveAllManagedHosts removes the entire `# BEGIN SleekLocal Press` / `# END SleekLocal Press` block from hostsPath.
func RemoveAllManagedHosts(hostsPath, tmpDir string, allowElevate bool) (bool, error) {
	if hostsPath == "" {
		hostsPath = DefaultWindowsHostsPath
	}
	existingBytes, err := os.ReadFile(hostsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read hosts file %s: %w", hostsPath, err)
	}
	existing := string(existingBytes)
	if !strings.Contains(existing, HostsBeginMarker) {
		return false, nil
	}
	updated := RenderHostsWithManagedBlock(existing, nil)
	if err := writeHostsContent(hostsPath, []byte(updated), []string{"_elevate-net", "--hosts-clean"}, allowElevate); err != nil {
		return false, err
	}
	return true, nil
}

func writeHostsContent(hostsPath string, content []byte, elevArgs []string, allowElevate bool) error {
	if err := os.WriteFile(hostsPath, content, 0o644); err == nil {
		return nil
	} else if !allowElevate {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Administrator permission is required to edit %s.", hostsPath),
			"Re-run from an elevated terminal or approve the Windows UAC prompt when switching to .test HTTPS.",
			false,
		)
	}

	// Only elevate for the canonical Windows hosts file via the strictly constrained `_elevate-net` helper.
	if !strings.EqualFold(filepath.Clean(hostsPath), filepath.Clean(DefaultWindowsHostsPath)) || len(elevArgs) == 0 {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Could not write hosts file %s directly.", hostsPath),
			"Ensure write permissions on the hosts file or run from an elevated terminal.",
			false,
		)
	}
	sleekExe := findSiblingSleekExe()
	if sleekExe == "" {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Administrator permission is required to update %s (slpress.exe elevation helper not found next to binary).", hostsPath),
			"Run from an Administrator terminal or keep slpress.exe alongside slpressd.exe.",
			false,
		)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	elevErr := runElevatedProcess(ctx, sleekExe, elevArgs)

	// Always verify whether the hosts update actually took effect (even after a wait timeout).
	after, readErr := os.ReadFile(hostsPath)
	if readErr == nil && bytes.Equal(after, content) {
		return nil
	}

	if errors.Is(elevErr, ErrUACCancelled) {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Could not update %s (Windows UAC prompt was cancelled).", hostsPath),
			"Approve the UAC prompt or run from an Administrator terminal to manage .test HTTPS domains.",
			false,
		)
	}
	if errors.Is(elevErr, ErrElevationTimeout) {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Timed out waiting to update %s (the elevated helper may still be running).", hostsPath),
			"Verify your Windows hosts file and retry `slpress domain <slug> --https` if needed.",
			false,
		)
	}
	if elevErr != nil {
		return ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Could not update %s (%v).", hostsPath, elevErr),
			"Approve the UAC prompt or run from an Administrator terminal to manage .test HTTPS domains.",
			false,
		)
	}
	return ipc.NewError(
		ipc.CodeHumanConfirmRequired,
		fmt.Sprintf("Hosts file %s was not updated (Administrator permission required).", hostsPath),
		"Run `slpress domain <slug> --https` from an elevated terminal or approve the UAC prompt.",
		false,
	)
}

// ChooseHTTPSPort returns 443 if free (or already owned by SleekLocal Press's Caddy), otherwise permanent fallback 8443.
func ChooseHTTPSPort(caddyOwns443 bool) (port int, fallbackReason string, err error) {
	if caddyOwns443 || supervisor.IsLocalPortFree(443) {
		return 443, "", nil
	}
	owner443 := supervisor.DescribePortOwner(443)
	if supervisor.IsLocalPortFree(8443) {
		return 8443, fmt.Sprintf("Port 443 is occupied by %s; permanently pinned HTTPS to :8443 in sleek.site.toml.", owner443), nil
	}
	owner8443 := supervisor.DescribePortOwner(8443)
	return 0, "", ipc.NewError(
		ipc.CodePortInUse,
		fmt.Sprintf("Both port 443 (%s) and fallback port 8443 (%s) are in use.", owner443, owner8443),
		"Stop the conflicting service on port 443 or 8443, or use default zero-admin port mode (`--port`).",
		false,
	)
}

// BuildPrettyDomain validates `<slug>.test` or `<slug>.local` (default `.test`).
func BuildPrettyDomain(slug, tld string) (string, error) {
	if err := config.ValidateSlug(slug); err != nil {
		return "", err
	}
	tld = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(tld), "."))
	if tld == "" {
		tld = "test"
	}
	if tld != "test" && tld != "local" {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported domain TLD %q (supported: test, local).", tld),
			"Use `--tld test` (default, avoids Windows mDNS lag) or `--tld local`.",
			false,
		)
	}
	return slug + "." + tld, nil
}

// ValidateManagedDomain strictly validates a full `<slug>.test` or `<slug>.local` hostname.
func ValidateManagedDomain(domain string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	parts := strings.Split(d, ".")
	if len(parts) != 2 {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid managed domain %q (expected <slug>.test or <slug>.local).", domain),
			"Use a single-label site slug with `.test` or `.local`.",
			false,
		)
	}
	return BuildPrettyDomain(parts[0], parts[1])
}

// ConsumeOneTimeCAWarning returns the plain-English CA trust notice on the first HTTPS opt-in and records a marker.
func ConsumeOneTimeCAWarning(paths config.Paths) string {
	if _, err := os.Stat(paths.CAWarningShownFile); err == nil {
		return ""
	}
	_ = os.MkdirAll(filepath.Dir(paths.CAWarningShownFile), 0o700)
	_ = os.WriteFile(paths.CAWarningShownFile, []byte("shown\n"), 0o600)
	return LocalCAWarningText
}

// LocalCARootCertPath returns the path to Caddy's local PKI Root CA certificate inside <SLPRESS_HOME>.
func LocalCARootCertPath(paths config.Paths) string {
	return filepath.Join(paths.CaddyDataDir, "pki", "authorities", "local", "root.crt")
}

// IsValidSHA1Thumbprint reports whether thumb is strictly a 40-character hexadecimal SHA-1 digest.
func IsValidSHA1Thumbprint(thumb string) bool {
	if len(thumb) != 40 {
		return false
	}
	for i := 0; i < len(thumb); i++ {
		c := thumb[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ValidatedCACert holds the verified canonical path, X.509 identity metadata, DER bytes,
// and exact SHA-1 thumbprint of SleekLocal Press's local Caddy Root CA certificate.
type ValidatedCACert struct {
	CanonicalPath string
	Thumbprint    string
	CommonName    string
	NotBefore     time.Time
	NotAfter      time.Time
	RawDER        []byte
	RawPEM        []byte
}

// ValidateLocalCACert strictly validates that certPath is:
//  1. Located at the canonical `<SLPRESS_HOME>\services\caddy\data\pki\authorities\local\root.crt` path
//     (canonicalized via filepath.Abs + filepath.EvalSymlinks; note: Go >= 1.23 EvalSymlinks resolves symlinks
//     but does not resolve NTFS directory junctions),
//  2. A valid PEM X.509 CA certificate (`BasicConstraintsValid && IsCA && KeyUsageCertSign`),
//  3. Validly self-signed (`Subject == Issuer` and cryptographic `CheckSignatureFrom(cert) == nil`),
//  4. Currently within its complete validity window (`NotBefore <= now < NotAfter`),
//  5. Bearing Caddy's local authority Common Name as an additional sanity check, and
//  6. Mapped to an exact 40-char lowercase SHA-1 thumbprint.
func ValidateLocalCACert(paths config.Paths, certPath string, now time.Time) (ValidatedCACert, error) {
	return validateLocalCACert(paths, certPath, now, true)
}

// ValidateLocalCACertForRemoval performs all canonical-path, CA-constraint, self-signature, and thumbprint checks
// while allowing expired SleekLocal Press Root CAs to still be cleanly uninstalled from Windows trust stores.
func ValidateLocalCACertForRemoval(paths config.Paths, certPath string) (ValidatedCACert, error) {
	return validateLocalCACert(paths, certPath, time.Now(), false)
}

// verifySleekLocalCACertX509 enforces that an X.509 certificate is a self-signed Caddy Local Authority root CA.
func verifySleekLocalCACertX509(cert *x509.Certificate, label string, now time.Time, enforceValidityWindow bool) error {
	if cert == nil {
		return fmt.Errorf("nil X.509 certificate")
	}
	if !cert.BasicConstraintsValid || !cert.IsCA {
		return fmt.Errorf("certificate %s is not a valid CA (BasicConstraintsValid=%v IsCA=%v)", label, cert.BasicConstraintsValid, cert.IsCA)
	}
	if cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		return fmt.Errorf("certificate %s lacks KeyUsageCertSign", label)
	}
	if cert.Subject.String() != cert.Issuer.String() {
		return fmt.Errorf("certificate %s is not self-issued (subject=%q issuer=%q)", label, cert.Subject.String(), cert.Issuer.String())
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		return fmt.Errorf("certificate self-signature verification failed: %w", err)
	}
	if !strings.HasPrefix(cert.Subject.CommonName, "Caddy Local Authority") {
		return fmt.Errorf("unexpected CA Common Name %q (expected Caddy Local Authority prefix)", cert.Subject.CommonName)
	}
	if enforceValidityWindow {
		if now.Before(cert.NotBefore) {
			return fmt.Errorf("CA certificate is not yet valid (NotBefore=%s)", cert.NotBefore.UTC().Format(time.RFC3339))
		}
		if !now.Before(cert.NotAfter) {
			return fmt.Errorf("CA certificate is expired (NotAfter=%s)", cert.NotAfter.UTC().Format(time.RFC3339))
		}
	}
	return nil
}

func validateLocalCACert(paths config.Paths, certPath string, now time.Time, enforceValidityWindow bool) (ValidatedCACert, error) {
	if strings.TrimSpace(paths.Home) == "" {
		return ValidatedCACert{}, fmt.Errorf("missing SleekLocal Press home path for CA validation")
	}
	if strings.TrimSpace(certPath) == "" {
		return ValidatedCACert{}, fmt.Errorf("missing CA certificate path")
	}

	absHome, err := filepath.Abs(paths.Home)
	if err != nil {
		return ValidatedCACert{}, fmt.Errorf("resolve SleekLocal Press home path: %w", err)
	}
	canonicalHome, err := filepath.EvalSymlinks(absHome)
	if err != nil {
		return ValidatedCACert{}, fmt.Errorf("canonicalize SleekLocal Press home path: %w", err)
	}

	absCert, err := filepath.Abs(certPath)
	if err != nil {
		return ValidatedCACert{}, fmt.Errorf("resolve CA certificate path: %w", err)
	}
	canonicalCert, err := filepath.EvalSymlinks(absCert)
	if err != nil {
		return ValidatedCACert{}, fmt.Errorf("canonicalize CA certificate path: %w", err)
	}

	expectedCanonical := filepath.Clean(LocalCARootCertPath(config.NewPaths(canonicalHome)))
	if !strings.EqualFold(filepath.Clean(canonicalCert), expectedCanonical) {
		return ValidatedCACert{}, fmt.Errorf("CA certificate path %q does not match expected protected path %q", canonicalCert, expectedCanonical)
	}

	fi, err := os.Stat(canonicalCert)
	if err != nil {
		return ValidatedCACert{}, err
	}
	if fi.IsDir() || fi.Size() <= 0 || fi.Size() > 64*1024 {
		return ValidatedCACert{}, fmt.Errorf("unexpected CA certificate file size (%d bytes)", fi.Size())
	}

	raw, err := os.ReadFile(canonicalCert)
	if err != nil {
		return ValidatedCACert{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return ValidatedCACert{}, fmt.Errorf("no PEM CERTIFICATE block in %s", canonicalCert)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ValidatedCACert{}, fmt.Errorf("parse X.509 CA certificate: %w", err)
	}
	if err := verifySleekLocalCACertX509(cert, "in "+canonicalCert, now, enforceValidityWindow); err != nil {
		return ValidatedCACert{}, err
	}

	sum := sha1.Sum(cert.Raw)
	thumb := strings.ToLower(hex.EncodeToString(sum[:]))
	if !IsValidSHA1Thumbprint(thumb) {
		return ValidatedCACert{}, fmt.Errorf("computed invalid CA thumbprint %q", thumb)
	}
	derCopy := append([]byte(nil), cert.Raw...)
	pemCopy := append([]byte(nil), raw...)
	return ValidatedCACert{
		CanonicalPath: expectedCanonical,
		Thumbprint:    thumb,
		CommonName:    cert.Subject.CommonName,
		NotBefore:     cert.NotBefore,
		NotAfter:      cert.NotAfter,
		RawDER:        derCopy,
		RawPEM:        pemCopy,
	}, nil
}

// LocalCARootThumbprint returns the lowercase hex SHA-1 thumbprint of root.crt.
func LocalCARootThumbprint(certPath string) (string, error) {
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("no PEM CERTIFICATE block in %s", certPath)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(cert.Raw)
	return strings.ToLower(hex.EncodeToString(sum[:])), nil
}

// CertStoreScope selects either the Windows LocalMachine or CurrentUser Root certificate store.
type CertStoreScope string

const (
	StoreLocalMachine CertStoreScope = "LocalMachine"
	StoreCurrentUser  CertStoreScope = "CurrentUser"
)

const (
	certutilNTENotFound  uint32 = 0x80090011 // NTE_NOT_FOUND (-2146893807): certutil -verifystore absent exit code
	storeVerifyTimeout          = 15 * time.Second
)

var (
	crypt32DLL                      = windows.NewLazySystemDLL("crypt32.dll")
	procCertAddEncodedCertToStore   = crypt32DLL.NewProc("CertAddEncodedCertificateToStore")
)

// systemCertutilPath resolves `%SystemRoot%\System32\certutil.exe` via GetSystemDirectory()
// so certutil is never looked up via PATH or current working directory (L3).
func systemCertutilPath() (string, error) {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil || strings.TrimSpace(sysDir) == "" {
		return "", fmt.Errorf("resolve Windows System32 directory: %w", err)
	}
	return filepath.Join(sysDir, "certutil.exe"), nil
}

func openSystemRootStore(scope CertStoreScope, readOnly bool) (windows.Handle, error) {
	storeName, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.CERT_STORE_OPEN_EXISTING_FLAG)
	if scope == StoreCurrentUser {
		flags |= windows.CERT_SYSTEM_STORE_CURRENT_USER
	} else {
		flags |= windows.CERT_SYSTEM_STORE_LOCAL_MACHINE
	}
	if readOnly {
		flags |= windows.CERT_STORE_READONLY_FLAG
	}
	store, err := windows.CertOpenStore(
		windows.CERT_STORE_PROV_SYSTEM,
		0,
		0,
		flags,
		uintptr(unsafe.Pointer(storeName)),
	)
	runtime.KeepAlive(storeName)
	if err != nil {
		return 0, fmt.Errorf("open %s\\Root store: %w", scope, err)
	}
	return store, nil
}

// addEncodedCertToStore imports validated DER bytes directly into an open Windows cert store
// without re-reading any file from disk (eliminates TOCTOU file swap on add, L2).
func addEncodedCertToStore(store windows.Handle, derBytes []byte) error {
	if len(derBytes) == 0 {
		return fmt.Errorf("empty DER certificate bytes")
	}
	r1, _, lastErr := procCertAddEncodedCertToStore.Call(
		uintptr(store),
		uintptr(windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING),
		uintptr(unsafe.Pointer(&derBytes[0])),
		uintptr(len(derBytes)),
		uintptr(windows.CERT_STORE_ADD_REPLACE_EXISTING),
		0,
	)
	runtime.KeepAlive(derBytes)
	if r1 == 0 {
		return fmt.Errorf("CertAddEncodedCertificateToStore failed: %w", lastErr)
	}
	return nil
}

// deleteVerifiedCertFromStore looks up a certificate strictly by exact 20-byte SHA-1 hash
// (CERT_FIND_SHA1_HASH), verifies it is a self-signed Caddy Local Authority root CA, and only
// then deletes it via CertDeleteCertificateFromStore (closes L1).
func deleteVerifiedCertFromStore(store windows.Handle, thumbprint string) error {
	thumb := strings.ToLower(strings.TrimSpace(thumbprint))
	if !IsValidSHA1Thumbprint(thumb) {
		return fmt.Errorf("invalid SHA-1 thumbprint %q", thumbprint)
	}
	hashBytes, err := hex.DecodeString(thumb)
	if err != nil || len(hashBytes) != sha1.Size {
		return fmt.Errorf("decode SHA-1 thumbprint %q: %w", thumbprint, err)
	}
	hashBlob := windows.CryptDataBlob{
		Size: uint32(len(hashBytes)),
		Data: &hashBytes[0],
	}

	for deleted := 0; deleted < 16; deleted++ {
		certCtx, findErr := windows.CertFindCertificateInStore(
			store,
			windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
			0,
			windows.CERT_FIND_SHA1_HASH,
			unsafe.Pointer(&hashBlob),
			nil,
		)
		if findErr != nil {
			if errors.Is(findErr, windows.Errno(windows.CRYPT_E_NOT_FOUND)) {
				return nil
			}
			return fmt.Errorf("CertFindCertificateInStore(%s) failed: %w", thumb, findErr)
		}
		if certCtx == nil {
			return nil
		}

		// Copy DER bytes out of the Windows CERT_CONTEXT and verify before deleting.
		derSlice := unsafe.Slice(certCtx.EncodedCert, certCtx.Length)
		derCopy := append([]byte(nil), derSlice...)
		parsed, parseErr := x509.ParseCertificate(derCopy)
		if parseErr != nil {
			_ = windows.CertFreeCertificateContext(certCtx)
			return fmt.Errorf("refusing to delete unparseable certificate %s: %w", thumb, parseErr)
		}
		gotSum := sha1.Sum(parsed.Raw)
		if !bytes.Equal(gotSum[:], hashBytes) {
			_ = windows.CertFreeCertificateContext(certCtx)
			return fmt.Errorf("refusing to delete certificate %s: SHA-1 digest mismatch", thumb)
		}
		if vErr := verifySleekLocalCACertX509(parsed, thumb, time.Time{}, false); vErr != nil {
			_ = windows.CertFreeCertificateContext(certCtx)
			return fmt.Errorf("refusing to delete non-SleekLocal Press certificate %s: %w", thumb, vErr)
		}

		// Note: CertDeleteCertificateFromStore ALWAYS frees certCtx, even on error.
		if delErr := windows.CertDeleteCertificateFromStore(certCtx); delErr != nil {
			return fmt.Errorf("CertDeleteCertificateFromStore(%s) failed: %w", thumb, delErr)
		}
	}
	return nil
}

type certStoreDriver interface {
	Contains(ctx context.Context, scope CertStoreScope, thumbprint string) (bool, error)
	AddDER(ctx context.Context, scope CertStoreScope, derBytes []byte) error
	Delete(ctx context.Context, scope CertStoreScope, thumbprint string) error
}

type windowsCertutilStore struct{}

func (windowsCertutilStore) Contains(ctx context.Context, scope CertStoreScope, thumbprint string) (bool, error) {
	thumb := strings.ToLower(strings.TrimSpace(thumbprint))
	if !IsValidSHA1Thumbprint(thumb) {
		return false, fmt.Errorf("invalid SHA-1 thumbprint %q", thumbprint)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	certutilExe, err := systemCertutilPath()
	if err != nil {
		return false, err
	}
	var args []string
	if scope == StoreCurrentUser {
		args = []string{"-user", "-verifystore", "Root", thumb}
	} else {
		args = []string{"-verifystore", "Root", thumb}
	}
	cmd := exec.CommandContext(ctx, certutilExe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// Fail closed (M1): ONLY NTE_NOT_FOUND (0x80090011) proves the certificate is absent.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if uint32(exitErr.ExitCode()) == certutilNTENotFound {
			return false, nil
		}
		return false, fmt.Errorf("certutil -verifystore exited with 0x%08x: %w", uint32(exitErr.ExitCode()), err)
	}
	return false, fmt.Errorf("certutil -verifystore failed: %w", err)
}

func (windowsCertutilStore) AddDER(ctx context.Context, scope CertStoreScope, derBytes []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	store, err := openSystemRootStore(scope, false)
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	return addEncodedCertToStore(store, derBytes)
}

func (windowsCertutilStore) Delete(ctx context.Context, scope CertStoreScope, thumbprint string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	store, err := openSystemRootStore(scope, false)
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	return deleteVerifiedCertFromStore(store, thumbprint)
}

var certStoreOps certStoreDriver = windowsCertutilStore{}

// isThumbprintInEitherStore checks both LocalMachine\Root and CurrentUser\Root and fails closed (M1):
// if checking either store returns an error, that store is treated as potentially still containing
// the certificate and a non-nil error is returned so callers never report false absence/removal.
func isThumbprintInEitherStore(ctx context.Context, thumb string) (inMachine bool, inUser bool, err error) {
	var errs []error
	m, mErr := certStoreOps.Contains(ctx, StoreLocalMachine, thumb)
	if mErr != nil {
		m = true
		errs = append(errs, fmt.Errorf("LocalMachine\\Root check failed: %w", mErr))
	}
	u, uErr := certStoreOps.Contains(ctx, StoreCurrentUser, thumb)
	if uErr != nil {
		u = true
		errs = append(errs, fmt.Errorf("CurrentUser\\Root check failed: %w", uErr))
	}
	return m, u, errors.Join(errs...)
}

func verifyThumbprintWithFreshCtx(thumb string) (inMachine bool, inUser bool, err error) {
	vCtx, cancel := context.WithTimeout(context.Background(), storeVerifyTimeout)
	defer cancel()
	return isThumbprintInEitherStore(vCtx, thumb)
}

// IsLocalCATrusted reports whether SleekLocal Press's validated local Caddy Root CA is already trusted
// in either the LocalMachine or CurrentUser Windows Root certificate store (zero UAC).
func IsLocalCATrusted(paths config.Paths) bool {
	validated, err := ValidateLocalCACertForRemoval(paths, LocalCARootCertPath(paths))
	if err != nil || validated.Thumbprint == "" {
		return false
	}
	inMachine, inUser, checkErr := verifyThumbprintWithFreshCtx(validated.Thumbprint)
	if checkErr != nil {
		return false
	}
	return inMachine || inUser
}

// LocalCACertExists reports whether Caddy's local Root CA file exists on disk inside <SLPRESS_HOME>.
func LocalCACertExists(paths config.Paths) bool {
	fi, err := os.Stat(LocalCARootCertPath(paths))
	return err == nil && !fi.IsDir()
}

// TrustLocalCA ensures Caddy's validated local Root CA is trusted in the Windows trust store.
// If the exact CA thumbprint is already trusted, it returns immediately with zero UAC prompts.
func TrustLocalCA(ctx context.Context, paths config.Paths) (trusted bool, warning string) {
	rootCert := LocalCARootCertPath(paths)
	// Wait briefly if Caddy just started and is initializing its local PKI for the first time.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(rootCert); err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	if _, err := os.Stat(rootCert); err != nil {
		return false, "Local SSL certificate is still initializing. Open the site or click Trust Local SSL once running."
	}

	validated, err := ValidateLocalCACert(paths, rootCert, time.Now())
	if err != nil {
		return false, fmt.Sprintf("Refused to trust local SSL certificate (validation failed: %v).", err)
	}

	// Pre-check with fresh bounded context so caller deadlines do not skew store checks (M1).
	if inMachine, inUser, preErr := verifyThumbprintWithFreshCtx(validated.Thumbprint); preErr == nil && (inMachine || inUser) {
		return true, ""
	}

	// Try direct non-elevated in-process DER import first (succeeds silently if already running elevated, zero TOCTOU).
	if err := certStoreOps.AddDER(ctx, StoreLocalMachine, validated.RawDER); err == nil {
		if inMachine, inUser, postErr := verifyThumbprintWithFreshCtx(validated.Thumbprint); postErr == nil && (inMachine || inUser) {
			return true, ""
		}
	}

	// Elevate natively via ShellExecuteExW (zero PowerShell): prefer constrained sibling `slpress.exe _elevate-net`,
	// falling back to absolute `%SystemRoot%\System32\certutil.exe -addstore -f Root <canonicalPath>` if sibling binary is absent.
	elevCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var elevErr error
	if sleekExe := findSiblingSleekExe(); sleekExe != "" {
		elevErr = runElevatedProcess(elevCtx, sleekExe, []string{
			"_elevate-net",
			"--trust-ca-home", paths.Home,
			"--expected-thumbprint", validated.Thumbprint,
		})
	} else if certutilExe, pathErr := systemCertutilPath(); pathErr == nil {
		elevErr = runElevatedProcess(elevCtx, certutilExe, []string{
			"-addstore", "-f", "Root", validated.CanonicalPath,
		})
	} else {
		elevErr = pathErr
	}

	// Mandatory post-condition verification by exact thumbprint using a fresh bounded context (M1).
	inMachine, inUser, postErr := verifyThumbprintWithFreshCtx(validated.Thumbprint)
	if postErr == nil && (inMachine || inUser) {
		return true, ""
	}
	if elevErr == nil && postErr != nil {
		elevErr = postErr
	}

	switch {
	case errors.Is(elevErr, ErrUACCancelled):
		return false, fmt.Sprintf("Local SSL certificate trust was skipped (Windows UAC cancelled). Your browser may show a certificate warning until you click Trust Local SSL or run `slpress domain <slug> --https` (thumbprint %s).", validated.Thumbprint)
	case errors.Is(elevErr, ErrElevationTimeout):
		return false, fmt.Sprintf("Timed out waiting for local SSL certificate trust (the elevated prompt may still be open). Refresh status or click Trust Local SSL once completed (thumbprint %s).", validated.Thumbprint)
	case errors.Is(elevErr, ErrElevationNoProcessHandle):
		return false, fmt.Sprintf("Could not confirm local SSL certificate trust (Windows did not return an elevated process handle). Click Trust Local SSL to retry (thumbprint %s).", validated.Thumbprint)
	default:
		return false, fmt.Sprintf("Local SSL certificate was not added to the Windows trust store (%v). Click Trust Local SSL or run `slpress domain <slug> --https` from an Administrator terminal (thumbprint %s).", elevErr, validated.Thumbprint)
	}
}

// UninstallLocalCA removes SleekLocal Press's exact local Root CA thumbprint from Windows Root stores
// (`CurrentUser\Root` and `LocalMachine\Root`). It NEVER reports removed=true or "already absent"
// unless the exact thumbprint is confirmed absent from BOTH stores without error (M1).
// When allowElevate is false, it skips both UAC elevation and CurrentUser\Root deletion to
// guarantee zero interactive Windows dialogs in headless/automated mode (M4).
func UninstallLocalCA(ctx context.Context, paths config.Paths, allowElevate bool) (bool, string, error) {
	rootCert := LocalCARootCertPath(paths)
	if _, err := os.Stat(rootCert); os.IsNotExist(err) {
		_ = os.Remove(paths.CAWarningShownFile)
		return false, "No SleekLocal Press local Root CA found.", nil
	}

	validated, err := ValidateLocalCACertForRemoval(paths, rootCert)
	if err != nil {
		return false, "", fmt.Errorf("refusing to remove unverified local Root CA %s: %w", rootCert, err)
	}
	thumb := validated.Thumbprint

	// Pre-check with fresh bounded context; fail closed if either store check errors (M1).
	inMachine, inUser, preErr := verifyThumbprintWithFreshCtx(thumb)
	if preErr == nil && !inMachine && !inUser {
		_ = os.Remove(paths.CAWarningShownFile)
		return false, fmt.Sprintf("SleekLocal Press local Root CA (%s) is already absent from Windows trust stores.", thumb), nil
	}

	var removeErr error
	if preErr != nil {
		removeErr = preErr
	}

	// If caller context is already expired before removal begins, fail closed immediately
	// rather than claiming absence or invoking elevation on an expired context (M1).
	if ctxErr := ctx.Err(); ctxErr != nil {
		if removeErr == nil {
			removeErr = fmt.Errorf("%w: %v", ErrElevationTimeout, ctxErr)
		}
	} else {
		// 1. Remove from CurrentUser\Root ONLY when interactive confirmation is allowed (M4).
		// Windows protects CurrentUser\Root with a GUI confirmation dialog ("DELETE certificate from Root store?"),
		// so headless/non-interactive runs (allowElevate == false) must skip it and fail closed.
		if inUser && allowElevate {
			if err := certStoreOps.Delete(ctx, StoreCurrentUser, thumb); err != nil {
				removeErr = err
			}
		}

		// 2. Remove from LocalMachine\Root if present (or unknown due to pre-check error).
		if inMachine {
			// Try direct removal first (succeeds silently if already running elevated; non-admin fails without UI).
			_ = certStoreOps.Delete(ctx, StoreLocalMachine, thumb)
			checkCtx, checkCancel := context.WithTimeout(context.Background(), storeVerifyTimeout)
			stillMachine, checkErr := certStoreOps.Contains(checkCtx, StoreLocalMachine, thumb)
			checkCancel()
			if checkErr != nil {
				stillMachine = true
			}
			if stillMachine && allowElevate {
				elevCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				if sleekExe := findSiblingSleekExe(); sleekExe != "" {
					removeErr = runElevatedProcess(elevCtx, sleekExe, []string{
						"_elevate-net",
						"--untrust-ca-thumbprint", thumb,
					})
				} else if certutilExe, pathErr := systemCertutilPath(); pathErr == nil {
					removeErr = runElevatedProcess(elevCtx, certutilExe, []string{
						"-delstore", "Root", thumb,
					})
				} else {
					removeErr = pathErr
				}
				cancel()
			}
		}
	}

	// 3. Mandatory post-condition check on BOTH stores using a fresh bounded context (M1).
	afterMachine, afterUser, postErr := verifyThumbprintWithFreshCtx(thumb)
	if postErr == nil && !afterMachine && !afterUser {
		_ = os.Remove(paths.CAWarningShownFile)
		return true, fmt.Sprintf("Removed SleekLocal Press local Root CA (%s) from Windows trust store.", thumb), nil
	}
	if postErr != nil && removeErr == nil {
		removeErr = postErr
	}

	var remainingStores []string
	if afterMachine {
		remainingStores = append(remainingStores, `LocalMachine\Root`)
	}
	if afterUser {
		remainingStores = append(remainingStores, `CurrentUser\Root`)
	}
	manualHint := buildManualCARemovalHint(thumb, afterMachine, afterUser)

	switch {
	case errors.Is(removeErr, ErrUACCancelled):
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Windows UAC was cancelled; SleekLocal Press Root CA (%s) is still present in %s.", thumb, strings.Join(remainingStores, ", ")),
			manualHint,
			false,
		)
	case errors.Is(removeErr, ErrElevationTimeout):
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Timed out waiting to remove SleekLocal Press Root CA (%s) from %s (the elevated operation may still be running).", thumb, strings.Join(remainingStores, ", ")),
			manualHint,
			false,
		)
	case !allowElevate && afterMachine && afterUser:
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Interactive confirmation and Administrator permission are required to remove SleekLocal Press Root CA (%s) from %s.", thumb, strings.Join(remainingStores, ", ")),
			manualHint,
			false,
		)
	case !allowElevate && afterMachine:
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Administrator permission is required to remove SleekLocal Press Root CA (%s) from %s.", thumb, strings.Join(remainingStores, ", ")),
			manualHint,
			false,
		)
	case !allowElevate && afterUser:
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Interactive Windows confirmation is required to remove SleekLocal Press Root CA (%s) from %s (skipped in non-interactive mode).", thumb, strings.Join(remainingStores, ", ")),
			manualHint,
			false,
		)
	default:
		detail := ""
		if removeErr != nil {
			detail = fmt.Sprintf(" (%v)", removeErr)
		}
		return false, "", ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("SleekLocal Press Root CA (%s) could not be confirmed removed from %s%s.", thumb, strings.Join(remainingStores, ", "), detail),
			manualHint,
			false,
		)
	}
}

func buildManualCARemovalHint(thumb string, inMachine, inUser bool) string {
	switch {
	case inMachine && inUser:
		return fmt.Sprintf("Run `certutil.exe -delstore Root %s` from an Administrator terminal and `certutil.exe -user -delstore Root %s`.", thumb, thumb)
	case inUser:
		return fmt.Sprintf("Run `certutil.exe -user -delstore Root %s` to remove the certificate from CurrentUser\\Root.", thumb)
	default:
		return fmt.Sprintf("Run `certutil.exe -delstore Root %s` from an Administrator terminal.", thumb)
	}
}
