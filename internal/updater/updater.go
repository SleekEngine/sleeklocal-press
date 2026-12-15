package updater

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
)

const (
	DefaultManifestURL    = "https://raw.githubusercontent.com/SleekEngine/sleeklocal-press/main/runtimes.json"
	DefaultReleaseBaseURL = "https://github.com/SleekEngine/sleeklocal-press/releases/latest/download"
)

// RuntimesUpdateResult summarizes a dual-key minisign-verified `slpress runtimes update`.
type RuntimesUpdateResult struct {
	ManifestURL       string   `json:"manifest_url"`
	SavedPath         string   `json:"saved_path"`
	UpdatedAt         string   `json:"updated_at"`
	EntryCount        int      `json:"entry_count"`
	VerifiedKeyIndex  int      `json:"verified_key_index"` // 1 = current, 2 = spare
	VerifiedKeyLabel  string   `json:"verified_key_label"`
	TrustedComment    string   `json:"trusted_comment"`
	OutdatedInstalled []string `json:"outdated_installed,omitempty"`
}

// StagedBinary describes one SHA-256-verified binary staged as *.new.exe.
type StagedBinary struct {
	Name       string `json:"name"`
	TargetPath string `json:"target_path"`
	StagedPath string `json:"staged_path"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
}

// StagedUpdateMetadata is persisted in <SLPRESS_HOME>\services\update-staged.json while awaiting --apply-now.
type StagedUpdateMetadata struct {
	ReleaseURL       string         `json:"release_url"`
	VerifiedKeyIndex int            `json:"verified_key_index"`
	VerifiedKeyLabel string         `json:"verified_key_label"`
	TrustedComment   string         `json:"trusted_comment"`
	StagedAt         string         `json:"staged_at"`
	BinDir           string         `json:"bin_dir"`
	Binaries         []StagedBinary `json:"binaries"`
}

// SwapResult summarizes the Windows rename-swap step of deferred self-update.
type SwapResult struct {
	BinDir        string   `json:"bin_dir"`
	Swapped       []string `json:"swapped"`
	OldArtifacts  []string `json:"old_artifacts"`
	VerifiedKey   int      `json:"verified_key_index"`
	KeyLabel      string   `json:"verified_key_label"`
}

// StagedMetadataPath returns <SLPRESS_HOME>\services\update-staged.json.
func StagedMetadataPath(paths config.Paths) string {
	return filepath.Join(paths.ServicesDir, "update-staged.json")
}

// UpdateRuntimesManifest fetches runtimes.json + runtimes.json.minisig, verifies the minisign
// signature against BOTH embedded public keys (current + spare), and atomically saves the
// verified manifest into <SLPRESS_HOME>\runtimes\.
func UpdateRuntimesManifest(
	ctx context.Context,
	paths config.Paths,
	manifestURL string,
	pubKeys []string,
	client *http.Client,
) (RuntimesUpdateResult, error) {
	if strings.TrimSpace(manifestURL) == "" {
		manifestURL = strings.TrimSpace(os.Getenv("SLEEK_RUNTIMES_URL"))
	}
	if manifestURL == "" {
		manifestURL = DefaultManifestURL
	}
	sigURL := manifestURL + ".minisig"
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	manifestBytes, err := fetchSmallBytes(ctx, client, manifestURL, 4<<20)
	if err != nil {
		return RuntimesUpdateResult{}, ipc.NewError(
			ipc.CodeOffline,
			fmt.Sprintf("Failed to download runtimes.json from %s: %v", manifestURL, err),
			"Check network connectivity or pass `--manifest-url <url>`.",
			true,
		)
	}
	sigBytes, err := fetchSmallBytes(ctx, client, sigURL, 64<<10)
	if err != nil {
		return RuntimesUpdateResult{}, ipc.NewError(
			ipc.CodeSignatureInvalid,
			fmt.Sprintf("Failed to download minisign signature from %s: %v", sigURL, err),
			"Both runtimes.json and runtimes.json.minisig are required for verification.",
			true,
		)
	}

	m, keyIdx, comment, err := runtimes.SaveVerifiedManifest(paths, manifestBytes, sigBytes, pubKeys)
	if err != nil {
		return RuntimesUpdateResult{}, err
	}

	// Report any currently installed runtimes whose pinned version changed in the updated manifest.
	mgr := runtimes.NewManager(paths, m, nil)
	var outdated []string
	for _, e := range m.Entries {
		_, primaryBin, markerPath := mgr.InstallTarget(e)
		if _, sErr := os.Stat(primaryBin); sErr != nil {
			continue
		}
		raw, rErr := os.ReadFile(markerPath)
		if rErr != nil {
			continue
		}
		var mk runtimes.InstalledMarker
		if json.Unmarshal(raw, &mk) == nil && (!strings.EqualFold(mk.SHA256, e.SHA256) || mk.Version != e.Version) {
			outdated = append(outdated, fmt.Sprintf("%s (%s -> %s)", e.ID, mk.Version, e.Version))
		}
	}
	sort.Strings(outdated)

	savedJSON, _ := runtimes.EffectiveManifestPaths(paths)
	return RuntimesUpdateResult{
		ManifestURL:       manifestURL,
		SavedPath:         savedJSON,
		UpdatedAt:         m.UpdatedAt,
		EntryCount:        len(m.Entries),
		VerifiedKeyIndex:  keyIdx + 1,
		VerifiedKeyLabel:  keyLabelForIndex(keyIdx),
		TrustedComment:    comment,
		OutdatedInstalled: outdated,
	}, nil
}

// ParseChecksums parses a standard SHA-256 checksums.txt (`<64-hex>  <filename>`).
func ParseChecksums(data []byte) (map[string]string, error) {
	out := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(strings.TrimSpace(fields[0]))
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		if len(sum) != 64 {
			return nil, fmt.Errorf("invalid sha256 length for %q", name)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("invalid sha256 hex for %q: %w", name, err)
		}
		out[filepath.Base(name)] = sum
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("checksums.txt contains no valid entries")
	}
	return out, nil
}

// StageSelfUpdate downloads and dual-key minisign-verifies `checksums.txt`, downloads and SHA-256-verifies
// `slpress.exe` and `slpressd.exe` into `<SLPRESS_HOME>\tmp\downloads`, and stages them as `slpress.new.exe` and
// `slpressd.new.exe` inside binDir without stopping slpressd yet (deferred until `--apply-now`).
func StageSelfUpdate(
	ctx context.Context,
	paths config.Paths,
	binDir string,
	releaseBaseURL string,
	pubKeys []string,
	client *http.Client,
) (StagedUpdateMetadata, error) {
	if strings.TrimSpace(releaseBaseURL) == "" {
		releaseBaseURL = strings.TrimSpace(os.Getenv("SLEEK_RELEASE_URL"))
	}
	if releaseBaseURL == "" {
		releaseBaseURL = DefaultReleaseBaseURL
	}
	releaseBaseURL = strings.TrimRight(releaseBaseURL, "/")
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}

	// Prefer SHA256SUMS.txt (+ .minisig), falling back to legacy checksums.txt (+ .minisig) on HTTP 404.
	checksumsName := "SHA256SUMS.txt"
	checksumsURL := releaseBaseURL + "/" + checksumsName
	checksumBytes, statusCode, err := fetchSmallBytesWithStatus(ctx, client, checksumsURL, 1<<20)
	if err != nil && statusCode == http.StatusNotFound {
		checksumsName = "checksums.txt"
		checksumsURL = releaseBaseURL + "/" + checksumsName
		checksumBytes, _, err = fetchSmallBytesWithStatus(ctx, client, checksumsURL, 1<<20)
	}
	if err != nil {
		return StagedUpdateMetadata{}, ipc.NewError(
			ipc.CodeOffline,
			fmt.Sprintf("Failed to download release checksums from %s: %v", checksumsURL, err),
			"Check network connectivity or pass `--release-url <url>`.",
			true,
		)
	}
	sigURL := checksumsURL + ".minisig"
	sigBytes, err := fetchSmallBytes(ctx, client, sigURL, 64<<10)
	if err != nil {
		return StagedUpdateMetadata{}, ipc.NewError(
			ipc.CodeSignatureInvalid,
			fmt.Sprintf("Failed to download checksums signature from %s: %v", sigURL, err),
			fmt.Sprintf("Releases must provide minisign-signed %s.minisig.", checksumsName),
			true,
		)
	}

	keyIdx, trustedComment, err := runtimes.VerifyMinisignAny(checksumBytes, sigBytes, pubKeys)
	if err != nil {
		return StagedUpdateMetadata{}, ipc.NewError(
			ipc.CodeSignatureInvalid,
			fmt.Sprintf("Release %s signature verification failed: %v", checksumsName, err),
			"Do not install unverified binaries. Verify the release URL and signing keys.",
			false,
		)
	}

	sums, err := ParseChecksums(checksumBytes)
	if err != nil {
		return StagedUpdateMetadata{}, ipc.NewError(
			ipc.CodeSignatureInvalid,
			fmt.Sprintf("Failed to parse verified %s: %v", checksumsName, err),
			fmt.Sprintf("Release %s is malformed.", checksumsName),
			false,
		)
	}

	if err := os.MkdirAll(paths.TmpDownloads, 0o700); err != nil {
		return StagedUpdateMetadata{}, err
	}
	if err := os.MkdirAll(paths.ServicesDir, 0o700); err != nil {
		return StagedUpdateMetadata{}, err
	}

	candidates := []string{"slpress.exe", "slpressd.exe", "slpress-desktop.exe"}
	var staged []StagedBinary

	for _, name := range candidates {
		expectedSHA, ok := sums[name]
		if !ok {
			continue
		}
		// Only stage slpress-desktop.exe if it already exists in binDir (always stage slpress.exe & slpressd.exe).
		targetPath := filepath.Join(binDir, name)
		if name == "slpress-desktop.exe" {
			if _, statErr := os.Stat(targetPath); statErr != nil {
				continue
			}
		}

		tmpDL := filepath.Join(paths.TmpDownloads, fmt.Sprintf("%s.%d.dl", name, time.Now().UnixNano()))
		dlURL := releaseBaseURL + "/" + name
		actualSHA, sizeBytes, dlErr := downloadAndHash(ctx, client, dlURL, tmpDL)
		if dlErr != nil {
			_ = os.Remove(tmpDL)
			return StagedUpdateMetadata{}, ipc.NewError(
				ipc.CodeOffline,
				fmt.Sprintf("Failed to download %s from %s: %v", name, dlURL, dlErr),
				"Retry `slpress self-update` once connectivity is restored.",
				true,
			)
		}
		if !strings.EqualFold(actualSHA, expectedSHA) {
			_ = os.Remove(tmpDL)
			return StagedUpdateMetadata{}, ipc.NewError(
				ipc.CodeSignatureInvalid,
				fmt.Sprintf("SHA-256 mismatch for %s (got %s, expected %s).", name, actualSHA, expectedSHA),
				"Downloaded binary did not match minisign-verified checksums.txt; staging aborted.",
				false,
			)
		}

		stagedName := strings.TrimSuffix(name, ".exe") + ".new.exe"
		stagedPath := filepath.Join(binDir, stagedName)
		_ = os.Remove(stagedPath)
		if err := moveFile(tmpDL, stagedPath); err != nil {
			_ = os.Remove(tmpDL)
			return StagedUpdateMetadata{}, fmt.Errorf("stage %s -> %s: %w", name, stagedPath, err)
		}

		staged = append(staged, StagedBinary{
			Name:       name,
			TargetPath: targetPath,
			StagedPath: stagedPath,
			SHA256:     actualSHA,
			SizeBytes:  sizeBytes,
		})
	}

	if len(staged) == 0 {
		return StagedUpdateMetadata{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			"Verified checksums.txt contained neither slpress.exe nor slpressd.exe.",
			"Verify the release URL points to Windows amd64 release assets.",
			false,
		)
	}

	meta := StagedUpdateMetadata{
		ReleaseURL:       releaseBaseURL,
		VerifiedKeyIndex: keyIdx + 1,
		VerifiedKeyLabel: keyLabelForIndex(keyIdx),
		TrustedComment:   trustedComment,
		StagedAt:         time.Now().UTC().Format(time.RFC3339),
		BinDir:           binDir,
		Binaries:         staged,
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(StagedMetadataPath(paths), raw, 0o600); err != nil {
		return StagedUpdateMetadata{}, fmt.Errorf("write update-staged.json: %w", err)
	}
	return meta, nil
}

// LoadStagedUpdate reads <SLPRESS_HOME>\services\update-staged.json if present.
func LoadStagedUpdate(paths config.Paths) (StagedUpdateMetadata, error) {
	raw, err := os.ReadFile(StagedMetadataPath(paths))
	if err != nil {
		return StagedUpdateMetadata{}, err
	}
	var meta StagedUpdateMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return StagedUpdateMetadata{}, err
	}
	return meta, nil
}

// ApplyStagedSwap re-verifies every staged *.new.exe SHA-256 against update-staged.json and performs
// atomic Windows rename-swap (`.exe -> .exe.old`, `.new.exe -> .exe`). Caller MUST have already
// stopped slpressd via OS WaitForProcessExit before calling ApplyStagedSwap.
func ApplyStagedSwap(paths config.Paths) (SwapResult, error) {
	meta, err := LoadStagedUpdate(paths)
	if err != nil {
		return SwapResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			"No staged update found to apply.",
			"Run `slpress self-update` first to download and verify an update, then run `slpress self-update --apply-now`.",
			false,
		)
	}
	if len(meta.Binaries) == 0 {
		return SwapResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Staged update metadata has no binaries.", "Re-run `slpress self-update`.", false)
	}

	// 1. Re-verify SHA-256 of every staged *.new.exe before touching live binaries.
	for _, b := range meta.Binaries {
		got, err := sha256File(b.StagedPath)
		if err != nil {
			return SwapResult{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Staged binary %s is missing or unreadable: %v", b.StagedPath, err),
				"Re-run `slpress self-update` to stage verified binaries.",
				false,
			)
		}
		if !strings.EqualFold(got, b.SHA256) {
			return SwapResult{}, ipc.NewError(
				ipc.CodeSignatureInvalid,
				fmt.Sprintf("Staged binary %s failed integrity re-check (got %s, expected %s).", b.StagedPath, got, b.SHA256),
				"Re-run `slpress self-update` to download clean verified binaries.",
				false,
			)
		}
	}

	// 2. Rename-swap `.exe -> .exe.old` and `.new.exe -> .exe` with rollback on error.
	type swappedItem struct {
		target string
		old    string
		staged string
	}
	var done []swappedItem
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			it := done[i]
			_ = os.Rename(it.target, it.staged)
			_ = os.Rename(it.old, it.target)
		}
	}

	res := SwapResult{
		BinDir:      meta.BinDir,
		VerifiedKey: meta.VerifiedKeyIndex,
		KeyLabel:    meta.VerifiedKeyLabel,
	}

	for _, b := range meta.Binaries {
		oldPath := b.TargetPath + ".old"
		_ = os.Remove(oldPath)

		targetExisted := false
		if _, statErr := os.Stat(b.TargetPath); statErr == nil {
			targetExisted = true
			if err := os.Rename(b.TargetPath, oldPath); err != nil {
				rollback()
				return SwapResult{}, fmt.Errorf("rename %s -> %s: %w", b.TargetPath, oldPath, err)
			}
		}
		if err := os.Rename(b.StagedPath, b.TargetPath); err != nil {
			if targetExisted {
				_ = os.Rename(oldPath, b.TargetPath)
			}
			rollback()
			return SwapResult{}, fmt.Errorf("rename %s -> %s: %w", b.StagedPath, b.TargetPath, err)
		}
		done = append(done, swappedItem{target: b.TargetPath, old: oldPath, staged: b.StagedPath})
		res.Swapped = append(res.Swapped, b.Name)
		if targetExisted {
			res.OldArtifacts = append(res.OldArtifacts, oldPath)
		}
	}

	_ = os.Remove(StagedMetadataPath(paths))
	return res, nil
}

func keyLabelForIndex(idx int) string {
	switch idx {
	case 0:
		return "current"
	case 1:
		return "spare"
	default:
		return fmt.Sprintf("key-%d", idx+1)
	}
}

func fetchSmallBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	b, _, err := fetchSmallBytesWithStatus(ctx, client, rawURL, maxBytes)
	return b, err
}

func fetchSmallBytesWithStatus(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "SleekLocal-Press-Updater/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	return data, resp.StatusCode, err
}

func downloadAndHash(ctx context.Context, client *http.Client, rawURL, dstPath string) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", "SleekLocal-Press-Updater/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return "", 0, copyErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		_ = in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	_ = in.Close()
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	_ = os.Remove(src)
	return nil
}
