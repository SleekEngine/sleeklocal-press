//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/mail"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/snapshot"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

// daemonMailSink connects internal/mail.Server to slpressd's state.Store.
type daemonMailSink struct {
	d *DaemonServer
}

func (s daemonMailSink) HasSite(ctx context.Context, slug string) bool {
	if config.ValidateSlug(slug) != nil {
		return false
	}
	_, err := s.d.store.GetSite(ctx, slug)
	return err == nil
}

func (s daemonMailSink) StoreMail(ctx context.Context, msg mail.CapturedMessage) error {
	_, err := s.d.store.InsertMail(ctx, state.MailRecord{
		SiteSlug:   msg.SiteSlug,
		Sender:     msg.Sender,
		Recipients: msg.Recipients,
		Subject:    msg.Subject,
		BodyText:   msg.BodyText,
		BodyHTML:   msg.BodyHTML,
		RawSize:    msg.RawSize,
		ReceivedAt: msg.ReceivedAt,
	})
	if err != nil {
		return err
	}
	// Enforce bounded disk retention (500 msgs / 14 days per site).
	_, _, _ = s.d.store.PruneMail(ctx, mail.MaxMessagesPerSite, mail.MaxMessageAgeDays)
	return nil
}

func (d *DaemonServer) smtpPort() int {
	if d.smtpSrv != nil && d.smtpSrv.Port() > 0 {
		return d.smtpSrv.Port()
	}
	if d.cfg.SMTPPort > 0 {
		return d.cfg.SMTPPort
	}
	return mail.DefaultSMTPPort
}

func (d *DaemonServer) smtpStatus() ipc.ServiceStatusInfo {
	st := ipc.ServiceStatusInfo{
		Name: "smtp",
		Port: d.smtpPort(),
	}
	if d.smtpSrv != nil && d.smtpSrv.Running() {
		st.Running = true
		st.Endpoint = fmt.Sprintf("127.0.0.1:%d", d.smtpSrv.Port())
		st.Transport = "tcp_loopback"
		st.LastError = d.smtpSrv.LastError()
	}
	return st
}

func (d *DaemonServer) activeMariaDBPort() int {
	if d.mariadb != nil {
		if st := d.mariadb.Status(); st.Port > 0 {
			return st.Port
		}
	}
	if d.cfg.MariaDBPort > 0 {
		return d.cfg.MariaDBPort
	}
	return 3307
}

func (d *DaemonServer) siteFastCGIEnv(sp config.SitePaths) map[string]string {
	env := map[string]string{
		"SLEEK_HOST_KEY":         sp.HostKeyFile,
		"SLEEK_LOGIN_TOKEN_FILE": sp.LoginTokFile,
		"SLEEK_SMTP_PORT":        fmt.Sprintf("%d", d.smtpPort()),
		"SLEEK_DB_HOST":          fmt.Sprintf("127.0.0.1:%d", d.activeMariaDBPort()),
	}
	if d.smtpSrv != nil && d.smtpSrv.Running() {
		env["SLEEK_SMTP_ACTIVE"] = "1"
	}
	return env
}

// --- Async Job Runner ---

func newJobID() string {
	var rb [6]byte
	_, _ = rand.Read(rb[:])
	return fmt.Sprintf("job_%x_%s", time.Now().UTC().UnixMilli(), hex.EncodeToString(rb[:]))
}

func jobRecordToInfo(rec state.JobRecord) ipc.JobInfo {
	info := ipc.JobInfo{
		JobID:     rec.ID,
		Kind:      rec.Kind,
		SiteSlug:  rec.SiteSlug,
		Status:    rec.Status,
		Stage:     rec.Stage,
		Progress:  rec.Progress,
		CreatedAt: rec.CreatedAt,
		UpdatedAt: rec.UpdatedAt,
	}
	if strings.TrimSpace(rec.ResultJSON) != "" {
		info.Result = json.RawMessage(rec.ResultJSON)
	}
	if strings.TrimSpace(rec.ErrorJSON) != "" {
		var apiErr ipc.APIError
		if err := json.Unmarshal([]byte(rec.ErrorJSON), &apiErr); err == nil {
			info.Error = &apiErr
		}
	}
	return info
}

func (d *DaemonServer) setJobMirror(info ipc.JobInfo) {
	d.jobMirrorMu.Lock()
	if d.jobMirror == nil {
		d.jobMirror = make(map[string]ipc.JobInfo)
	}
	d.jobMirror[info.JobID] = info
	// Keep in-memory mirror bounded so idle RAM never grows across long daemon uptime.
	if len(d.jobMirror) > 200 {
		for k, v := range d.jobMirror {
			if v.Status != "running" && k != info.JobID {
				delete(d.jobMirror, k)
				if len(d.jobMirror) <= 150 {
					break
				}
			}
		}
	}
	d.jobMirrorMu.Unlock()
}

func (d *DaemonServer) getJobMirror(jobID string) (ipc.JobInfo, bool) {
	d.jobMirrorMu.RLock()
	info, ok := d.jobMirror[jobID]
	d.jobMirrorMu.RUnlock()
	return info, ok
}

func (d *DaemonServer) startAsyncJob(
	kind string,
	siteSlug string,
	initialStage string,
	fn func(ctx context.Context, setStage func(stage string, progress int)) (any, error),
) (ipc.JobInfo, error) {
	id := newJobID()
	now := time.Now().UTC().Format(time.RFC3339)
	rec := state.JobRecord{
		ID:        id,
		Kind:      kind,
		SiteSlug:  siteSlug,
		Status:    "running",
		Stage:     initialStage,
		Progress:  5,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := d.store.CreateJob(context.Background(), rec); err != nil {
		return ipc.JobInfo{}, err
	}
	initialInfo := jobRecordToInfo(rec)
	d.setJobMirror(initialInfo)

	go func() {
		defer debug.FreeOSMemory()

		// Detached context so async job completes cleanly after the initial RPC returns.
		jobCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()

		setStage := func(stage string, progress int) {
			ts := time.Now().UTC().Format(time.RFC3339)
			d.jobMirrorMu.Lock()
			if cur, ok := d.jobMirror[id]; ok {
				cur.Stage = stage
				cur.Progress = progress
				cur.UpdatedAt = ts
				d.jobMirror[id] = cur
			}
			d.jobMirrorMu.Unlock()
			_ = d.store.UpdateJobStage(context.Background(), id, stage, progress)
		}

		res, err := fn(jobCtx, setStage)
		if err != nil {
			apiErr := ipc.AsAPIError(err)
			errBytes, _ := json.Marshal(apiErr)
			ts := time.Now().UTC().Format(time.RFC3339)
			d.jobMirrorMu.Lock()
			cur := d.jobMirror[id]
			cur.Status = "failed"
			cur.Error = apiErr
			cur.UpdatedAt = ts
			d.jobMirror[id] = cur
			d.jobMirrorMu.Unlock()
			_ = d.store.FailJob(context.Background(), id, "failed", string(errBytes))
			d.logger.Printf("async job %s (%s) failed: [%s] %s", id, kind, apiErr.Code, apiErr.Message)
			return
		}
		resBytes, _ := json.Marshal(res)
		ts := time.Now().UTC().Format(time.RFC3339)
		d.jobMirrorMu.Lock()
		cur := d.jobMirror[id]
		cur.Status = "completed"
		cur.Stage = "completed"
		cur.Progress = 100
		cur.Result = json.RawMessage(resBytes)
		cur.UpdatedAt = ts
		d.jobMirror[id] = cur
		d.jobMirrorMu.Unlock()
		_ = d.store.CompleteJob(context.Background(), id, "completed", string(resBytes))
		d.logger.Printf("async job %s (%s) completed", id, kind)
	}()

	return initialInfo, nil
}

func (d *DaemonServer) rpcJobStatus(ctx context.Context, rawParams json.RawMessage) (ipc.JobInfo, error) {
	var p ipc.JobStatusParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.JobID) == "" {
		return ipc.JobInfo{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing job_id.", "Usage: slpress job status <job_id>", false)
	}
	jobID := strings.TrimSpace(p.JobID)
	// Serve active/recent job status from the lock-free-of-SQLite RWMutex mirror (<5ms during heavy disk I/O).
	if info, ok := d.getJobMirror(jobID); ok {
		return info, nil
	}
	rec, err := d.store.GetJob(ctx, jobID)
	if errors.Is(err, state.ErrJobNotFound) {
		return ipc.JobInfo{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Job %q not found.", p.JobID), "Run `slpress job list` to see recent background jobs.", false)
	}
	if err != nil {
		return ipc.JobInfo{}, err
	}
	info := jobRecordToInfo(rec)
	d.setJobMirror(info)
	return info, nil
}

func (d *DaemonServer) rpcJobList(ctx context.Context, rawParams json.RawMessage) (ipc.JobListResult, error) {
	var p ipc.JobListParams
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	recs, err := d.store.ListJobs(ctx, p.SiteSlug, p.Status, p.Limit)
	if err != nil {
		return ipc.JobListResult{}, err
	}
	out := make([]ipc.JobInfo, 0, len(recs))
	for _, r := range recs {
		out = append(out, jobRecordToInfo(r))
	}
	return ipc.JobListResult{
		Count: len(out),
		Jobs:  out,
	}, nil
}

// --- site_request ---

func (d *DaemonServer) rpcSiteRequest(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteRequestResult, error) {
	var p ipc.SiteRequestParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteRequestResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug for site_request.", "Specify `slug`, optional `method`, `path`, `body`, and `as_admin`.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteRequestResult{}, err
	}

	if rec.Protected && p.AsAdmin {
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; authenticated as_admin requests via site_request are refused.", rec.Slug),
			fmt.Sprintf("Omit `as_admin` to inspect as a guest, or unlock manually with `slpress protect %s off`.", rec.Slug),
			false,
		)
	}

	d.mu.Lock()
	_, running := d.runningSites[rec.Slug]
	d.mu.Unlock()
	if !running {
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q is currently stopped; start it before calling site_request.", rec.Slug),
			fmt.Sprintf("Start the site first with `slpress start %s` (or MCP `site_start`).", rec.Slug),
			true,
		)
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteRequestResult{}, err
	}
	manifest.Protected = rec.Protected

	res, err := sites.ExecuteSiteRequest(ctx, manifest, sp, p)
	if err != nil {
		return ipc.SiteRequestResult{}, err
	}
	if !manifest.AllowAISecrets {
		knownSecrets := sites.CollectSiteKnownSecrets(d.paths, rec.Slug)
		res.Body, _ = sites.RedactKnownSecrets(res.Body, knownSecrets)
		for i, line := range res.NewDebugLogLines {
			res.NewDebugLogLines[i], _ = sites.RedactLogWithKnownSecrets(line, knownSecrets)
		}
		for i, line := range res.NewPHPErrorLines {
			res.NewPHPErrorLines[i], _ = sites.RedactLogWithKnownSecrets(line, knownSecrets)
		}
	}
	_ = d.audit.Log("site.request", callerPID, rec.Slug, fmt.Sprintf("method=%s path=%s as_admin=%v status=%d latency_ms=%d new_debug=%d new_php=%d",
		res.Method, p.Path, res.AsAdmin, res.StatusCode, res.LatencyMs, len(res.NewDebugLogLines), len(res.NewPHPErrorLines)))
	return res, nil
}

// --- db_query_readonly ---

func (d *DaemonServer) rpcSiteDBQuery(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteDBQueryResult, error) {
	var p ipc.SiteDBQueryParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.SQL) == "" {
		return ipc.SiteDBQueryResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing slug or sql query.", "Provide `slug` and a read-only `sql` SELECT query.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteDBQueryResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteDBQueryResult{}, err
	}

	if strings.EqualFold(manifest.DBMode, "sqlite") {
		cleaned, vErr := sites.ValidateReadOnlySQL(p.SQL)
		if vErr != nil {
			return ipc.SiteDBQueryResult{}, vErr
		}
		limit := p.Limit
		if limit <= 0 || limit > sites.MaxReadOnlyQueryRows {
			limit = sites.MaxReadOnlyQueryRows
		}
		startT := time.Now()
		sqlitePath := sites.ResolveSQLiteDBPath(sp.PublicDir)
		cols, rows, trunc, qErr := state.QuerySiteSQLiteReadOnly(ctx, sqlitePath, cleaned, limit)
		if qErr != nil {
			return ipc.SiteDBQueryResult{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("SQLite read-only query failed: %v", qErr),
				"Verify table names and read-only SQL syntax.",
				false,
			)
		}
		redacted := false
		if !manifest.AllowAISecrets {
			knownSecrets := sites.CollectSiteKnownSecrets(d.paths, rec.Slug)
			if sites.RedactDBRowsWithKnownSecrets(cols, rows, knownSecrets) > 0 {
				redacted = true
			}
		}
		res := ipc.SiteDBQueryResult{
			Slug:       manifest.Slug,
			DBMode:     "sqlite",
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			Truncated:  trunc,
			Redacted:   redacted,
			DurationMs: time.Since(startT).Milliseconds(),
		}
		if redacted {
			res.RedactionHint = sites.RedactionHintText
		}
		_ = d.audit.Log("site.db.query", callerPID, rec.Slug, fmt.Sprintf("mode=sqlite rows=%d redacted=%v", res.RowCount, res.Redacted))
		return res, nil
	}

	mPort, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
	if dbErr != nil {
		return ipc.SiteDBQueryResult{}, dbErr
	}
	defer d.stopIdleMariaDBIfUnused(context.Background())

	res, err := sites.QueryMariaDBReadOnly(ctx, d.paths, manifest, sp, mPort, p.SQL, p.Limit)
	if err != nil {
		return ipc.SiteDBQueryResult{}, err
	}
	_ = d.audit.Log("site.db.query", callerPID, rec.Slug, fmt.Sprintf("mode=mariadb rows=%d redacted=%v", res.RowCount, res.Redacted))
	return res, nil
}

// --- site_login_url ---

func (d *DaemonServer) rpcSiteLoginURL(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteLoginURLResult, error) {
	var p ipc.SiteLoginURLParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteLoginURLResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress login <slug> [--user <login>]", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteLoginURLResult{}, err
	}
	if err := requireUnprotected(rec, "one-click admin login URL generation"); err != nil {
		return ipc.SiteLoginURLResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteLoginURLResult{}, err
	}

	userLogin := strings.TrimSpace(p.User)
	if userLogin == "" {
		userLogin = manifest.AdminUser
	}
	if userLogin == "" {
		userLogin = "admin"
	}

	const ttl = 60 * time.Second
	tok, err := sites.CreateOneTimeLoginToken(sp, userLogin, ttl)
	if err != nil {
		return ipc.SiteLoginURLResult{}, err
	}
	loginURL := strings.TrimRight(manifest.URL(), "/") + "/?sleek_autologin=" + url.QueryEscape(tok)
	exp := time.Now().UTC().Add(ttl).Format(time.RFC3339)

	_ = d.audit.Log("site.login_url", callerPID, rec.Slug, fmt.Sprintf("user=%s expires_at=%s", userLogin, exp))
	return ipc.SiteLoginURLResult{
		Slug:      rec.Slug,
		URL:       loginURL,
		UserLogin: userLogin,
		ExpiresAt: exp,
	}, nil
}

// --- site_switch_runtime (PHP, WordPress core, and/or DB version/engine) ---

func (d *DaemonServer) rpcSiteSwitchRuntime(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteSwitchRuntimeParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing site_switch_runtime parameters.", "Specify `slug` and at least one of `php_version`, `wp_version`, or `db_version`.", false)
	}
	if strings.TrimSpace(p.PHPVersion) == "" && strings.TrimSpace(p.WPVersion) == "" && strings.TrimSpace(p.DBVersion) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "No target runtime specified.", "Specify at least one of `php_version`, `wp_version`, or `db_version`.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireUnprotected(rec, "runtime switching"); err != nil {
		return nil, err
	}

	if p.Async {
		stage := "switching_runtime"
		if p.PHPVersion != "" {
			stage = "switching_php_" + strings.ReplaceAll(strings.TrimSpace(p.PHPVersion), ".", "_")
		} else if p.DBVersion != "" {
			stage = "switching_db_" + strings.ReplaceAll(strings.TrimSpace(p.DBVersion), ".", "_")
		} else if p.WPVersion != "" {
			stage = "switching_wp_" + strings.ReplaceAll(strings.TrimSpace(p.WPVersion), ".", "_")
		}
		return d.startAsyncJob("site_switch_runtime", rec.Slug, stage, func(jctx context.Context, setStage func(string, int)) (any, error) {
			return d.executeSiteSwitchRuntime(jctx, callerPID, p, setStage)
		})
	}
	return d.executeSiteSwitchRuntime(ctx, callerPID, p, nil)
}

func (d *DaemonServer) executeSiteSwitchRuntime(
	ctx context.Context,
	callerPID uint32,
	p ipc.SiteSwitchRuntimeParams,
	setStage func(string, int),
) (ipc.SiteSwitchRuntimeResult, error) {
	if setStage == nil {
		setStage = func(string, int) {}
	}
	startT := time.Now()
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteSwitchRuntimeResult{}, err
	}
	if err := requireUnprotected(rec, "runtime switching"); err != nil {
		return ipc.SiteSwitchRuntimeResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "sleek switch-runtime "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteSwitchRuntimeResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteSwitchRuntimeResult{}, err
	}

	out := ipc.SiteSwitchRuntimeResult{
		Slug:          rec.Slug,
		OldPHPVersion: manifest.PHPVersion,
		NewPHPVersion: manifest.PHPVersion,
		OldWPVersion:  manifest.WPVersion,
		NewWPVersion:  manifest.WPVersion,
		OldDBMode:     manifest.DBMode,
		OldDBVersion:  manifest.DBVersion,
		NewDBMode:     manifest.DBMode,
		NewDBVersion:  manifest.DBVersion,
	}

	// Automatic pre-switch DB snapshot before any runtime switch.
	setStage("taking_pre_switch_snapshot", 10)
	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return out, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}
	if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, "auto-runtime-switch", "auto", false); sErr == nil {
		out.AutoSnapshotID = meta.ID
		d.invalidateSnapshotCache(rec.Slug)
	}

	d.mu.Lock()
	_, wasRunning := d.runningSites[rec.Slug]
	d.mu.Unlock()

	// 1. Optional PHP version switch.
	if targetPHP := strings.TrimSpace(p.PHPVersion); targetPHP != "" && targetPHP != manifest.PHPVersion {
		setStage("switching_php_"+strings.ReplaceAll(targetPHP, ".", "_"), 25)
		_, note, err := sites.SwitchPHPManifest(ctx, d.paths, &manifest, sp, targetPHP)
		if err != nil {
			return out, err
		}
		if note != "" {
			out.Notes = append(out.Notes, note)
		}
		rec.PHPVersion = manifest.PHPVersion
		out.NewPHPVersion = manifest.PHPVersion
	}

	// 2. Optional DB version/engine switch (logical SQL migration).
	if targetDB := strings.TrimSpace(p.DBVersion); targetDB != "" {
		if wasRunning {
			_, _ = d.stopSiteLocked(ctx, callerPID, rec, startT)
		}
		dbNotes, err := sites.SwitchSiteDatabase(ctx, d.paths, d.mariadb, &manifest, sp, targetDB, setStage)
		if err != nil {
			return out, err
		}
		out.Notes = append(out.Notes, dbNotes...)
		rec.DBMode = manifest.DBMode
		rec.DBVersion = manifest.DBVersion
		out.NewDBMode = manifest.DBMode
		out.NewDBVersion = manifest.DBVersion
	}

	// 3. Optional WP core version switch.
	if targetWP := strings.TrimSpace(p.WPVersion); targetWP != "" {
		setStage("switching_wp_core", 80)
		oldWP, newWP, _, err := sites.UpdateWPCore(ctx, d.paths, &manifest, sp, targetWP)
		if err != nil {
			return out, err
		}
		out.OldWPVersion = oldWP
		out.NewWPVersion = newWP
	}

	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return out, err
	}

	// Restart/relaunch site if it was running before the switch.
	if wasRunning {
		setStage("restarting_site", 92)
		d.mu.Lock()
		_, stillRunning := d.runningSites[rec.Slug]
		d.mu.Unlock()
		if stillRunning {
			restarted, rErr := d.restartPHPPoolIfRunning(ctx, rec, manifest, sp)
			if rErr != nil {
				return out, rErr
			}
			out.Restarted = restarted
		} else {
			if _, sErr := d.startSiteLocked(ctx, callerPID, rec, startT); sErr != nil {
				return out, sErr
			}
			out.Restarted = true
		}
	}

	out.DurationMs = time.Since(startT).Milliseconds()
	_ = d.audit.Log("site.switch_runtime", callerPID, rec.Slug, fmt.Sprintf("php=%s->%s wp=%s->%s db=%s/%s->%s/%s snap=%s",
		out.OldPHPVersion, out.NewPHPVersion, out.OldWPVersion, out.NewWPVersion,
		out.OldDBMode, out.OldDBVersion, out.NewDBMode, out.NewDBVersion, out.AutoSnapshotID))
	return out, nil
}

// protectedReadOnlyValueFlags lists the ONLY value-taking flags permitted on protected=true sites.
var protectedReadOnlyValueFlags = map[string]bool{
	"--format": true,
	"--fields": true,
	"--field":  true,
	"--status": true,
}

// protectedReadOnlyBoolFlags lists the ONLY standalone boolean flags permitted on protected=true sites.
var protectedReadOnlyBoolFlags = map[string]bool{
	"--count":   true,
	"--version": true,
	"--info":    true,
}

// isProtectedReadOnlyWPCLI returns true ONLY for explicitly whitelisted read-only WP-CLI commands
// and strictly whitelisted read-only flags. Never skips arbitrary `-` flags (blocks --exec, --require,
// --path, --ssh, --http, --url, --user, --skip-*, etc.).
func isProtectedReadOnlyWPCLI(args []string) bool {
	if len(args) == 0 {
		return false
	}
	var clean []string
	hasVersionOrInfo := false

	for i := 0; i < len(args); i++ {
		raw := strings.TrimSpace(args[i])
		if raw == "" {
			return false
		}
		if strings.HasPrefix(raw, "-") {
			// Split --flag=value if present.
			name := raw
			hasEq := false
			if eq := strings.IndexByte(raw, '='); eq >= 0 {
				name = raw[:eq]
				hasEq = true
			}
			lowerName := strings.ToLower(name)

			if protectedReadOnlyBoolFlags[lowerName] {
				if hasEq {
					return false
				}
				if lowerName == "--version" || lowerName == "--info" {
					hasVersionOrInfo = true
				}
				continue
			}
			if protectedReadOnlyValueFlags[lowerName] {
				if hasEq {
					val := strings.TrimSpace(raw[strings.IndexByte(raw, '=')+1:])
					if val == "" {
						return false
					}
					continue
				}
				// Separate value argument required and must not be another flag.
				if i+1 >= len(args) {
					return false
				}
				next := strings.TrimSpace(args[i+1])
				if next == "" || strings.HasPrefix(next, "-") {
					return false
				}
				i++
				continue
			}
			// Any flag not in the strict allowlist (including --exec, --require, --path,
			// --ssh, --http, --url, --user, --skip-*, --allow-root, -r, -e, --) is rejected!
			return false
		}
		clean = append(clean, strings.ToLower(raw))
	}

	if len(clean) == 0 {
		return hasVersionOrInfo
	}
	c0 := clean[0]
	c1 := ""
	if len(clean) > 1 {
		c1 = clean[1]
	}
	c2 := ""
	if len(clean) > 2 {
		c2 = clean[2]
	}

	switch c0 {
	case "cli":
		return c1 == "version" || c1 == "info"
	case "core":
		return c1 == "version" || c1 == "is-installed" || c1 == "check-update"
	case "option":
		return c1 == "get" || c1 == "list"
	case "plugin", "theme":
		return c1 == "list" || c1 == "status" || c1 == "get" || c1 == "is-active" || c1 == "is-installed" || c1 == "path"
	case "post", "comment", "term", "taxonomy", "post-type", "media", "menu", "widget", "sidebar", "role", "cap":
		return c1 == "list" || c1 == "get" || c1 == "exists"
	case "user":
		if c1 == "list" || c1 == "get" {
			return true
		}
		if c1 == "meta" && (c2 == "get" || c2 == "list") {
			return true
		}
		return false
	case "config":
		return c1 == "get" || c1 == "list" || c1 == "has" || c1 == "path"
	case "rewrite":
		return c1 == "list"
	case "cron":
		return (c1 == "event" || c1 == "schedule") && c2 == "list"
	case "db":
		return c1 == "tables" || c1 == "size" || c1 == "check" || c1 == "prefix"
	case "site":
		return c1 == "list" || (c1 == "option" && c2 == "get")
	}
	return false
}

func appendSkipPluginsThemes(args []string) []string {
	hasSkipPlugins := false
	hasSkipThemes := false
	for _, a := range args {
		if a == "--skip-plugins" || strings.HasPrefix(a, "--skip-plugins=") {
			hasSkipPlugins = true
		}
		if a == "--skip-themes" || strings.HasPrefix(a, "--skip-themes=") {
			hasSkipThemes = true
		}
		if a == "--info" || a == "--version" {
			return args
		}
	}
	out := append([]string(nil), args...)
	if !hasSkipPlugins {
		out = append(out, "--skip-plugins")
	}
	if !hasSkipThemes {
		out = append(out, "--skip-themes")
	}
	return out
}
