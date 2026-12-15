//go:build windows

package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

func TestPHPPoolStopNilAndPartialSafe(t *testing.T) {
	// 1. Nil receiver must never panic.
	var nilPool *PHPPool
	if err := nilPool.Stop(); err != nil {
		t.Fatalf("nilPool.Stop() error = %v", err)
	}
	if ups := nilPool.Upstreams(); len(ups) != 0 {
		t.Fatalf("nilPool.Upstreams() = %v", ups)
	}
	_ = nilPool.Snapshot()

	// 2. Partially populated workers slice (worker 0 present with nil proc, worker 1 nil) must never panic.
	partial := &PHPPool{
		slug:    "partial-test",
		workers: []*phpWorker{{port: 19991}, nil},
	}
	if ups := partial.Upstreams(); len(ups) != 1 || ups[0] != "127.0.0.1:19991" {
		t.Fatalf("partial.Upstreams() = %v", ups)
	}
	snap := partial.Snapshot()
	if snap.WorkersRunning != 0 {
		t.Fatalf("expected 0 running workers, got %d", snap.WorkersRunning)
	}
	if err := partial.Stop(); err != nil {
		t.Fatalf("partial.Stop() error = %v", err)
	}
	// Idempotent second Stop.
	if err := partial.Stop(); err != nil {
		t.Fatalf("second partial.Stop() error = %v", err)
	}
}

func TestStartPHPPoolFailureNoPanic(t *testing.T) {
	home := t.TempDir()
	paths := config.NewPaths(home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	site := config.SiteManifest{
		Slug:       "broken-pool",
		PHPVersion: "8.4",
		DBMode:     "sqlite",
	}
	sitePaths := paths.SitePathsFor(site.Slug)
	if err := os.MkdirAll(sitePaths.Root, 0o755); err != nil {
		t.Fatalf("mkdir site root: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(paths.PHPDir, "8.4"), 0o755); err != nil {
		t.Fatalf("mkdir php dir: %v", err)
	}

	job, err := NewJob()
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}
	defer job.Close()

	// php-cgi.exe does not exist in the temp PHP dir, so worker 0 fails while worker 1 is nil.
	pool, err := StartPHPPoolWithOptions(context.Background(), paths, site, sitePaths, 2, job, false)
	if err == nil {
		_ = pool.Stop()
		t.Fatalf("expected StartPHPPoolWithOptions to fail with missing php-cgi.exe")
	}
}
