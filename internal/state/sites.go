package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// SiteRecord mirrors a row in the `sites` table inside state.db.
type SiteRecord struct {
	Slug         string
	Port         int
	Domain       string
	HTTPSEnabled bool
	HTTPSPort    int
	PHPVersion   string
	DBMode       string
	DBVersion    string
	Protected    bool
	Group        string
	TagsJSON     string
	Status       string
	CreatedAt    string
	UpdatedAt    string
}

// ErrSiteNotFound is returned when a slug is not present in state.db.
var ErrSiteNotFound = errors.New("site not found")

// ListSites returns all registered sites ordered by slug.
func (s *Store) ListSites(ctx context.Context) ([]SiteRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT slug, port, domain, https_enabled, https_port, php_version, db_mode, db_version, protected, site_group, tags_json, status, created_at, updated_at
		FROM sites
		ORDER BY slug ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	defer rows.Close()

	var out []SiteRecord
	for rows.Next() {
		var r SiteRecord
		var httpsInt, protInt int
		if err := rows.Scan(
			&r.Slug, &r.Port, &r.Domain, &httpsInt, &r.HTTPSPort,
			&r.PHPVersion, &r.DBMode, &r.DBVersion,
			&protInt, &r.Group, &r.TagsJSON, &r.Status, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan site row: %w", err)
		}
		r.HTTPSEnabled = httpsInt != 0
		r.Protected = protInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSite retrieves a single site by slug.
func (s *Store) GetSite(ctx context.Context, slug string) (SiteRecord, error) {
	var r SiteRecord
	var httpsInt, protInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT slug, port, domain, https_enabled, https_port, php_version, db_mode, db_version, protected, site_group, tags_json, status, created_at, updated_at
		FROM sites
		WHERE slug = ?
	`, slug).Scan(
		&r.Slug, &r.Port, &r.Domain, &httpsInt, &r.HTTPSPort,
		&r.PHPVersion, &r.DBMode, &r.DBVersion,
		&protInt, &r.Group, &r.TagsJSON, &r.Status, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SiteRecord{}, ErrSiteNotFound
	}
	if err != nil {
		return SiteRecord{}, fmt.Errorf("get site %q: %w", slug, err)
	}
	r.HTTPSEnabled = httpsInt != 0
	r.Protected = protInt != 0
	return r, nil
}

// UpsertSite inserts or updates a site record.
func (s *Store) UpsertSite(ctx context.Context, r SiteRecord) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	if r.UpdatedAt == "" {
		r.UpdatedAt = now
	}
	if r.Status == "" {
		r.Status = "stopped"
	}
	if r.TagsJSON == "" {
		r.TagsJSON = "[]"
	}
	httpsInt := 0
	if r.HTTPSEnabled {
		httpsInt = 1
	}
	protInt := 0
	if r.Protected {
		protInt = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sites (slug, port, domain, https_enabled, https_port, php_version, db_mode, db_version, protected, site_group, tags_json, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			port = excluded.port,
			domain = excluded.domain,
			https_enabled = excluded.https_enabled,
			https_port = excluded.https_port,
			php_version = excluded.php_version,
			db_mode = excluded.db_mode,
			db_version = excluded.db_version,
			protected = excluded.protected,
			site_group = excluded.site_group,
			tags_json = excluded.tags_json,
			status = excluded.status,
			updated_at = excluded.updated_at
	`, r.Slug, r.Port, r.Domain, httpsInt, r.HTTPSPort, r.PHPVersion, r.DBMode, r.DBVersion, protInt, r.Group, r.TagsJSON, r.Status, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: sites.port") {
			return ipc.NewError(
				ipc.CodePortInUse,
				fmt.Sprintf("Port %d is already assigned to another SleekLocal site.", r.Port),
				"Retry the command to allocate the next free port automatically.",
				true,
			)
		}
		return fmt.Errorf("upsert site %q: %w", r.Slug, err)
	}
	return nil
}

// UpdateSiteStatus updates only status and updated_at for slug.
func (s *Store) UpdateSiteStatus(ctx context.Context, slug, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `UPDATE sites SET status = ?, updated_at = ? WHERE slug = ?`, status, now, slug)
	if err != nil {
		return fmt.Errorf("update site status %q: %w", slug, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrSiteNotFound
	}
	return nil
}

// ResetAllSiteStatuses sets all sites to the given status (e.g. "stopped" on daemon boot/shutdown).
func (s *Store) ResetAllSiteStatuses(ctx context.Context, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `UPDATE sites SET status = ?, updated_at = ?`, status, now)
	return err
}

// DeleteSite removes a site row from state.db.
func (s *Store) DeleteSite(ctx context.Context, slug string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sites WHERE slug = ?`, slug)
	return err
}
