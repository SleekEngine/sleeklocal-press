//go:build windows

package gc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/snapshot"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

const (
	MaxLogSizeBytes  = 10 * 1024 * 1024 // 10 MB
	MaxLogBackups    = 2
	MaxAutoSnapshots = snapshot.MaxAutoSnapshotsPerSite // 5
	MaxMailPerSite   = 500
	MaxMailAgeDays   = 14
	MaxWPCoreZips    = 2
)

// Result summarizes disk cleanup performed by `slpress gc`.
type Result struct {
	AutoSnapshotsRemoved int   `json:"auto_snapshots_removed"`
	LogsRotated          int   `json:"logs_rotated"`
	MailPruned           int64 `json:"mail_pruned"`
	WPCoreZipsRemoved    int   `json:"wp_core_zips_removed"`
	TmpFilesRemoved      int   `json:"tmp_files_removed"`
	FreedBytes           int64 `json:"freed_bytes"`
	HomeDiskBytes        int64 `json:"home_disk_bytes"`
}

// Run enforces all SleekLocal disk retention limits:
// - Auto-snapshots: keep last 5 per site (manual snapshots untouched)
// - Logs: rotate debug.log, php-error.log, caddy-error.log, mariadb error logs, slpressd.log at 10 MB, keep 2
// - Mail: keep last 500 messages or 14 days per site
// - WP core cache: keep newest 2 core zips
// - tmp\: remove stale downloads & temporary files cleanly
func Run(ctx context.Context, paths config.Paths, store *state.Store, siteSlugs []string) (Result, error) {
	var res Result

	// 1. Per-site auto-snapshot cap (5) & site log rotation (10 MB x 2).
	for _, slug := range siteSlugs {
		sp := paths.SitePathsFor(slug)
		n, freed, _ := snapshot.PruneAuto(sp, MaxAutoSnapshots)
		res.AutoSnapshotsRemoved += n
		res.FreedBytes += freed

		siteLogs := []string{
			filepath.Join(sp.PublicDir, "wp-content", "debug.log"),
			sp.PHPErrorLog,
		}
		for _, lp := range siteLogs {
			rot, lf := rotateAndPruneLog(lp, MaxLogSizeBytes, MaxLogBackups)
			if rot {
				res.LogsRotated++
			}
			res.FreedBytes += lf
		}
	}

	// 2. Global logs rotation (10 MB x 2).
	if entries, err := os.ReadDir(paths.LogsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".log") {
				continue
			}
			if strings.EqualFold(ent.Name(), "audit.log") {
				continue
			}
			lp := filepath.Join(paths.LogsDir, ent.Name())
			rot, lf := rotateAndPruneLog(lp, MaxLogSizeBytes, MaxLogBackups)
			if rot {
				res.LogsRotated++
			}
			res.FreedBytes += lf
		}
	}

	// 3. Mail retention (500 msgs / 14 days per site).
	if store != nil {
		pruned, mailBytes, err := store.PruneMail(ctx, MaxMailPerSite, MaxMailAgeDays)
		if err == nil {
			res.MailPruned = pruned
			res.FreedBytes += mailBytes
		}
	}

	// 4. WP core cache retention (newest 2 zips).
	wpRemoved, wpFreed, _ := runtimes.PruneWPCoreCache(paths.WPCoreCacheDir, MaxWPCoreZips)
	res.WPCoreZipsRemoved = wpRemoved
	res.FreedBytes += wpFreed

	// 5. Clean tmp\ subdirectories (downloads, wp-cli, php temp files; skip locked files gracefully).
	for _, dir := range []string{paths.TmpDownloads, paths.TmpWPCLI, paths.TmpPHP} {
		cnt, freed := cleanDirFiles(dir)
		res.TmpFilesRemoved += cnt
		res.FreedBytes += freed
	}

	res.HomeDiskBytes = runtimes.DirSizeBytes(paths.Home)
	return res, nil
}

// RotateAndPruneLog rotates path when >= maxBytes keeping at most keep backups (.1..keep),
// and removes any older .N backups beyond keep.
func RotateAndPruneLog(path string, maxBytes int64, keep int) (bool, int64) {
	return rotateAndPruneLog(path, maxBytes, keep)
}

func rotateAndPruneLog(path string, maxBytes int64, keep int) (bool, int64) {
	var freed int64
	rotated := false

	// Always prune extra backups > keep (.3, .4, ...).
	for i := keep + 1; i <= keep+10; i++ {
		extra := fmt.Sprintf("%s.%d", path, i)
		if fi, err := os.Stat(extra); err == nil {
			if os.Remove(extra) == nil {
				freed += fi.Size()
			}
		}
	}

	fi, err := os.Stat(path)
	if err != nil || fi.Size() < maxBytes {
		return rotated, freed
	}

	oldest := fmt.Sprintf("%s.%d", path, keep)
	if oldFi, err := os.Stat(oldest); err == nil {
		if os.Remove(oldest) == nil {
			freed += oldFi.Size()
		}
	}
	for i := keep; i >= 2; i-- {
		src := fmt.Sprintf("%s.%d", path, i-1)
		dst := fmt.Sprintf("%s.%d", path, i)
		_ = os.Rename(src, dst)
	}
	dst1 := fmt.Sprintf("%s.1", path)
	if err := os.Rename(path, dst1); err == nil {
		rotated = true
	} else {
		// If file is currently held open on Windows, copy & truncate cleanly.
		if raw, rErr := os.ReadFile(path); rErr == nil {
			if wErr := os.WriteFile(dst1, raw, 0o600); wErr == nil {
				if tErr := os.Truncate(path, 0); tErr == nil {
					rotated = true
				}
			}
		}
	}
	return rotated, freed
}

func cleanDirFiles(dir string) (int, int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	count := 0
	var freed int64
	for _, ent := range entries {
		p := filepath.Join(dir, ent.Name())
		var sz int64
		if ent.IsDir() {
			sz = runtimes.DirSizeBytes(p)
		} else if info, err := ent.Info(); err == nil {
			sz = info.Size()
		}
		if err := os.RemoveAll(p); err == nil {
			count++
			freed += sz
		}
	}
	return count, freed
}
