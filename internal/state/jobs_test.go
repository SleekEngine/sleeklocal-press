package state

import (
	"context"
	"path/filepath"
	"testing"
)

func TestJobsLifecycleAndStaleRecovery(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open state.db: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.CreateJob(ctx, JobRecord{
		ID:       "job_001",
		Kind:     "site_create",
		SiteSlug: "demo",
		Status:   "running",
		Stage:    "extracting_wp",
		Progress: 15,
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if err := store.UpdateJobStage(ctx, "job_001", "installing_wp", 60); err != nil {
		t.Fatalf("UpdateJobStage: %v", err)
	}

	j, err := store.GetJob(ctx, "job_001")
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if j.Status != "running" || j.Stage != "installing_wp" || j.Progress != 60 {
		t.Fatalf("unexpected running job: %+v", j)
	}

	if err := store.CompleteJob(ctx, "job_001", "done", `{"slug":"demo"}`); err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}
	j, err = store.GetJob(ctx, "job_001")
	if err != nil {
		t.Fatalf("GetJob completed: %v", err)
	}
	if j.Status != "completed" || j.Progress != 100 || j.ResultJSON != `{"slug":"demo"}` {
		t.Fatalf("unexpected completed job: %+v", j)
	}

	// Create a second running job and verify FailStaleRunningJobs recovers it.
	if err := store.CreateJob(ctx, JobRecord{
		ID:       "job_002",
		Kind:     "site_clone",
		SiteSlug: "demo",
		Status:   "running",
		Stage:    "copying_files",
		Progress: 40,
	}); err != nil {
		t.Fatalf("CreateJob 2: %v", err)
	}

	n, err := store.FailStaleRunningJobs(ctx, `{"code":"INTERNAL_ERROR","message":"restarted"}`)
	if err != nil {
		t.Fatalf("FailStaleRunningJobs: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 stale job failed, got %d", n)
	}

	list, err := store.ListJobs(ctx, "demo", "", 10)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(list))
	}
}
