//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

// TestDaemonSingleInstanceMutexDoesNotPoisonRunningJobs verifies hardening + // launching a second slpressd against the same SLPRESS_HOME — via the exact path, an NTFS junction
// alias, or a Win32 \\?\ extended-length alias — MUST exit immediately with zero side effects
// BEFORE opening state.db, clearing tmp/, or calling FailStaleRunningJobs.
func TestDaemonSingleInstanceMutexDoesNotPoisonRunningJobs(t *testing.T) {
	homeA := t.TempDir()
	homeB := t.TempDir()

	if daemonMutexName(homeA) == daemonMutexName(homeB) {
		t.Fatalf("expected isolated SLPRESS_HOME directories to produce distinct mutex names")
	}
	if !strings.HasPrefix(daemonMutexName(homeA), `Local\SleekLocal-Press-Daemon-`) {
		t.Fatalf("expected Local\\SleekLocal-Press-Daemon- prefix, got %q", daemonMutexName(homeA))
	}

	paths := config.NewPaths(homeA)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	// Put a sentinel file in tmp/ to verify duplicate slpressd does NOT clear tmp/.
	tmpSentinel := filepath.Join(paths.TmpDir, "live-download.part")
	if err := os.WriteFile(tmpSentinel, []byte("in-progress"), 0o600); err != nil {
		t.Fatalf("write tmp sentinel: %v", err)
	}

	store, err := state.Open(paths.StateDB)
	if err != nil {
		t.Fatalf("state.Open: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	jobRec := state.JobRecord{
		ID:        "job_def024_live_create",
		Kind:      "site_create",
		SiteSlug:  "live-shop",
		Status:    "running",
		Stage:     "extracting_wordpress",
		Progress:  45,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.CreateJob(context.Background(), jobRec); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// Create an NTFS junction alias pointing to homeA.
	junctionAlias := filepath.Join(t.TempDir(), "hj-alias")
	if err := sites.CreateJunction(junctionAlias, homeA); err != nil {
		t.Fatalf("CreateJunction(%s -> %s): %v", junctionAlias, homeA, err)
	}
	defer sites.RemoveJunctionOnly(junctionAlias)

	// Extended-length Win32 \\?\ alias for homeA.
	extendedAlias := `\\?\` + homeA

	// Canonicalization must collapse exact path, junction alias, and \\?\ alias to identical mutex names.
	if daemonMutexName(junctionAlias) != daemonMutexName(homeA) {
		t.Fatalf(" regression: junction alias mutex %q != real home mutex %q", daemonMutexName(junctionAlias), daemonMutexName(homeA))
	}
	if daemonMutexName(extendedAlias) != daemonMutexName(homeA) {
		t.Fatalf("\\\\?\\ alias mutex %q != real home mutex %q", daemonMutexName(extendedAlias), daemonMutexName(homeA))
	}

	// Simulate active slpressd #1 holding the dual lock (slpressd.lock + canonicalized Named Mutex).
	lock1, acquired1, err := acquireDaemonLock(homeA)
	if err != nil || !acquired1 {
		t.Fatalf("expected first daemon lock acquisition to succeed, got acquired=%v err=%v", acquired1, err)
	}
	defer lock1.Release()

	// Isolated SLPRESS_HOME B MUST NOT collide with A.
	lockB, acquiredB, err := acquireDaemonLock(homeB)
	if err != nil || !acquiredB {
		t.Fatalf("expected isolated homeB lock acquisition to succeed, got acquired=%v err=%v", acquiredB, err)
	}
	lockB.Release()

	// Test all three alias spellings: exact path, NTFS junction alias, and \\?\ extended-length alias.
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "exact_path", path: homeA},
		{name: "junction_alias", path: junctionAlias},
		{name: "extended_prefix_alias", path: extendedAlias},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SLPRESS_HOME", tc.path)
			start := time.Now()
			exitCode := runServe(nil)
			elapsed := time.Since(start)
			if exitCode != 0 {
				t.Fatalf("expected duplicate runServe(%s) to exit cleanly with code 0, got %d", tc.name, exitCode)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("expected duplicate runServe(%s) to exit immediately, took %v", tc.name, elapsed)
			}

			// Verify active background job in state.db was NOT poisoned to "failed"!
			gotJob, err := store.GetJob(context.Background(), jobRec.ID)
			if err != nil {
				t.Fatalf("GetJob after duplicate runServe(%s): %v", tc.name, err)
			}
			if gotJob.Status != "running" || gotJob.Stage != "extracting_wordpress" {
				t.Fatalf("regression (%s): duplicate slpressd poisoned active job! got status=%q stage=%q err=%q",
					tc.name, gotJob.Status, gotJob.Stage, gotJob.ErrorJSON)
			}

			// Verify tmp/ sentinel file was NOT wiped!
			if _, err := os.Stat(tmpSentinel); err != nil {
				t.Fatalf("regression (%s): duplicate slpressd wiped tmp/ directory: %v", tc.name, err)
			}
		})
	}
}

// TestRPCHandlerPanicRecoveryKQ18 verifies that an unexpected panic inside any RPC handler
// is cleanly recovered and converted into a structured INTERNAL_ERROR without crashing slpressd.
func TestRPCHandlerPanicRecoveryKQ18(t *testing.T) {
	// Constructing a DaemonServer with nil store forces a nil-pointer dereference inside rpcSiteList.
	ds := &DaemonServer{}
	res, err := ds.handleRPC(context.Background(), 1234, ipc.RPCRequest{Op: ipc.OpSiteList})
	if res != nil {
		t.Fatalf("expected nil result on recovered panic, got %#v", res)
	}
	if err == nil {
		t.Fatalf("expected structured error from recovered RPC panic, got nil")
	}
	apiErr := ipc.AsAPIError(err)
	if apiErr.Code != ipc.CodeInternalError {
		t.Fatalf("expected CodeInternalError, got %s (%s)", apiErr.Code, apiErr.Message)
	}
	if !strings.Contains(apiErr.Hint, "daemon stayed online") {
		t.Fatalf("expected recovery hint mentioning daemon stayed online, got %q", apiErr.Hint)
	}
}
