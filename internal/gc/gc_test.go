//go:build windows

package gc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/snapshot"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

func TestGCRetentionLimits(t *testing.T) {
	home := t.TempDir()
	paths := config.NewPaths(home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	store, err := state.Open(paths.StateDB)
	if err != nil {
		t.Fatalf("state.Open: %v", err)
	}
	defer store.Close()

	sp := paths.SitePathsFor("demo")
	if err := sp.EnsureDirs(); err != nil {
		t.Fatalf("sp.EnsureDirs: %v", err)
	}

	// 1. Seed 7 auto-snapshots + 2 manual snapshots -> GC must keep 5 auto and BOTH manual.
	baseTime := time.Now().UTC().Add(-2 * time.Hour)
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("20261212-10000%d-auto", i)
		dir := filepath.Join(sp.SnapshotsDir, id)
		_ = os.MkdirAll(dir, 0o700)
		meta := snapshot.Metadata{
			ID: id, Slug: "demo", Label: "auto", Kind: "auto",
			CreatedAt: baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
		}
		raw, _ := json.Marshal(meta)
		_ = os.WriteFile(filepath.Join(dir, "snapshot.json"), raw, 0o600)
		_ = os.WriteFile(filepath.Join(dir, "database.sql"), make([]byte, 2048), 0o600)
	}
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("20261212-09000%d-manual", i)
		dir := filepath.Join(sp.SnapshotsDir, id)
		_ = os.MkdirAll(dir, 0o700)
		meta := snapshot.Metadata{
			ID: id, Slug: "demo", Label: "manual", Kind: "manual",
			CreatedAt: baseTime.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339),
		}
		raw, _ := json.Marshal(meta)
		_ = os.WriteFile(filepath.Join(dir, "snapshot.json"), raw, 0o600)
		_ = os.WriteFile(filepath.Join(dir, "database.sql"), make([]byte, 2048), 0o600)
	}

	// 2. Seed oversized > 10 MB debug.log + stale .3 backup.
	debugLog := filepath.Join(sp.PublicDir, "wp-content", "debug.log")
	_ = os.MkdirAll(filepath.Dir(debugLog), 0o700)
	_ = os.WriteFile(debugLog, make([]byte, MaxLogSizeBytes+1024), 0o600)
	_ = os.WriteFile(debugLog+".3", make([]byte, 4096), 0o600)

	// 3. Seed 3 WP core cache zips -> GC must keep newest 2.
	for i, ver := range []string{"7.0", "7.1", "7.2"} {
		zp := filepath.Join(paths.WPCoreCacheDir, fmt.Sprintf("wordpress-%s.zip", ver))
		_ = os.WriteFile(zp, make([]byte, 1024), 0o600)
		mt := time.Now().Add(time.Duration(i-3) * time.Hour)
		_ = os.Chtimes(zp, mt, mt)
	}

	// 4. Seed expired mail (> 14 days old) + recent mail.
	ctx := context.Background()
	_, _ = store.InsertMail(ctx, state.MailRecord{
		SiteSlug: "demo", Sender: "a@b.test", Recipients: "u@b.test", Subject: "old",
		RawSize: 512, ReceivedAt: time.Now().UTC().AddDate(0, 0, -20).Format(time.RFC3339),
	})
	_, _ = store.InsertMail(ctx, state.MailRecord{
		SiteSlug: "demo", Sender: "a@b.test", Recipients: "u@b.test", Subject: "fresh",
		RawSize: 512, ReceivedAt: time.Now().UTC().Format(time.RFC3339),
	})

	// 5. Seed tmp download file.
	_ = os.WriteFile(filepath.Join(paths.TmpDownloads, "stale.part"), make([]byte, 4096), 0o600)

	res, err := Run(ctx, paths, store, []string{"demo"})
	if err != nil {
		t.Fatalf("gc.Run: %v", err)
	}
	if res.AutoSnapshotsRemoved != 2 {
		t.Fatalf("expected 2 auto snapshots removed, got %d", res.AutoSnapshotsRemoved)
	}
	snaps, _ := snapshot.List(sp)
	if len(snaps) != 7 {
		t.Fatalf("expected 7 remaining snapshots (5 auto + 2 manual), got %d", len(snaps))
	}
	if res.LogsRotated < 1 {
		t.Fatalf("expected debug.log to be rotated, got %d", res.LogsRotated)
	}
	if _, err := os.Stat(debugLog + ".1"); err != nil {
		t.Fatalf("expected debug.log.1 after rotation: %v", err)
	}
	if _, err := os.Stat(debugLog + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected stale debug.log.3 removed")
	}
	if res.WPCoreZipsRemoved != 1 {
		t.Fatalf("expected 1 old WP core zip pruned, got %d", res.WPCoreZipsRemoved)
	}
	if res.MailPruned != 1 {
		t.Fatalf("expected 1 expired mail pruned, got %d", res.MailPruned)
	}
	if res.TmpFilesRemoved < 1 {
		t.Fatalf("expected stale tmp download file cleaned, got %d", res.TmpFilesRemoved)
	}
}
