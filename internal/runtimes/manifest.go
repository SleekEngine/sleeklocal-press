package runtimes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// RuntimeEntry describes a downloadable official runtime artifact in runtimes.json.
type RuntimeEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`         // caddy, php, mariadb, wp-cli, adminer, wp-core
	Branch      string `json:"branch"`       // e.g. 8.4, 11.4, latest
	Version     string `json:"version"`      // exact pinned version
	Default     bool   `json:"default"`      // true ONLY for the 6 slpress init defaults
	Status      string `json:"status"`       // stable, lts, testing, eol
	URL         string `json:"url"`          // primary official HTTPS URL
	ArchiveURL  string `json:"archive_url"`  // official archive fallback URL
	SHA256      string `json:"sha256"`       // lowercase hex SHA-256
	ArchiveType string `json:"archive_type"` // zip, file
	TrimProfile string `json:"trim_profile"` // caddy, php, mariadb, none
	Notes       string `json:"notes,omitempty"`
}

// Manifest is the signed runtimes.json schema.
type Manifest struct {
	SchemaVersion int            `json:"schema_version"`
	UpdatedAt     string         `json:"updated_at"`
	Entries       []RuntimeEntry `json:"entries"`
}

// ParseAndVerifyManifest verifies the minisign signature with the embedded dual public keys
// before parsing runtimes.json.
func ParseAndVerifyManifest(manifestBytes, sigBytes []byte, pubKeys []string) (*Manifest, int, string, error) {
	keyIdx, trustedComment, err := VerifyMinisignAny(manifestBytes, sigBytes, pubKeys)
	if err != nil {
		return nil, -1, "", ipc.NewError(
			ipc.CodeSignatureInvalid,
			fmt.Sprintf("runtimes.json signature verification failed: %v", err),
			"Re-download a clean release or run `slpress runtimes update` once a valid signed manifest is available.",
			false,
		)
	}
	var m Manifest
	if err := json.Unmarshal(manifestBytes, &m); err != nil {
		return nil, -1, "", ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("parse verified runtimes.json: %v", err),
			"Check that runtimes.json is valid JSON.",
			false,
		)
	}
	if m.SchemaVersion != 1 {
		return nil, -1, "", ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("unsupported runtimes.json schema_version %d", m.SchemaVersion),
			"Update sleek to a compatible version.",
			false,
		)
	}
	return &m, keyIdx, trustedComment, nil
}

// Defaults returns ONLY entries marked default=true (downloaded by `slpress init`).
func (m *Manifest) Defaults() []RuntimeEntry {
	out := make([]RuntimeEntry, 0, 6)
	for _, e := range m.Entries {
		if e.Default {
			out = append(out, e)
		}
	}
	return out
}

// FindByID finds an entry by its unique ID (e.g. "php-8.4", "mariadb-11.4", "caddy").
func (m *Manifest) FindByID(id string) (RuntimeEntry, bool) {
	for _, e := range m.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return RuntimeEntry{}, false
}

// EffectiveManifestPaths returns the disk override paths inside <SLPRESS_HOME>\runtimes\.
func EffectiveManifestPaths(paths config.Paths) (manifestPath, sigPath string) {
	return filepath.Join(paths.RuntimesDir, "runtimes.json"), filepath.Join(paths.RuntimesDir, "runtimes.json.minisig")
}

// LoadEffectiveManifest prefers a verified user-updated manifest in <SLPRESS_HOME>\runtimes\runtimes.json
// (+ .minisig) when present and valid against TrustedPublicKeys, otherwise falls back to the embedded manifest.
func LoadEffectiveManifest(paths config.Paths, embeddedJSON, embeddedSig []byte, pubKeys []string) (*Manifest, int, string, string, error) {
	if paths.RuntimesDir != "" {
		diskJSONPath, diskSigPath := EffectiveManifestPaths(paths)
		if diskJSON, err1 := os.ReadFile(diskJSONPath); err1 == nil {
			if diskSig, err2 := os.ReadFile(diskSigPath); err2 == nil {
				if m, idx, comment, err := ParseAndVerifyManifest(diskJSON, diskSig, pubKeys); err == nil {
					return m, idx, comment, diskJSONPath, nil
				}
			}
		}
	}
	m, idx, comment, err := ParseAndVerifyManifest(embeddedJSON, embeddedSig, pubKeys)
	if err != nil {
		return nil, -1, "", "", err
	}
	return m, idx, comment, "embedded", nil
}

// SaveVerifiedManifest atomically persists a dual-key minisign-verified runtimes.json + .minisig
// into <SLPRESS_HOME>\runtimes\.
func SaveVerifiedManifest(paths config.Paths, manifestBytes, sigBytes []byte, pubKeys []string) (*Manifest, int, string, error) {
	m, keyIdx, comment, err := ParseAndVerifyManifest(manifestBytes, sigBytes, pubKeys)
	if err != nil {
		return nil, -1, "", err
	}
	if err := os.MkdirAll(paths.RuntimesDir, 0o700); err != nil {
		return nil, -1, "", fmt.Errorf("create runtimes dir: %w", err)
	}
	dstJSON, dstSig := EffectiveManifestPaths(paths)
	tmpJSON := dstJSON + ".tmp"
	tmpSig := dstSig + ".tmp"
	if err := os.WriteFile(tmpJSON, manifestBytes, 0o600); err != nil {
		return nil, -1, "", fmt.Errorf("write temp manifest: %w", err)
	}
	if err := os.WriteFile(tmpSig, sigBytes, 0o600); err != nil {
		_ = os.Remove(tmpJSON)
		return nil, -1, "", fmt.Errorf("write temp signature: %w", err)
	}
	if err := os.Rename(tmpJSON, dstJSON); err != nil {
		_ = os.Remove(tmpJSON)
		_ = os.Remove(tmpSig)
		return nil, -1, "", fmt.Errorf("commit manifest: %w", err)
	}
	if err := os.Rename(tmpSig, dstSig); err != nil {
		_ = os.Remove(tmpSig)
		return nil, -1, "", fmt.Errorf("commit signature: %w", err)
	}
	return m, keyIdx, comment, nil
}
