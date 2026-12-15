package runtimes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// InstalledMarker records verified version metadata for offline cache reuse.
type InstalledMarker struct {
	ID            string       `json:"id"`
	Kind          string       `json:"kind"`
	Branch        string       `json:"branch"`
	Version       string       `json:"version"`
	SHA256        string       `json:"sha256"`
	InstalledAt   string       `json:"installed_at"`
	ExtractStats  ExtractStats `json:"extract_stats"`
	PrimaryBinary string       `json:"primary_binary"`
}

// InstallResult summarizes the result of installing or reusing one runtime entry.
type InstallResult struct {
	ID            string       `json:"id"`
	Kind          string       `json:"kind"`
	Branch        string       `json:"branch"`
	Version       string       `json:"version"`
	Status        string       `json:"status"` // "installed" or "cached"
	SourceURL     string       `json:"source_url,omitempty"`
	InstallPath   string       `json:"install_path"`
	PrimaryBinary string       `json:"primary_binary"`
	Stats         ExtractStats `json:"stats"`
	DurationMs    int64        `json:"duration_ms"`
}

// RuntimeStatus reports installed state for `slpress runtimes list` and `slpress doctor`.
type RuntimeStatus struct {
	ID            string       `json:"id"`
	Kind          string       `json:"kind"`
	Branch        string       `json:"branch"`
	Version       string       `json:"version"`
	Default       bool         `json:"default"`
	Status        string       `json:"status"` // stable, lts, testing, eol
	Installed     bool         `json:"installed"`
	InstallPath   string       `json:"install_path"`
	PrimaryBinary string       `json:"primary_binary,omitempty"`
	DiskBytes     int64        `json:"disk_bytes"`
	ExtractStats  ExtractStats `json:"extract_stats,omitempty"`
}

// RuntimeProgressEvent reports live per-runtime status during InitDefaultsWithProgress
// and EnsureInstalledWithProgress.
type RuntimeProgressEvent struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Version         string `json:"version"`
	State           string `json:"state"` // "pending", "downloading", "extracting", "cached", "installed", "failed"
	Completed       int    `json:"completed"`
	Total           int    `json:"total"`
	Percent         int    `json:"percent"`
	DownloadedBytes int64  `json:"downloaded_bytes,omitempty"`
	TotalBytes      int64  `json:"total_bytes,omitempty"`
	BytesPerSec     int64  `json:"bytes_per_sec,omitempty"`
	Error           string `json:"error,omitempty"`
}

const (
	defaultResponseHeaderTimeout = 20 * time.Second
	defaultDownloadStallTimeout  = 25 * time.Second
	progressEmitInterval         = 400 * time.Millisecond
)

// Manager coordinates verified runtime downloads, trimming, and offline cache reuse.
type Manager struct {
	Paths        config.Paths
	Manifest     *Manifest
	HTTPClient   *http.Client
	StallTimeout time.Duration
	ProgressFn   func(msg string)
	progressMu   sync.Mutex
}

// NewManager creates a Manager using a verified manifest with a 20s response-header timeout
// and 25s read-stall failover watchdog so stalled community mirrors fail over cleanly.
func NewManager(paths config.Paths, manifest *Manifest, progressFn func(string)) *Manager {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: defaultResponseHeaderTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &Manager{
		Paths:    paths,
		Manifest: manifest,
		HTTPClient: &http.Client{
			Transport: tr,
			Timeout:   15 * time.Minute,
		},
		StallTimeout: defaultDownloadStallTimeout,
		ProgressFn:   progressFn,
	}
}

func (m *Manager) logProgress(format string, args ...any) {
	if m.ProgressFn != nil {
		m.progressMu.Lock()
		m.ProgressFn(fmt.Sprintf(format, args...))
		m.progressMu.Unlock()
	}
}

// InstallTarget returns (installDir, primaryBinaryPath, markerPath) for a runtime entry.
func (m *Manager) InstallTarget(e RuntimeEntry) (string, string, string) {
	switch e.Kind {
	case "caddy":
		dir := m.Paths.CaddyDir
		return dir, filepath.Join(dir, "caddy.exe"), filepath.Join(dir, ".installed.json")
	case "php":
		dir := filepath.Join(m.Paths.PHPDir, e.Branch)
		return dir, filepath.Join(dir, "php.exe"), filepath.Join(dir, ".installed.json")
	case "mariadb":
		dir := filepath.Join(m.Paths.MariaDBDir, e.Branch)
		return dir, filepath.Join(dir, "bin", "mariadbd.exe"), filepath.Join(dir, ".installed.json")
	case "wp-cli":
		dir := m.Paths.WPCLIDir
		return dir, filepath.Join(dir, "wp-cli.phar"), filepath.Join(dir, ".installed.json")
	case "adminer":
		dir := m.Paths.AdminerDir
		return dir, filepath.Join(dir, "adminer.php"), filepath.Join(dir, ".installed.json")
	case "wp-core":
		dir := m.Paths.WPCoreCacheDir
		zipName := fmt.Sprintf("wordpress-%s.zip", e.Version)
		return dir, filepath.Join(dir, zipName), filepath.Join(dir, fmt.Sprintf(".installed-%s.json", e.Version))
	case "wp-sqlite-integration":
		dir := filepath.Join(m.Paths.RuntimesDir, "wp-sqlite-integration")
		zipName := fmt.Sprintf("sqlite-database-integration-%s.zip", e.Version)
		return dir, filepath.Join(dir, zipName), filepath.Join(dir, ".installed.json")
	case "xdebug":
		dir := filepath.Join(m.Paths.XdebugDir, e.Branch)
		return dir, filepath.Join(dir, "php_xdebug.dll"), filepath.Join(dir, ".installed.json")
	case "imagick":
		dir := filepath.Join(m.Paths.ImagickDir, e.Branch)
		return dir, filepath.Join(dir, "php_imagick.dll"), filepath.Join(dir, ".installed.json")
	case "cloudflared":
		dir := m.Paths.CloudflaredDir
		return dir, filepath.Join(dir, "cloudflared.exe"), filepath.Join(dir, ".installed.json")
	default:
		dir := filepath.Join(m.Paths.RuntimesDir, e.ID)
		return dir, dir, filepath.Join(dir, ".installed.json")
	}
}

// DefaultInitConcurrency bounds parallel runtime downloads during InitDefaults.
const DefaultInitConcurrency = 3

// InitDefaults downloads and verifies ONLY the 6 default runtimes (never unused PHP/MariaDB versions)
// using up to 3 concurrent workers for fast first-run setup.
func (m *Manager) InitDefaults(ctx context.Context) ([]InstallResult, error) {
	return m.InitDefaultsWithProgress(ctx, nil)
}

// InitDefaultsWithProgress downloads and verifies the default runtimes in parallel (up to 3 workers),
// emitting serialized per-runtime progress callbacks via onEvent while preserving manifest result order.
func (m *Manager) InitDefaultsWithProgress(ctx context.Context, onEvent func(RuntimeProgressEvent)) ([]InstallResult, error) {
	defaults := m.Manifest.Defaults()
	total := len(defaults)
	if total == 0 {
		return nil, nil
	}

	if err := os.MkdirAll(m.Paths.TmpDownloads, 0o700); err != nil {
		return nil, err
	}

	type runtimeState struct {
		state      string
		downloaded int64
		total      int64
		bps        int64
	}
	states := make(map[string]runtimeState, total)
	for _, e := range defaults {
		states[e.ID] = runtimeState{state: "pending"}
	}

	var (
		mu       sync.Mutex
		firstErr error
	)
	computePercentLocked := func() (completed int, pct int) {
		var weight float64
		for _, st := range states {
			switch st.state {
			case "cached", "installed":
				completed++
				weight += 1.0
			case "extracting":
				weight += 0.78
			case "downloading":
				if st.total > 0 && st.downloaded >= 0 {
					frac := float64(st.downloaded) / float64(st.total)
					if frac > 1.0 {
						frac = 1.0
					}
					weight += 0.05 + 0.68*frac
				} else {
					weight += 0.25
				}
			}
		}
		if completed == total {
			return completed, 100
		}
		pct = int((weight / float64(total)) * 100.0)
		if pct < 5 {
			pct = 5
		}
		if pct > 99 {
			pct = 99
		}
		return completed, pct
	}
	emit := func(e RuntimeEntry, st string, downloaded, totalBytes, bps int64, errMsg string) {
		if onEvent == nil {
			return
		}
		mu.Lock()
		states[e.ID] = runtimeState{
			state:      st,
			downloaded: downloaded,
			total:      totalBytes,
			bps:        bps,
		}
		completed, pct := computePercentLocked()
		ev := RuntimeProgressEvent{
			ID:              e.ID,
			Kind:            e.Kind,
			Version:         e.Version,
			State:           st,
			Completed:       completed,
			Total:           total,
			Percent:         pct,
			DownloadedBytes: downloaded,
			TotalBytes:      totalBytes,
			BytesPerSec:     bps,
			Error:           errMsg,
		}
		onEvent(ev)
		mu.Unlock()
	}

	type workItem struct {
		idx   int
		entry RuntimeEntry
	}
	workCh := make(chan workItem, total)
	for i, e := range defaults {
		workCh <- workItem{idx: i, entry: e}
	}
	close(workCh)

	workers := DefaultInitConcurrency
	if workers > total {
		workers = total
	}

	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ordered := make([]InstallResult, total)
	doneFlags := make([]bool, total)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range workCh {
				if workCtx.Err() != nil {
					return
				}
				res, err := m.ensureInstalled(workCtx, item.entry, func(st string, downloaded, totalBytes, bps int64) {
					emit(item.entry, st, downloaded, totalBytes, bps, "")
				})
				if err != nil {
					emit(item.entry, "failed", 0, 0, 0, err.Error())
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
				mu.Lock()
				ordered[item.idx] = res
				doneFlags[item.idx] = true
				mu.Unlock()
				emit(item.entry, res.Status, res.Stats.RawZipBytes, res.Stats.RawZipBytes, 0, "")
			}
		}()
	}
	wg.Wait()

	results := make([]InstallResult, 0, total)
	for i := 0; i < total; i++ {
		if doneFlags[i] {
			results = append(results, ordered[i])
		}
	}
	if firstErr != nil {
		return results, firstErr
	}
	return results, nil
}

// EnsureInstalled checks offline cache first, otherwise downloads to <SLPRESS_HOME>\tmp\downloads,
// verifies SHA-256, trims on extraction, and atomically moves into place.
func (m *Manager) EnsureInstalled(ctx context.Context, e RuntimeEntry) (InstallResult, error) {
	return m.ensureInstalled(ctx, e, nil)
}

// EnsureInstalledWithProgress behaves like EnsureInstalled while emitting throttled live
// download byte/speed and extraction progress callbacks via onEvent.
func (m *Manager) EnsureInstalledWithProgress(ctx context.Context, e RuntimeEntry, onEvent func(RuntimeProgressEvent)) (InstallResult, error) {
	if onEvent == nil {
		return m.ensureInstalled(ctx, e, nil)
	}
	res, err := m.ensureInstalled(ctx, e, func(st string, downloaded, totalBytes, bps int64) {
		pct := 10
		switch st {
		case "downloading":
			if totalBytes > 0 {
				pct = 10 + int((float64(downloaded)/float64(totalBytes))*62.0)
				if pct > 72 {
					pct = 72
				}
			} else {
				pct = 25
			}
		case "extracting":
			pct = 78
		case "cached", "installed":
			pct = 100
		}
		onEvent(RuntimeProgressEvent{
			ID:              e.ID,
			Kind:            e.Kind,
			Version:         e.Version,
			State:           st,
			Completed:       0,
			Total:           1,
			Percent:         pct,
			DownloadedBytes: downloaded,
			TotalBytes:      totalBytes,
			BytesPerSec:     bps,
		})
	})
	if err != nil {
		onEvent(RuntimeProgressEvent{
			ID:      e.ID,
			Kind:    e.Kind,
			Version: e.Version,
			State:   "failed",
			Total:   1,
			Error:   err.Error(),
		})
		return res, err
	}
	onEvent(RuntimeProgressEvent{
		ID:              e.ID,
		Kind:            e.Kind,
		Version:         e.Version,
		State:           res.Status,
		Completed:       1,
		Total:           1,
		Percent:         100,
		DownloadedBytes: res.Stats.RawZipBytes,
		TotalBytes:      res.Stats.RawZipBytes,
	})
	return res, nil
}

type stateProgressFn func(state string, downloaded, totalBytes, bytesPerSec int64)

func (m *Manager) ensureInstalled(ctx context.Context, e RuntimeEntry, onState stateProgressFn) (InstallResult, error) {
	start := time.Now()
	installDir, primaryBin, markerPath := m.InstallTarget(e)
	reportState := func(st string, downloaded, totalBytes, bps int64) {
		if onState != nil {
			onState(st, downloaded, totalBytes, bps)
		}
	}

	// Offline cache check: reuse if marker matches version + SHA256 and primary binary exists.
	if marker, ok := readMarker(markerPath); ok &&
		marker.Version == e.Version &&
		strings.EqualFold(marker.SHA256, e.SHA256) &&
		fileExists(primaryBin) {
		m.logProgress("  [cached] %s %s (%s)", e.ID, e.Version, primaryBin)
		return InstallResult{
			ID:            e.ID,
			Kind:          e.Kind,
			Branch:        e.Branch,
			Version:       e.Version,
			Status:        "cached",
			InstallPath:   installDir,
			PrimaryBinary: primaryBin,
			Stats:         marker.ExtractStats,
			DurationMs:    time.Since(start).Milliseconds(),
		}, nil
	}

	if err := os.MkdirAll(m.Paths.TmpDownloads, 0o700); err != nil {
		return InstallResult{}, err
	}

	partPath := filepath.Join(m.Paths.TmpDownloads, fmt.Sprintf("%s-%s.part", e.ID, e.Version))
	defer os.Remove(partPath)

	reportState("downloading", 0, 0, 0)
	m.logProgress("  [download] %s %s...", e.ID, e.Version)
	usedURL, downloadedBytes, err := m.downloadWithFallback(ctx, e, partPath, func(downloaded, totalBytes, bps int64) {
		reportState("downloading", downloaded, totalBytes, bps)
	})
	if err != nil {
		return InstallResult{}, err
	}

	var stats ExtractStats
	if e.ArchiveType == "zip" {
		stageDir := filepath.Join(m.Paths.TmpDownloads, fmt.Sprintf("%s-%s-stage", e.ID, e.Version))
		_ = os.RemoveAll(stageDir)
		defer os.RemoveAll(stageDir)

		reportState("extracting", downloadedBytes, downloadedBytes, 0)
		m.logProgress("  [extract+trim] %s %s (profile=%s)...", e.ID, e.Version, e.TrimProfile)
		stats, err = ExtractZipTrimmed(partPath, stageDir, e.TrimProfile)
		if err != nil {
			return InstallResult{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("Failed to extract %s %s: %v", e.ID, e.Version, err),
				"Check free disk space and re-run `slpress init`.",
				true,
			)
		}

		// Atomic-style swap into installDir.
		if err := os.MkdirAll(filepath.Dir(installDir), 0o700); err != nil {
			return InstallResult{}, err
		}
		backupDir := installDir + ".old"
		_ = os.RemoveAll(backupDir)
		hadExisting := dirExists(installDir)
		if hadExisting {
			if err := os.Rename(installDir, backupDir); err != nil {
				return InstallResult{}, fmt.Errorf("backup existing runtime %s: %w", installDir, err)
			}
		}
		if err := os.Rename(stageDir, installDir); err != nil {
			if hadExisting {
				_ = os.Rename(backupDir, installDir)
			}
			return InstallResult{}, fmt.Errorf("move staged runtime into %s: %w", installDir, err)
		}
		_ = os.RemoveAll(backupDir)
	} else {
		// Single-file runtime (wp-cli.phar, adminer.php, wp-core zip cached as-is).
		if err := os.MkdirAll(installDir, 0o700); err != nil {
			return InstallResult{}, err
		}
		if err := os.MkdirAll(filepath.Dir(primaryBin), 0o700); err != nil {
			return InstallResult{}, err
		}
		_ = os.Remove(primaryBin)
		if err := os.Rename(partPath, primaryBin); err != nil {
			return InstallResult{}, fmt.Errorf("commit file %s: %w", primaryBin, err)
		}
		stats = ExtractStats{
			RawZipBytes:    downloadedBytes,
			UntrimmedBytes: downloadedBytes,
			ExtractedBytes: downloadedBytes,
			FilesExtracted: 1,
		}
		if e.Kind == "wp-core" {
			_ = pruneWPCoreCache(m.Paths.WPCoreCacheDir, 2)
		}
	}

	if !fileExists(primaryBin) {
		return InstallResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("Expected binary %s not found after extracting %s %s", primaryBin, e.ID, e.Version),
			"Verify trim rules and re-run `slpress init`.",
			false,
		)
	}

	marker := InstalledMarker{
		ID:            e.ID,
		Kind:          e.Kind,
		Branch:        e.Branch,
		Version:       e.Version,
		SHA256:        strings.ToLower(e.SHA256),
		InstalledAt:   time.Now().UTC().Format(time.RFC3339),
		ExtractStats:  stats,
		PrimaryBinary: primaryBin,
	}
	if err := writeMarker(markerPath, marker); err != nil {
		return InstallResult{}, err
	}

	m.logProgress("  [ok] %s %s installed (%.2f MB on disk)", e.ID, e.Version, float64(stats.ExtractedBytes)/(1024*1024))
	return InstallResult{
		ID:            e.ID,
		Kind:          e.Kind,
		Branch:        e.Branch,
		Version:       e.Version,
		Status:        "installed",
		SourceURL:     usedURL,
		InstallPath:   installDir,
		PrimaryBinary: primaryBin,
		Stats:         stats,
		DurationMs:    time.Since(start).Milliseconds(),
	}, nil
}

type byteProgressFn func(downloaded, totalBytes, bytesPerSec int64)

func (m *Manager) downloadWithFallback(ctx context.Context, e RuntimeEntry, destPath string, onProgress byteProgressFn) (string, int64, error) {
	urls := []string{e.URL}
	if e.ArchiveURL != "" && e.ArchiveURL != e.URL {
		urls = append(urls, e.ArchiveURL)
	}

	var lastErr error
	for i, u := range urls {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		if i > 0 {
			m.logProgress("  [fallback] %s %s switching to archive mirror...", e.ID, e.Version)
			if onProgress != nil {
				onProgress(0, 0, 0)
			}
		}
		n, err := m.downloadAndVerifySHA256(ctx, u, destPath, e.SHA256, onProgress)
		if err == nil {
			return u, n, nil
		}
		lastErr = err
		// Checksum mismatch on an actual payload should fail immediately if archive URL is identical.
		var apiErr *ipc.APIError
		if errors.As(err, &apiErr) && apiErr.Code == ipc.CodeChecksumMismatch {
			// Still allow fallback URL in case primary mirror returned a stale file.
			continue
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no download URL configured")
	}
	var apiErr *ipc.APIError
	if errors.As(lastErr, &apiErr) {
		return "", 0, apiErr
	}
	return "", 0, ipc.NewError(
		ipc.CodeOffline,
		fmt.Sprintf("Failed to download %s %s from all official URLs: %v", e.ID, e.Version, lastErr),
		"Check internet connectivity and retry `slpress init` (cached runtimes work offline).",
		true,
	)
}

// progressReader wraps an HTTP response body to emit throttled (~400 ms) byte and throughput
// updates while resetting a read-stall watchdog on every byte received.
type progressReader struct {
	r           io.Reader
	total       int64
	downloaded  int64
	startedAt   time.Time
	lastEmitAt  time.Time
	lastEmitB   int64
	onProgress  byteProgressFn
	resetStall  func()
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	if n > 0 {
		if pr.resetStall != nil {
			pr.resetStall()
		}
		pr.downloaded += int64(n)
		now := time.Now()
		if pr.onProgress != nil && (pr.lastEmitAt.IsZero() || now.Sub(pr.lastEmitAt) >= progressEmitInterval) {
			pr.emit(now)
		}
	}
	if errors.Is(err, io.EOF) && pr.onProgress != nil {
		pr.emit(time.Now())
	}
	return n, err
}

func (pr *progressReader) emit(now time.Time) {
	var bps int64
	if !pr.lastEmitAt.IsZero() {
		dt := now.Sub(pr.lastEmitAt).Seconds()
		if dt >= 0.15 {
			bps = int64(float64(pr.downloaded-pr.lastEmitB) / dt)
		}
	}
	if bps <= 0 {
		elapsed := now.Sub(pr.startedAt).Seconds()
		if elapsed > 0.05 {
			bps = int64(float64(pr.downloaded) / elapsed)
		}
	}
	pr.lastEmitAt = now
	pr.lastEmitB = pr.downloaded
	pr.onProgress(pr.downloaded, pr.total, bps)
}

func (m *Manager) downloadAndVerifySHA256(ctx context.Context, rawURL, destPath, expectedSHA256 string, onProgress byteProgressFn) (int64, error) {
	attemptCtx, attemptCancel := context.WithCancel(ctx)
	defer attemptCancel()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "SleekLocal-Press/0.1 (+https://github.com/SleekEngine/sleeklocal-press)")

	resp, err := m.HTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}

	stallTimeout := m.StallTimeout
	if stallTimeout <= 0 {
		stallTimeout = defaultDownloadStallTimeout
	}
	var stalled atomic.Bool
	stallTimer := time.AfterFunc(stallTimeout, func() {
		stalled.Store(true)
		attemptCancel()
		_ = resp.Body.Close()
	})
	defer stallTimer.Stop()

	if onProgress != nil {
		onProgress(0, resp.ContentLength, 0)
	}
	pr := &progressReader{
		r:          resp.Body,
		total:      resp.ContentLength,
		startedAt:  time.Now(),
		onProgress: onProgress,
		resetStall: func() {
			stallTimer.Reset(stallTimeout)
		},
	}

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), pr)
	stallTimer.Stop()
	closeErr := f.Close()
	if copyErr != nil {
		if stalled.Load() {
			return n, fmt.Errorf("download stalled (no data received for %s) from %s", stallTimeout.Round(time.Second), rawURL)
		}
		return n, copyErr
	}
	if closeErr != nil {
		return n, closeErr
	}

	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expectedSHA256) {
		return n, ipc.NewError(
			ipc.CodeChecksumMismatch,
			fmt.Sprintf("SHA-256 mismatch for %s: got %s, expected %s", rawURL, got, expectedSHA256),
			"Verify runtimes.json or retry later; refused to extract unverified archive.",
			false,
		)
	}
	return n, nil
}

// ListStatuses returns installation state for every entry in runtimes.json.
func (m *Manager) ListStatuses() []RuntimeStatus {
	out := make([]RuntimeStatus, 0, len(m.Manifest.Entries))
	for _, e := range m.Manifest.Entries {
		installDir, primaryBin, markerPath := m.InstallTarget(e)
		st := RuntimeStatus{
			ID:          e.ID,
			Kind:        e.Kind,
			Branch:      e.Branch,
			Version:     e.Version,
			Default:     e.Default,
			Status:      e.Status,
			InstallPath: installDir,
		}
		if marker, ok := readMarker(markerPath); ok && fileExists(primaryBin) {
			st.Installed = true
			st.PrimaryBinary = primaryBin
			st.ExtractStats = marker.ExtractStats
			if e.ArchiveType == "zip" {
				st.DiskBytes = dirSizeBytes(installDir)
			} else if fi, err := os.Stat(primaryBin); err == nil {
				st.DiskBytes = fi.Size()
			}
		}
		out = append(out, st)
	}
	return out
}

// RemoveResult reports the result of removing an installed runtime.
type RemoveResult struct {
	ID         string `json:"id"`
	Removed    bool   `json:"removed"`
	FreedBytes int64  `json:"freed_bytes"`
	Path       string `json:"path,omitempty"`
}

// Remove deletes an installed runtime by manifest ID (refusing if inUse contains it or it is a core tool).
func (m *Manager) Remove(id string, inUse map[string]bool) (RemoveResult, error) {
	e, ok := m.Manifest.FindByID(id)
	if !ok {
		return RemoveResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unknown runtime %q.", id),
			"Run `slpress runtimes list` to see available runtime IDs.",
			false,
		)
	}
	if e.Kind == "caddy" || e.Kind == "wp-cli" {
		return RemoveResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Core runtime %q is required by SleekLocal and cannot be removed.", id),
			"Use `slpress uninstall` to remove all SleekLocal runtimes.",
			false,
		)
	}
	if inUse[id] {
		return RemoveResult{}, ipc.NewError(
			ipc.CodeSiteBusy,
			fmt.Sprintf("Runtime %q is currently used by one or more sites.", id),
			"Switch those sites to another version or delete them before removing this runtime.",
			false,
		)
	}
	installDir, primaryBin, markerPath := m.InstallTarget(e)
	if !fileExists(primaryBin) && !dirExists(installDir) {
		return RemoveResult{ID: id, Removed: false, Path: installDir}, nil
	}
	var freed int64
	if e.Kind == "wp-core" {
		if fi, err := os.Stat(primaryBin); err == nil {
			freed += fi.Size()
		}
		_ = os.Remove(primaryBin)
		_ = os.Remove(markerPath)
		return RemoveResult{ID: id, Removed: true, FreedBytes: freed, Path: primaryBin}, nil
	}
	freed = dirSizeBytes(installDir)
	if err := os.RemoveAll(installDir); err != nil {
		return RemoveResult{}, fmt.Errorf("remove runtime %s (%s): %w", id, installDir, err)
	}
	return RemoveResult{ID: id, Removed: true, FreedBytes: freed, Path: installDir}, nil
}

// Prune removes all installed non-default, unused PHP/MariaDB/Xdebug runtimes not referenced in inUse.
func (m *Manager) Prune(inUse map[string]bool) ([]RemoveResult, int64, error) {
	statuses := m.ListStatuses()
	var removed []RemoveResult
	var totalFreed int64
	for _, st := range statuses {
		if !st.Installed || st.Default {
			continue
		}
		if st.Kind != "php" && st.Kind != "mariadb" && st.Kind != "xdebug" && st.Kind != "imagick" && st.Kind != "wp-sqlite-integration" && st.Kind != "cloudflared" {
			continue
		}
		if inUse[st.ID] {
			continue
		}
		res, err := m.Remove(st.ID, inUse)
		if err != nil {
			return removed, totalFreed, err
		}
		if res.Removed {
			removed = append(removed, res)
			totalFreed += res.FreedBytes
		}
	}
	return removed, totalFreed, nil
}

// PruneWPCoreCache keeps only the newest keep WordPress core zips in cacheDir and returns (removedCount, freedBytes).
func PruneWPCoreCache(cacheDir string, keep int) (int, int64, error) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	type zipItem struct {
		name string
		size int64
		mod  time.Time
	}
	var zips []zipItem
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasPrefix(ent.Name(), "wordpress-") && strings.HasSuffix(ent.Name(), ".zip") {
			if info, err := ent.Info(); err == nil {
				zips = append(zips, zipItem{name: ent.Name(), size: info.Size(), mod: info.ModTime()})
			}
		}
	}
	sort.Slice(zips, func(i, j int) bool { return zips[i].mod.After(zips[j].mod) })
	removed := 0
	var freed int64
	for i := keep; i < len(zips); i++ {
		if err := os.Remove(filepath.Join(cacheDir, zips[i].name)); err == nil {
			removed++
			freed += zips[i].size
		}
		ver := strings.TrimSuffix(strings.TrimPrefix(zips[i].name, "wordpress-"), ".zip")
		_ = os.Remove(filepath.Join(cacheDir, fmt.Sprintf(".installed-%s.json", ver)))
	}
	return removed, freed, nil
}

func pruneWPCoreCache(cacheDir string, keep int) error {
	_, _, err := PruneWPCoreCache(cacheDir, keep)
	return err
}

func readMarker(path string) (InstalledMarker, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return InstalledMarker{}, false
	}
	var m InstalledMarker
	if err := json.Unmarshal(b, &m); err != nil {
		return InstalledMarker{}, false
	}
	return m, true
}

func writeMarker(path string, marker InstalledMarker) error {
	b, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// DirSizeBytes computes total file size recursively inside a directory.
func DirSizeBytes(root string) int64 {
	return dirSizeBytes(root)
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
