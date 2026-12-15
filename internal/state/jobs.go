package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrJobNotFound = errors.New("job not found")

// JobRecord mirrors a row in the jobs table inside state.db.
type JobRecord struct {
	ID         string `json:"job_id"`
	Kind       string `json:"kind"`
	SiteSlug   string `json:"site_slug,omitempty"`
	Status     string `json:"status"` // "running", "completed", "failed"
	Stage      string `json:"stage"`
	Progress   int    `json:"progress"`
	ResultJSON string `json:"result_json,omitempty"`
	ErrorJSON  string `json:"error_json,omitempty"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// CreateJob inserts a new async background job into state.db.
func (s *Store) CreateJob(ctx context.Context, j JobRecord) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if j.CreatedAt == "" {
		j.CreatedAt = now
	}
	if j.UpdatedAt == "" {
		j.UpdatedAt = now
	}
	if j.Status == "" {
		j.Status = "running"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (id, kind, site_slug, status, stage, progress, result_json, error_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.Kind, j.SiteSlug, j.Status, j.Stage, j.Progress, j.ResultJSON, j.ErrorJSON, j.CreatedAt, j.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create job %q: %w", j.ID, err)
	}
	return nil
}

// UpdateJobStage updates the live progress stage of a running job.
func (s *Store) UpdateJobStage(ctx context.Context, id, stage string, progress int) error {
	if progress < 0 {
		progress = 0
	}
	if progress > 99 {
		progress = 99
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET stage = ?, progress = ?, updated_at = ?
		WHERE id = ? AND status = 'running'
	`, stage, progress, now, id)
	return err
}

// CompleteJob marks a job completed with its serialized JSON result payload.
func (s *Store) CompleteJob(ctx context.Context, id, stage, resultJSON string) error {
	if stage == "" {
		stage = "completed"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'completed', stage = ?, progress = 100, result_json = ?, error_json = '', updated_at = ?
		WHERE id = ?
	`, stage, resultJSON, now, id)
	return err
}

// FailJob marks a job failed with its serialized APIError JSON payload.
func (s *Store) FailJob(ctx context.Context, id, stage, errorJSON string) error {
	if stage == "" {
		stage = "failed"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', stage = ?, error_json = ?, updated_at = ?
		WHERE id = ?
	`, stage, errorJSON, now, id)
	return err
}

// GetJob retrieves a single job by ID.
func (s *Store) GetJob(ctx context.Context, id string) (JobRecord, error) {
	var j JobRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id, kind, site_slug, status, stage, progress, result_json, error_json, created_at, updated_at
		FROM jobs WHERE id = ?
	`, id).Scan(&j.ID, &j.Kind, &j.SiteSlug, &j.Status, &j.Stage, &j.Progress, &j.ResultJSON, &j.ErrorJSON, &j.CreatedAt, &j.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return JobRecord{}, ErrJobNotFound
	}
	if err != nil {
		return JobRecord{}, fmt.Errorf("get job %q: %w", id, err)
	}
	return j, nil
}

// ListJobs returns recent jobs ordered newest-first, optionally filtered by siteSlug and/or status.
func (s *Store) ListJobs(ctx context.Context, siteSlug, status string, limit int) ([]JobRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var conds []string
	var args []any
	if strings.TrimSpace(siteSlug) != "" {
		conds = append(conds, "site_slug = ?")
		args = append(args, strings.TrimSpace(siteSlug))
	}
	if strings.TrimSpace(status) != "" {
		conds = append(conds, "status = ?")
		args = append(args, strings.ToLower(strings.TrimSpace(status)))
	}
	query := `SELECT id, kind, site_slug, status, stage, progress, result_json, error_json, created_at, updated_at FROM jobs`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	var out []JobRecord
	for rows.Next() {
		var j JobRecord
		if err := rows.Scan(&j.ID, &j.Kind, &j.SiteSlug, &j.Status, &j.Stage, &j.Progress, &j.ResultJSON, &j.ErrorJSON, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan job row: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// FailStaleRunningJobs marks any jobs left in "running" state from a previous daemon crash as failed.
func (s *Store) FailStaleRunningJobs(ctx context.Context, errorJSON string) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `
		UPDATE jobs
		SET status = 'failed', stage = 'interrupted', error_json = ?, updated_at = ?
		WHERE status = 'running'
	`, errorJSON, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
