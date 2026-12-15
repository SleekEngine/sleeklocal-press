package state

import (
	"context"
	"fmt"
	"time"
)

// MailRecord represents a captured local email stored in state.db.
type MailRecord struct {
	ID         int64  `json:"id"`
	SiteSlug   string `json:"site_slug"`
	Sender     string `json:"sender"`
	Recipients string `json:"recipients"`
	Subject    string `json:"subject"`
	BodyText   string `json:"body_text,omitempty"`
	BodyHTML   string `json:"body_html,omitempty"`
	RawSize    int64  `json:"raw_size"`
	ReceivedAt string `json:"received_at"`
}

// InsertMail stores a captured email message for a site.
func (s *Store) InsertMail(ctx context.Context, m MailRecord) (int64, error) {
	if m.ReceivedAt == "" {
		m.ReceivedAt = time.Now().UTC().Format(time.RFC3339)
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO mail (site_slug, sender, recipients, subject, body_text, body_html, raw_size, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, m.SiteSlug, m.Sender, m.Recipients, m.Subject, m.BodyText, m.BodyHTML, m.RawSize, m.ReceivedAt)
	if err != nil {
		return 0, fmt.Errorf("insert mail for %q: %w", m.SiteSlug, err)
	}
	return res.LastInsertId()
}

// ListMail returns captured emails for slug (newest first), capped at limit (default 50).
func (s *Store) ListMail(ctx context.Context, slug string, limit int, includeBody bool) ([]MailRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, site_slug, sender, recipients, subject, body_text, body_html, raw_size, received_at
		FROM mail
		WHERE site_slug = ?
		ORDER BY received_at DESC, id DESC
		LIMIT ?
	`, slug, limit)
	if err != nil {
		return nil, fmt.Errorf("list mail for %q: %w", slug, err)
	}
	defer rows.Close()

	var out []MailRecord
	for rows.Next() {
		var m MailRecord
		if err := rows.Scan(&m.ID, &m.SiteSlug, &m.Sender, &m.Recipients, &m.Subject, &m.BodyText, &m.BodyHTML, &m.RawSize, &m.ReceivedAt); err != nil {
			return nil, fmt.Errorf("scan mail row: %w", err)
		}
		if !includeBody {
			m.BodyText = ""
			m.BodyHTML = ""
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ClearMail deletes all captured emails for a site and returns the number of removed rows.
func (s *Store) ClearMail(ctx context.Context, slug string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mail WHERE site_slug = ?`, slug)
	if err != nil {
		return 0, fmt.Errorf("clear mail for %q: %w", slug, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PruneMail enforces retention limits across all sites:
// - delete messages older than maxAgeDays (default 14)
// - keep at most maxPerSite newest messages per site (default 500)
// Returns (deletedCount, reclaimedBytes, error).
func (s *Store) PruneMail(ctx context.Context, maxPerSite int, maxAgeDays int) (int64, int64, error) {
	if maxPerSite <= 0 {
		maxPerSite = 500
	}
	if maxAgeDays <= 0 {
		maxAgeDays = 14
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -maxAgeDays).Format(time.RFC3339)

	var oldBytes int64
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(raw_size), 0) FROM mail WHERE received_at < ?`, cutoff).Scan(&oldBytes)
	resOld, err := s.db.ExecContext(ctx, `DELETE FROM mail WHERE received_at < ?`, cutoff)
	if err != nil {
		return 0, 0, fmt.Errorf("prune expired mail: %w", err)
	}
	deletedOld, _ := resOld.RowsAffected()

	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT site_slug FROM mail`)
	if err != nil {
		return deletedOld, oldBytes, fmt.Errorf("list mail sites: %w", err)
	}
	var slugs []string
	for rows.Next() {
		var sl string
		if scanErr := rows.Scan(&sl); scanErr == nil {
			slugs = append(slugs, sl)
		}
	}
	_ = rows.Close()

	var totalDeleted = deletedOld
	var totalBytes = oldBytes
	for _, sl := range slugs {
		var overBytes int64
		_ = s.db.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(raw_size), 0) FROM mail
			WHERE site_slug = ? AND id NOT IN (
				SELECT id FROM mail WHERE site_slug = ? ORDER BY received_at DESC, id DESC LIMIT ?
			)
		`, sl, sl, maxPerSite).Scan(&overBytes)

		resOver, err := s.db.ExecContext(ctx, `
			DELETE FROM mail
			WHERE site_slug = ? AND id NOT IN (
				SELECT id FROM mail WHERE site_slug = ? ORDER BY received_at DESC, id DESC LIMIT ?
			)
		`, sl, sl, maxPerSite)
		if err != nil {
			return totalDeleted, totalBytes, fmt.Errorf("prune mail cap for %q: %w", sl, err)
		}
		n, _ := resOver.RowsAffected()
		totalDeleted += n
		totalBytes += overBytes
	}
	return totalDeleted, totalBytes, nil
}
