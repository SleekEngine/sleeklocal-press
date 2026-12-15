package ipc

import (
	"encoding/json"
	"fmt"
)

// DefaultPipeName is the private Windows Named Pipe exposed by slpressd.
const DefaultPipeName = `\\.\pipe\sleeklocal-press-daemon`

// Fixed typed RPC operations allowed over the Named Pipe.
// Arbitrary shell commands are NEVER accepted over IPC.
const (
	OpDaemonStatus        = "daemon.status"
	OpDaemonStop          = "daemon.stop"
	OpSiteList            = "site.list"
	OpSiteStatus          = "site.status"
	OpSiteStart           = "site.start"
	OpSiteStop            = "site.stop"
	OpSiteCreate          = "site.create"
	OpSiteDelete          = "site.delete"
	OpSiteWP              = "site.wp"
	OpSiteMount           = "site.mount"
	OpSiteUnmount         = "site.unmount"
	OpSiteDomain          = "site.domain"
	OpSitePort            = "site.port"
	OpSiteClone           = "site.clone"
	OpSitePHP             = "site.php"
	OpSiteCoreVersion     = "site.core.version"
	OpSiteCoreUpdate      = "site.core.update"
	OpSiteConfig          = "site.config"
	OpSiteXdebug          = "site.xdebug"
	OpSiteImagick         = "site.imagick"
	OpSiteMetadata        = "site.metadata"
	OpSiteFlushCaches     = "site.flush_caches"
	OpSiteDBCredentials   = "site.db.credentials"
	OpSiteAdminer         = "site.adminer"
	OpSiteLogs            = "site.logs"
	OpSiteProtectOn       = "site.protect.on"
	OpSiteProtectChallenge = "site.protect.challenge"
	OpSiteProtectOff      = "site.protect.off"
	OpSnapshotSave        = "snapshot.save"
	OpSnapshotList        = "snapshot.list"
	OpSnapshotRestore     = "snapshot.restore"
	OpSnapshotDelete      = "snapshot.delete"
	OpMailList            = "mail.list"
	OpMailClear           = "mail.clear"
	OpRuntimesInstall      = "runtimes.install"
	OpRuntimesRemove       = "runtimes.remove"
	OpRuntimesPrune        = "runtimes.prune"
	OpSystemGC             = "system.gc"
	OpJobStatus            = "job.status"
	OpJobList              = "job.list"
	OpSiteRequest          = "site.request"
	OpSiteDBQuery          = "site.db.query"
	OpSiteLoginURL         = "site.login_url"
	OpSiteSwitchRuntime    = "site.switch_runtime"
	OpSiteImportLocalWP    = "site.import_localwp"
	OpSiteExport           = "site.export"
	OpSiteImport           = "site.import"
	OpBlueprintList        = "blueprint.list"
	OpBlueprintSave        = "blueprint.save"
	OpBlueprintDelete      = "blueprint.delete"
	OpSiteShare            = "site.share"
	OpSiteStopAll          = "site.stop_all"
	OpSiteIdleStop         = "site.idle_stop"
	OpRuntimesList         = "runtimes.list"
	OpSystemUpdateStatus   = "system.update.status"
	OpSystemUpdateStage    = "system.update.stage"
	OpSystemTrustCA           = "system.trust_ca"
	OpSystemAutostartSet      = "system.autostart.set"
	OpSystemDiagnosticsExport = "system.diagnostics.export"
	OpSystemInitRuntimes      = "system.init_runtimes"
	OpConfigThemeSet          = "config.theme.set"
	OpConfigWorkspaceSet      = "config.workspace.set"
)

var allowedOps = map[string]struct{}{
	OpDaemonStatus:         {},
	OpDaemonStop:           {},
	OpSiteList:             {},
	OpSiteStatus:           {},
	OpSiteStart:            {},
	OpSiteStop:             {},
	OpSiteCreate:           {},
	OpSiteDelete:           {},
	OpSiteWP:               {},
	OpSiteMount:            {},
	OpSiteUnmount:          {},
	OpSiteDomain:           {},
	OpSitePort:             {},
	OpSiteClone:            {},
	OpSitePHP:              {},
	OpSiteCoreVersion:      {},
	OpSiteCoreUpdate:       {},
	OpSiteConfig:              {},
	OpSiteXdebug:              {},
	OpSiteImagick:             {},
	OpSiteMetadata:            {},
	OpSiteFlushCaches:         {},
	OpSiteDBCredentials:       {},
	OpSiteAdminer:             {},
	OpSiteLogs:             {},
	OpSiteProtectOn:        {},
	OpSiteProtectChallenge: {},
	OpSiteProtectOff:       {},
	OpSnapshotSave:         {},
	OpSnapshotList:         {},
	OpSnapshotRestore:      {},
	OpSnapshotDelete:       {},
	OpMailList:             {},
	OpMailClear:            {},
	OpRuntimesInstall:      {},
	OpRuntimesRemove:       {},
	OpRuntimesPrune:        {},
	OpSystemGC:             {},
	OpJobStatus:            {},
	OpJobList:              {},
	OpSiteRequest:          {},
	OpSiteDBQuery:          {},
	OpSiteLoginURL:         {},
	OpSiteSwitchRuntime:    {},
	OpSiteImportLocalWP:    {},
	OpSiteExport:           {},
	OpSiteImport:           {},
	OpBlueprintList:        {},
	OpBlueprintSave:        {},
	OpBlueprintDelete:      {},
	OpSiteShare:            {},
	OpSiteStopAll:          {},
	OpSiteIdleStop:         {},
	OpRuntimesList:         {},
	OpSystemUpdateStatus:   {},
	OpSystemUpdateStage:    {},
	OpSystemTrustCA:           {},
	OpSystemAutostartSet:      {},
	OpSystemDiagnosticsExport: {},
	OpSystemInitRuntimes:      {},
	OpConfigThemeSet:          {},
	OpConfigWorkspaceSet:      {},
}

// IsAllowedOp reports whether op is in the strict fixed RPC allowlist.
func IsAllowedOp(op string) bool {
	_, ok := allowedOps[op]
	return ok
}

// RPCRequest is the length-prefixed JSON envelope sent by thin clients over Named Pipe.
type RPCRequest struct {
	Op     string          `json:"op"`
	Params json.RawMessage `json:"params,omitempty"`
}

// RPCResponse is the length-prefixed JSON envelope returned by slpressd over Named Pipe.
type RPCResponse struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error *APIError       `json:"error,omitempty"`
}

// SiteSlugParams is the typed parameter payload for single-site RPC calls.
type SiteSlugParams struct {
	Slug                   string `json:"slug"`
	ConfirmManualSnapshots bool   `json:"confirm_manual_snapshots,omitempty"`
	Async                  bool   `json:"async,omitempty"`
}

// DaemonStopParams is the typed parameter payload for daemon.stop.
type DaemonStopParams struct {
	Reason string `json:"reason,omitempty"`
}

// ServiceStatusInfo reports live status for a daemon-managed shared service (Caddy or MariaDB).
type ServiceStatusInfo struct {
	Name      string  `json:"name"`
	Running   bool    `json:"running"`
	PID       uint32  `json:"pid,omitempty"`
	Version   string  `json:"version,omitempty"`
	Port      int     `json:"port,omitempty"`
	Endpoint  string  `json:"endpoint,omitempty"`
	Transport string  `json:"transport,omitempty"`
	DataDir   string  `json:"data_dir,omitempty"`
	RSSMB     float64 `json:"rss_mb"`
	LastError string  `json:"last_error,omitempty"`
}

// DaemonStatusInfo is returned by daemon.status and `slpress daemon status`.
type DaemonStatusInfo struct {
	Running        bool              `json:"running"`
	PID            uint32            `json:"pid,omitempty"`
	Version        string            `json:"version,omitempty"`
	Home           string            `json:"home"`
	HomeSource     string            `json:"home_source,omitempty"`
	PipeName       string            `json:"pipe_name"`
	StartedAt      string            `json:"started_at,omitempty"`
	UptimeSeconds  int64             `json:"uptime_seconds"`
	DaemonRSSMB    float64           `json:"daemon_rss_mb"`
	TotalRSSMB     float64           `json:"total_rss_mb"`
	Caddy          ServiceStatusInfo `json:"caddy"`
	MariaDB        ServiceStatusInfo `json:"mariadb"`
	SMTP           ServiceStatusInfo `json:"smtp"`
	RunningSites   int               `json:"running_sites"`
	TotalSites     int               `json:"total_sites"`
	AuditLogPath   string            `json:"audit_log_path,omitempty"`
	TaskRegistered    bool              `json:"task_registered"`
	StartAtSignIn     bool              `json:"start_at_sign_in"`
	TrayActive        bool              `json:"tray_active"`
	Theme             string            `json:"theme,omitempty"`
	PreferredEditor   string            `json:"preferred_editor,omitempty"`
	CustomEditorPath  string            `json:"custom_editor_path,omitempty"`
	BackupExportDir   string            `json:"backup_export_dir,omitempty"`
	LocalCATrusted    bool              `json:"local_ca_trusted"`
	LocalCACertExists bool              `json:"local_ca_cert_exists"`
	LaunchMode        string            `json:"launch_mode,omitempty"`
	SandboxWarning    string            `json:"sandbox_warning,omitempty"`
}

// SystemTrustCAResult is returned by system.trust_ca.
type SystemTrustCAResult struct {
	Trusted    bool   `json:"trusted"`
	CertExists bool   `json:"cert_exists"`
	Warning    string `json:"warning,omitempty"`
}

// ConfigThemeParams sets the persisted desktop UI theme ("system", "light", or "dark").
type ConfigThemeParams struct {
	Theme string `json:"theme"`
}

// ConfigThemeResult returns the persisted UI theme preference.
type ConfigThemeResult struct {
	Theme string `json:"theme"`
}

// SiteTagInfo represents a colorful workspace tag badge on a site.
type SiteTagInfo struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// SiteSummary is returned by site.list and `slpress list`.
type SiteSummary struct {
	Slug              string        `json:"slug"`
	URL               string        `json:"url"`
	Port              int           `json:"port"`
	Domain            string        `json:"domain,omitempty"`
	HTTPSEnabled      bool          `json:"https_enabled"`
	HTTPSPort         int           `json:"https_port,omitempty"`
	Status            string        `json:"status"` // "running" or "stopped"
	PHPVersion        string        `json:"php_version"`
	WPVersion         string        `json:"wp_version,omitempty"`
	WPLatestVersion   string        `json:"wp_latest_version,omitempty"`
	WPUpdateAvailable bool          `json:"wp_update_available"`
	DBMode            string        `json:"db_mode"`
	DBVersion         string        `json:"db_version"`
	Protected         bool          `json:"protected"`
	XdebugEnabled     bool          `json:"xdebug_enabled"`
	ImagickEnabled    bool          `json:"imagick_enabled"`
	Group             string        `json:"group,omitempty"`
	Tags              []SiteTagInfo `json:"tags,omitempty"`
	IdleStopMinutes   int           `json:"idle_stop_minutes"`
	RAMMB             float64 `json:"ram_mb"`
	SnapshotsMB       float64 `json:"snapshots_mb"`
	WorkersRunning    int     `json:"workers_running"`
	WorkersTarget     int     `json:"workers_target"`
	Respawns          uint64  `json:"respawns"`
}

// MountInfo describes a mounted local plugin or theme directory linked via NTFS junction.
type MountInfo struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	SourceDir  string `json:"source_dir"`
	TargetPath string `json:"target_path"`
	CreatedAt  string `json:"created_at,omitempty"`
}

// SiteCreateParams is the typed parameter payload for site.create.
type SiteCreateParams struct {
	Slug       string `json:"slug"`
	DBMode     string `json:"db_mode,omitempty"`
	PHPVersion string `json:"php_version,omitempty"`
	HTTPS      bool   `json:"https,omitempty"`
	PortOnly   bool   `json:"port_only,omitempty"`
	TLD        string `json:"tld,omitempty"`
	Title      string `json:"title,omitempty"`
	AdminUser  string `json:"admin_user,omitempty"`
	AdminPass  string `json:"admin_pass,omitempty"`
	AdminEmail string `json:"admin_email,omitempty"`
	Group      string `json:"group,omitempty"`
	NoStart    bool   `json:"no_start,omitempty"`
	Blueprint  string `json:"blueprint,omitempty"`
	Async      bool   `json:"async,omitempty"`
}

// SiteCreateResult is returned by site.create and `slpress create`.
type SiteCreateResult struct {
	Slug          string  `json:"slug"`
	URL           string  `json:"url"`
	Port          int     `json:"port"`
	Domain        string  `json:"domain,omitempty"`
	HTTPSEnabled  bool    `json:"https_enabled"`
	HTTPSPort     int     `json:"https_port,omitempty"`
	Status        string  `json:"status"`
	PHPVersion    string  `json:"php_version"`
	DBMode        string  `json:"db_mode"`
	DBVersion     string  `json:"db_version"`
	DBName        string  `json:"db_name,omitempty"`
	DBUser        string  `json:"db_user,omitempty"`
	DBROUser      string  `json:"db_ro_user,omitempty"`
	WPVersion     string  `json:"wp_version,omitempty"`
	AdminUser     string  `json:"admin_user"`
	AdminPassword string  `json:"admin_password"`
	AdminEmail    string  `json:"admin_email"`
	WPCoreCached  bool    `json:"wp_core_cached"`
	Notice        string  `json:"notice,omitempty"`
	CAWarning     string  `json:"ca_warning,omitempty"`
	DurationMs    int64   `json:"duration_ms"`
	SiteRAMMB     float64 `json:"site_ram_mb"`
	TotalRAMMB    float64 `json:"total_ram_mb"`
}

// SiteDeleteResult is returned by site.delete and `slpress delete`.
type SiteDeleteResult struct {
	Slug              string  `json:"slug"`
	Deleted           bool    `json:"deleted"`
	UnlinkedJunctions int     `json:"unlinked_junctions"`
	DBDropped         bool    `json:"db_dropped"`
	DurationMs        int64   `json:"duration_ms"`
	TotalRAMMB        float64 `json:"total_ram_mb"`
}

// SiteWPParams is the typed parameter payload for site.wp.
type SiteWPParams struct {
	Slug          string   `json:"slug,omitempty"`
	CWD           string   `json:"cwd,omitempty"`
	Args          []string `json:"args"`
	Async         bool     `json:"async,omitempty"`
	FromMCP       bool     `json:"from_mcp,omitempty"`
}

// SiteWPResult is returned by site.wp and `slpress wp`.
type SiteWPResult struct {
	Slug           string   `json:"slug"`
	Args           []string `json:"args"`
	ExitCode       int      `json:"exit_code"`
	Stdout         string   `json:"stdout"`
	Stderr         string   `json:"stderr"`
	Truncated      bool     `json:"truncated"`
	Redacted       bool     `json:"redacted,omitempty"`
	RedactionHint  string   `json:"redaction_hint,omitempty"`
	AutoSnapshotID string   `json:"auto_snapshot_id,omitempty"`
	DurationMs     int64    `json:"duration_ms"`
}

// SiteMountParams is the typed parameter payload for site.mount.
type SiteMountParams struct {
	Slug     string `json:"slug"`
	LocalDir string `json:"local_dir"`
	Type     string `json:"type,omitempty"`
	AsName   string `json:"as_name,omitempty"`
}

// SiteUnmountParams is the typed parameter payload for site.unmount.
type SiteUnmountParams struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// SiteMountResult is returned by site.mount and site.unmount.
type SiteMountResult struct {
	Slug   string    `json:"slug"`
	Action string    `json:"action"` // "mounted" or "unmounted"
	Mount  MountInfo `json:"mount"`
}

// SiteDomainParams is the typed parameter payload for site.domain.
type SiteDomainParams struct {
	Slug      string `json:"slug"`
	Mode      string `json:"mode"` // "https" or "port"
	TLD       string `json:"tld,omitempty"` // "test" (default) or "local"
	SkipHosts bool   `json:"skip_hosts,omitempty"`
	SkipCA    bool   `json:"skip_ca,omitempty"`
}

// SiteDomainResult is returned by site.domain and `slpress domain`.
type SiteDomainResult struct {
	Slug             string   `json:"slug"`
	OldURL           string   `json:"old_url"`
	NewURL           string   `json:"new_url"`
	Domain           string   `json:"domain,omitempty"`
	HTTPSEnabled     bool     `json:"https_enabled"`
	HTTPSPort        int      `json:"https_port,omitempty"`
	Port             int      `json:"port"`
	AutoSnapshotID   string   `json:"auto_snapshot_id,omitempty"`
	PassesRun        int      `json:"passes_run"`
	DiviCacheCleared bool     `json:"divi_cache_cleared"`
	ElementorFlushed bool     `json:"elementor_flushed"`
	HostsUpdated     bool     `json:"hosts_updated"`
	CATrusted        bool     `json:"ca_trusted"`
	CAWarning        string   `json:"ca_warning,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
	DurationMs       int64    `json:"duration_ms"`
}

// SitePortParams is the typed parameter payload for site.port.
type SitePortParams struct {
	Slug    string `json:"slug"`
	NewPort string `json:"new_port"` // integer port string or "auto"
	Async   bool   `json:"async,omitempty"`
}

// SitePortResult is returned by site.port and `slpress port`.
type SitePortResult struct {
	Slug             string `json:"slug"`
	OldPort          int    `json:"old_port"`
	NewPort          int    `json:"new_port"`
	OldURL           string `json:"old_url"`
	NewURL           string `json:"new_url"`
	AutoSnapshotID   string `json:"auto_snapshot_id,omitempty"`
	PassesRun        int    `json:"passes_run"`
	DiviCacheCleared bool   `json:"divi_cache_cleared"`
	ElementorFlushed bool   `json:"elementor_flushed"`
	DurationMs       int64  `json:"duration_ms"`
}

// SiteCloneParams is the typed parameter payload for site.clone.
type SiteCloneParams struct {
	SourceSlug string `json:"source_slug"`
	DestSlug   string `json:"dest_slug"`
	HTTPS      bool   `json:"https,omitempty"`
	PortOnly   bool   `json:"port_only,omitempty"`
	TLD        string `json:"tld,omitempty"`
	NoStart    bool   `json:"no_start,omitempty"`
	Async      bool   `json:"async,omitempty"`
}

// SiteCloneResult is returned by site.clone and `slpress clone`.
type SiteCloneResult struct {
	SourceSlug         string  `json:"source_slug"`
	DestSlug           string  `json:"dest_slug"`
	URL                string  `json:"url"`
	Port               int     `json:"port"`
	HTTPSEnabled       bool    `json:"https_enabled"`
	HTTPSPort          int     `json:"https_port,omitempty"`
	Status             string  `json:"status"`
	DBMode             string  `json:"db_mode"`
	DBName             string  `json:"db_name,omitempty"`
	RecreatedJunctions int     `json:"recreated_junctions"`
	PassesRun          int     `json:"passes_run"`
	DiviCacheCleared   bool    `json:"divi_cache_cleared"`
	ElementorFlushed   bool     `json:"elementor_flushed"`
	CAWarning          string   `json:"ca_warning,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
	DurationMs         int64    `json:"duration_ms"`
	TotalRAMMB         float64  `json:"total_ram_mb"`
}

// SitePHPParams is the typed parameter payload for site.php.
type SitePHPParams struct {
	Slug       string `json:"slug"`
	PHPVersion string `json:"php_version"`
	Async      bool   `json:"async,omitempty"`
}

// SitePHPResult is returned by site.php and `slpress php`.
type SitePHPResult struct {
	Slug           string `json:"slug"`
	OldVersion     string `json:"old_version"`
	NewVersion     string `json:"new_version"`
	DownloadStatus string `json:"download_status"` // "cached" or "installed"
	Restarted      bool   `json:"restarted"`
	AutoSnapshotID string `json:"auto_snapshot_id,omitempty"`
	Note           string `json:"note,omitempty"`
	DurationMs     int64  `json:"duration_ms"`
}

// SiteCoreVersionParams is the typed parameter payload for site.core.version.
type SiteCoreVersionParams struct {
	Slug    string `json:"slug"`
	Version string `json:"version"`
	Async   bool   `json:"async,omitempty"`
}

// SiteCoreUpdateParams is the typed parameter payload for site.core.update.
type SiteCoreUpdateParams struct {
	Slug         string `json:"slug,omitempty"`
	All          bool   `json:"all,omitempty"`
	Version      string `json:"version,omitempty"`
	ForceRefresh bool   `json:"force_refresh,omitempty"`
	Async        bool   `json:"async,omitempty"`
}

// SiteCoreItemResult reports the core switch/update outcome for one site.
type SiteCoreItemResult struct {
	Slug           string `json:"slug"`
	OldVersion     string `json:"old_version"`
	NewVersion     string `json:"new_version"`
	AutoSnapshotID string `json:"auto_snapshot_id,omitempty"`
	Updated        bool   `json:"updated"`
	Skipped        bool   `json:"skipped,omitempty"`
	Reason         string `json:"reason,omitempty"`
	DurationMs     int64  `json:"duration_ms"`
}

// SiteCoreUpdateResult is returned by site.core.update.
type SiteCoreUpdateResult struct {
	LatestVersion string               `json:"latest_version,omitempty"`
	CheckedAt     string               `json:"checked_at,omitempty"`
	Offline       bool                 `json:"offline,omitempty"`
	Sites         []SiteCoreItemResult `json:"sites"`
}

// SiteConfigParams is the typed parameter payload for site.config.
type SiteConfigParams struct {
	Slug              string  `json:"slug"`
	WPDebug           *bool   `json:"wp_debug,omitempty"`
	WPDebugLog        *bool   `json:"wp_debug_log,omitempty"`
	WPDebugDisplay    *bool   `json:"wp_debug_display,omitempty"`
	ScriptDebug       *bool   `json:"script_debug,omitempty"`
	WPEnvironmentType *string `json:"wp_environment_type,omitempty"`
	MemoryLimit       *string `json:"memory_limit,omitempty"`
	MaxExecutionTime  *int    `json:"max_execution_time,omitempty"`
	UploadMaxFilesize *string `json:"upload_max_filesize,omitempty"`
	PostMaxSize       *string `json:"post_max_size,omitempty"`
	MaxInputVars      *int    `json:"max_input_vars,omitempty"`
	ReloadPHP         bool    `json:"reload_php,omitempty"`
}

// SiteConfigResult is returned by site.config and `slpress config`.
type SiteConfigResult struct {
	Slug              string `json:"slug"`
	WPDebug           string `json:"wp_debug"`
	WPDebugLog        string `json:"wp_debug_log"`
	WPDebugDisplay    string `json:"wp_debug_display"`
	ScriptDebug       string `json:"script_debug"`
	WPEnvironmentType string `json:"wp_environment_type"`
	MemoryLimit       string `json:"memory_limit"`
	MaxExecutionTime  int    `json:"max_execution_time"`
	UploadMaxFilesize string `json:"upload_max_filesize"`
	PostMaxSize       string `json:"post_max_size"`
	MaxInputVars      int    `json:"max_input_vars"`
	PHPIniPath        string `json:"php_ini_path,omitempty"`
	XdebugEnabled     bool   `json:"xdebug_enabled"`
	ImagickEnabled    bool   `json:"imagick_enabled"`
	PHPRestarted      bool   `json:"php_restarted"`
}

// SiteImagickParams is the typed parameter payload for site.imagick.
type SiteImagickParams struct {
	Slug   string `json:"slug"`
	Action string `json:"action"` // "on" or "off"
}

// SiteImagickResult is returned by site.imagick and `slpress imagick`.
type SiteImagickResult struct {
	Slug           string `json:"slug"`
	Action         string `json:"action"`
	PHPVersion     string `json:"php_version"`
	Enabled        bool   `json:"enabled"`
	DLLPath        string `json:"dll_path,omitempty"`
	DownloadStatus string `json:"download_status,omitempty"`
	Restarted      bool   `json:"restarted,omitempty"`
}

// SiteMetadataParams updates optional site group and colorful tag badges.
type SiteMetadataParams struct {
	Slug  string        `json:"slug"`
	Group string        `json:"group"`
	Tags  []SiteTagInfo `json:"tags"`
}

// SiteMetadataResult returns the normalized group and tags for a site.
type SiteMetadataResult struct {
	Slug  string        `json:"slug"`
	Group string        `json:"group,omitempty"`
	Tags  []SiteTagInfo `json:"tags,omitempty"`
}

// SiteFlushCachesResult reports what caches were cleared by site.flush_caches.
type SiteFlushCachesResult struct {
	Slug               string   `json:"slug"`
	ObjectCacheFlushed bool     `json:"object_cache_flushed"`
	RewriteFlushed     bool     `json:"rewrite_flushed"`
	BuilderCaches      []string `json:"builder_caches,omitempty"`
	DurationMs         int64    `json:"duration_ms"`
}

// SiteDBCredentialsParams requests MariaDB connection details for external DB clients (TablePlus/HeidiSQL/DBeaver).
type SiteDBCredentialsParams struct {
	Slug   string `json:"slug"`
	Reveal bool   `json:"reveal,omitempty"`
}

// SiteDBCredentialsResult returns local MariaDB connection info (password omitted unless explicitly revealed by Desktop UI).
type SiteDBCredentialsResult struct {
	Slug           string `json:"slug"`
	DBMode         string `json:"db_mode"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Database       string `json:"database"`
	Username       string `json:"username"`
	Password       string `json:"password,omitempty"`
	PasswordMasked string `json:"password_masked,omitempty"`
}

// SystemAutostartParams toggles whether slpressd starts in the tray at Windows sign-in.
type SystemAutostartParams struct {
	Enabled bool `json:"enabled"`
}

// SystemAutostartResult returns the persisted start-at-sign-in state.
type SystemAutostartResult struct {
	Enabled        bool `json:"enabled"`
	TaskRegistered bool `json:"task_registered"`
}

// DiagnosticsExportParams controls redacted diagnostic logs .zip export.
type DiagnosticsExportParams struct {
	OutPath string `json:"out_path,omitempty"`
}

// DiagnosticsExportResult summarizes an exported diagnostic logs archive.
type DiagnosticsExportResult struct {
	ZipPath       string `json:"zip_path"`
	SizeBytes     int64  `json:"size_bytes"`
	FilesIncluded int    `json:"files_included"`
	RedactedFiles int    `json:"redacted_files"`
}

// ConfigWorkspaceParams updates workspace preferences in config.toml.
type ConfigWorkspaceParams struct {
	PreferredEditor  *string `json:"preferred_editor,omitempty"`
	CustomEditorPath *string `json:"custom_editor_path,omitempty"`
	BackupExportDir  *string `json:"backup_export_dir,omitempty"`
}

// ConfigWorkspaceResult returns updated workspace preferences.
type ConfigWorkspaceResult struct {
	PreferredEditor  string `json:"preferred_editor"`
	CustomEditorPath string `json:"custom_editor_path,omitempty"`
	BackupExportDir  string `json:"backup_export_dir,omitempty"`
}

// SiteXdebugParams is the typed parameter payload for site.xdebug.
type SiteXdebugParams struct {
	Slug   string `json:"slug"`
	Action string `json:"action"` // "on", "off", "vscode"
}

// SiteXdebugResult is returned by site.xdebug and `slpress xdebug`.
type SiteXdebugResult struct {
	Slug           string `json:"slug"`
	Action         string `json:"action"`
	PHPVersion     string `json:"php_version"`
	Enabled        bool   `json:"enabled"`
	DLLPath        string `json:"dll_path,omitempty"`
	DownloadStatus string `json:"download_status,omitempty"`
	Restarted      bool   `json:"restarted,omitempty"`
	LaunchJSONPath string `json:"launch_json_path,omitempty"`
	LaunchJSON     string `json:"launch_json,omitempty"`
}

// SiteAdminerResult is returned by site.adminer and `slpress adminer`.
type SiteAdminerResult struct {
	Slug       string `json:"slug"`
	URL        string `json:"url"`
	Port       int    `json:"port"`
	WrapperDir string `json:"wrapper_dir"`
	AdminerPHP string `json:"adminer_php"`
	DBMode     string `json:"db_mode"`
	DBUser     string `json:"db_user"`
	DBName     string `json:"db_name"`
	ExpiresAt  string `json:"expires_at"`
}

// SiteLogsParams is the typed parameter payload for site.logs.
type SiteLogsParams struct {
	Slug     string `json:"slug"`
	Source   string `json:"source,omitempty"`   // debug, php, caddy, all
	Tail     int    `json:"tail,omitempty"`
	Severity string `json:"severity,omitempty"` // optional filter: error, warning, notice, fatal, all
}

// LogEntryInfo is one tailed log file entry.
type LogEntryInfo struct {
	Source    string `json:"source"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Lines     int    `json:"lines"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Redacted  bool   `json:"redacted,omitempty"`
}

// SiteLogsResult is returned by site.logs and `slpress logs`.
type SiteLogsResult struct {
	Slug          string         `json:"slug"`
	Source        string         `json:"source"`
	Tail          int            `json:"tail"`
	Redacted      bool           `json:"redacted,omitempty"`
	RedactionHint string         `json:"redaction_hint,omitempty"`
	Entries       []LogEntryInfo `json:"entries"`
}

// SiteProtectChallengeResult is returned by site.protect.challenge.
// Security invariant (H2): the 6-character challenge code is NEVER returned over IPC;
// slpressd displays it strictly out-of-band in a native Windows dialog.
type SiteProtectChallengeResult struct {
	Slug      string `json:"slug"`
	ExpiresAt string `json:"expires_at"`
	Delivery  string `json:"delivery"` // e.g. "windows_dialog"
	Message   string `json:"message,omitempty"`
}

// SiteProtectOffParams is the typed parameter payload for site.protect.off.
type SiteProtectOffParams struct {
	Slug          string `json:"slug"`
	ChallengeCode string `json:"challenge_code"`
	TTYConfirmed  bool   `json:"tty_confirmed"`
	UIConfirmed   bool   `json:"ui_confirmed,omitempty"`
}

// SiteProtectResult is returned by site.protect.on and site.protect.off.
type SiteProtectResult struct {
	Slug         string `json:"slug"`
	Protected    bool   `json:"protected"`
	AuditLogPath string `json:"audit_log_path"`
}

// SnapshotSaveParams is the typed parameter payload for snapshot.save.
type SnapshotSaveParams struct {
	Slug         string `json:"slug"`
	Label        string `json:"label"`
	IncludeFiles bool   `json:"include_files,omitempty"`
	Async        bool   `json:"async,omitempty"`
}

// SnapshotIDParams is the typed parameter payload for snapshot.restore and snapshot.delete.
type SnapshotIDParams struct {
	Slug  string `json:"slug"`
	ID    string `json:"id"`
	Async bool   `json:"async,omitempty"`
}

// SnapshotInfo describes a saved snapshot.
type SnapshotInfo struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	Label         string `json:"label"`
	Kind          string `json:"kind"` // manual or auto
	DBMode        string `json:"db_mode"`
	DBVersion     string `json:"db_version"`
	IncludesFiles bool   `json:"includes_files"`
	SizeBytes     int64  `json:"size_bytes"`
	CreatedAt     string `json:"created_at"`
}

// SnapshotListResult is returned by snapshot.list.
type SnapshotListResult struct {
	Slug       string         `json:"slug"`
	TotalBytes int64          `json:"total_bytes"`
	Snapshots  []SnapshotInfo `json:"snapshots"`
}

// SnapshotActionResult is returned by snapshot.restore and snapshot.delete.
type SnapshotActionResult struct {
	Slug       string       `json:"slug"`
	Action     string       `json:"action"` // restored or deleted
	Snapshot   SnapshotInfo `json:"snapshot"`
	FreedBytes int64        `json:"freed_bytes,omitempty"`
	DurationMs int64        `json:"duration_ms"`
}

// MailListParams is the typed parameter payload for mail.list.
type MailListParams struct {
	Slug        string `json:"slug"`
	Limit       int    `json:"limit,omitempty"`
	IncludeBody bool   `json:"include_body,omitempty"`
}

// MailMessageInfo mirrors one captured email from state.db.
type MailMessageInfo struct {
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

// MailListResult is returned by mail.list.
type MailListResult struct {
	Slug     string            `json:"slug"`
	Count    int               `json:"count"`
	Messages []MailMessageInfo `json:"messages"`
}

// MailClearResult is returned by mail.clear.
type MailClearResult struct {
	Slug    string `json:"slug"`
	Cleared int64  `json:"cleared"`
}

// RuntimeIDParams is the typed parameter payload for runtimes.remove and runtimes.install.
type RuntimeIDParams struct {
	ID    string `json:"id"`
	Async bool   `json:"async,omitempty"`
}

// RuntimeInstallResult is returned by runtimes.install.
type RuntimeInstallResult struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Status    string `json:"status"` // "downloaded" or "cached"
	Path      string `json:"path,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
}

// RuntimeRemoveResult is returned by runtimes.remove.
type RuntimeRemoveResult struct {
	ID         string `json:"id"`
	Removed    bool   `json:"removed"`
	FreedBytes int64  `json:"freed_bytes"`
	Path       string `json:"path,omitempty"`
}

// RuntimePruneResult is returned by runtimes.prune.
type RuntimePruneResult struct {
	Removed         []RuntimeRemoveResult `json:"removed"`
	TotalFreedBytes int64                 `json:"total_freed_bytes"`
}

// GCResult is returned by system.gc and `slpress gc`.
type GCResult struct {
	AutoSnapshotsRemoved int   `json:"auto_snapshots_removed"`
	LogsRotated          int   `json:"logs_rotated"`
	MailPruned           int64 `json:"mail_pruned"`
	WPCoreZipsRemoved    int   `json:"wp_core_zips_removed"`
	TmpFilesRemoved      int   `json:"tmp_files_removed"`
	FreedBytes           int64 `json:"freed_bytes"`
	HomeDiskBytes        int64 `json:"home_disk_bytes"`
}

// SiteDetail is returned by site.status and `slpress status <slug>`.
type SiteDetail struct {
	SiteSummary
	PublicDir      string      `json:"public_dir"`
	PHPIniPath     string      `json:"php_ini_path,omitempty"`
	Mounts         []MountInfo `json:"mounts,omitempty"`
	WorkerPIDs     []uint32    `json:"worker_pids,omitempty"`
	WorkerPorts    []int       `json:"worker_ports,omitempty"`
	LastRespawnMs  int64       `json:"last_respawn_ms,omitempty"`
	HTTPReachable  bool        `json:"http_reachable"`
	HTTPStatusCode int         `json:"http_status_code,omitempty"`
	HTTPLatencyMs  int64       `json:"http_latency_ms,omitempty"`
	CaddyEndpoint  string      `json:"caddy_endpoint,omitempty"`
	MariaDBRunning bool        `json:"mariadb_running"`
	MariaDBPort    int         `json:"mariadb_port,omitempty"`
	CreatedAt      string      `json:"created_at,omitempty"`
	UpdatedAt      string      `json:"updated_at,omitempty"`
}

// SiteActionResult is returned by site.start and site.stop.
type SiteActionResult struct {
	Slug           string  `json:"slug"`
	Status         string  `json:"status"`
	URL            string  `json:"url"`
	Port           int     `json:"port"`
	DurationMs     int64   `json:"duration_ms"`
	ColdMariaDB    bool    `json:"cold_mariadb,omitempty"`
	MariaDBStartMs int64   `json:"mariadb_start_ms,omitempty"`
	PHPStartMs     int64   `json:"php_start_ms,omitempty"`
	CaddyReloadMs  int64   `json:"caddy_reload_ms,omitempty"`
	SiteRAMMB      float64 `json:"site_ram_mb"`
	TotalRAMMB     float64 `json:"total_ram_mb"`
	Message        string  `json:"message,omitempty"`
}

// --- Milestone 2A: Async Jobs, site_request, db_query_readonly, site_login_url, site_switch_runtime ---

// JobStatusParams is the typed parameter payload for job.status.
type JobStatusParams struct {
	JobID string `json:"job_id"`
}

// JobListParams is the typed parameter payload for job.list.
type JobListParams struct {
	SiteSlug string `json:"site_slug,omitempty"`
	Status   string `json:"status,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// JobInfo reports the live or final state of an async background job.
type JobInfo struct {
	JobID     string          `json:"job_id"`
	Kind      string          `json:"kind"`
	SiteSlug  string          `json:"site_slug,omitempty"`
	Status    string          `json:"status"` // "running", "completed", "failed"
	Stage     string          `json:"stage"`
	Progress  int             `json:"progress"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *APIError       `json:"error,omitempty"`
	CreatedAt string          `json:"created_at"`
	UpdatedAt string          `json:"updated_at"`
}

// JobListResult is returned by job.list.
type JobListResult struct {
	Count int       `json:"count"`
	Jobs  []JobInfo `json:"jobs"`
}

// SiteRequestParams is the typed parameter payload for site.request.
type SiteRequestParams struct {
	Slug    string            `json:"slug"`
	Method  string            `json:"method,omitempty"` // default GET
	Path    string            `json:"path,omitempty"`   // default "/"
	Body    string            `json:"body,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	AsAdmin bool              `json:"as_admin,omitempty"`
}

// SiteRequestResult is returned by site.request.
type SiteRequestResult struct {
	Slug             string            `json:"slug"`
	Method           string            `json:"method"`
	URL              string            `json:"url"`
	AsAdmin          bool              `json:"as_admin"`
	StatusCode       int               `json:"status_code"`
	Status           string            `json:"status"`
	Headers          map[string]string `json:"headers"`
	LatencyMs        int64             `json:"latency_ms"`
	Body             string            `json:"body"`
	BodyBytes        int               `json:"body_bytes"`
	BodyTruncated    bool              `json:"body_truncated"`
	NewDebugLogLines []string          `json:"new_debug_log_lines"`
	NewPHPErrorLines []string          `json:"new_php_error_lines"`
	Redacted         bool              `json:"redacted,omitempty"`
	RedactionHint    string            `json:"redaction_hint,omitempty"`
}

// SiteDBQueryParams is the typed parameter payload for site.db.query (read-only).
type SiteDBQueryParams struct {
	Slug  string `json:"slug"`
	SQL   string `json:"sql"`
	Limit int    `json:"limit,omitempty"` // capped at 200
}

// SiteDBQueryResult is returned by site.db.query.
type SiteDBQueryResult struct {
	Slug          string           `json:"slug"`
	DBMode        string           `json:"db_mode"`
	Columns       []string         `json:"columns"`
	Rows          []map[string]any `json:"rows"`
	RowCount      int              `json:"row_count"`
	Truncated     bool             `json:"truncated"`
	Redacted      bool             `json:"redacted"`
	RedactionHint string           `json:"redaction_hint,omitempty"`
	DurationMs    int64            `json:"duration_ms"`
}

// SiteLoginURLParams is the typed parameter payload for site.login_url.
type SiteLoginURLParams struct {
	Slug string `json:"slug"`
	User string `json:"user,omitempty"`
}

// SiteLoginURLResult is returned by site.login_url.
type SiteLoginURLResult struct {
	Slug      string `json:"slug"`
	URL       string `json:"url"`
	UserLogin string `json:"user_login"`
	ExpiresAt string `json:"expires_at"`
}

// SiteSwitchRuntimeParams is the typed parameter payload for site.switch_runtime.
type SiteSwitchRuntimeParams struct {
	Slug       string `json:"slug"`
	PHPVersion string `json:"php_version,omitempty"`
	WPVersion  string `json:"wp_version,omitempty"`
	DBVersion  string `json:"db_version,omitempty"` // e.g. "11.4", "11.8", "12.3", "10.11", or "sqlite"
	Async      bool   `json:"async,omitempty"`
}

// SiteSwitchRuntimeResult is returned by site.switch_runtime.
type SiteSwitchRuntimeResult struct {
	Slug           string   `json:"slug"`
	AutoSnapshotID string   `json:"auto_snapshot_id,omitempty"`
	OldPHPVersion  string   `json:"old_php_version,omitempty"`
	NewPHPVersion  string   `json:"new_php_version,omitempty"`
	OldWPVersion   string   `json:"old_wp_version,omitempty"`
	NewWPVersion   string   `json:"new_wp_version,omitempty"`
	OldDBMode      string   `json:"old_db_mode,omitempty"`
	OldDBVersion   string   `json:"old_db_version,omitempty"`
	NewDBMode      string   `json:"new_db_mode,omitempty"`
	NewDBVersion   string   `json:"new_db_version,omitempty"`
	Restarted      bool     `json:"restarted"`
	Notes          []string `json:"notes,omitempty"`
	DurationMs     int64    `json:"duration_ms"`
}

// SiteImportLocalWPParams is the typed parameter payload for site.import_localwp.
type SiteImportLocalWPParams struct {
	Folder     string `json:"folder"`
	Slug       string `json:"slug,omitempty"`
	PHPVersion string `json:"php_version,omitempty"`
	HTTPS      bool   `json:"https,omitempty"`
	PortOnly   bool   `json:"port_only,omitempty"`
	TLD        string `json:"tld,omitempty"`
	NoStart    bool   `json:"no_start,omitempty"`
	Async      bool   `json:"async,omitempty"`
}

// SiteImportLocalWPResult is returned by site.import_localwp.
type SiteImportLocalWPResult struct {
	Slug            string   `json:"slug"`
	URL             string   `json:"url"`
	Port            int      `json:"port"`
	HTTPSEnabled    bool     `json:"https_enabled"`
	Status          string   `json:"status"`
	PHPVersion      string   `json:"php_version"`
	DBMode          string   `json:"db_mode"`
	DBVersion       string   `json:"db_version"`
	WPVersion       string   `json:"wp_version"`
	SourceFolder    string   `json:"source_folder"`
	SQLSource       string   `json:"sql_source"`
	SQLFiles        []string `json:"sql_files,omitempty"`
	OldURL          string   `json:"old_url,omitempty"`
	StaleSQLWarning string   `json:"stale_sql_warning,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	URLReplacePass  int      `json:"url_replace_passes"`
	DiviCacheClear  bool     `json:"divi_cache_cleared"`
	DurationMs      int64    `json:"duration_ms"`
}

// SiteExportParams is the typed parameter payload for site.export.
type SiteExportParams struct {
	Slug    string `json:"slug"`
	OutPath string `json:"out_path,omitempty"`
	Async   bool   `json:"async,omitempty"`
}

// ExportMountSummary describes a skipped NTFS junction recorded in sleek-export.json.
type ExportMountSummary struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	SourceDir string `json:"source_dir"`
	RelTarget string `json:"rel_target"`
}

// SiteExportResult is returned by site.export.
type SiteExportResult struct {
	SourceSlug            string               `json:"source_slug"`
	ZipPath               string               `json:"zip_path"`
	SizeBytes             int64                `json:"size_bytes"`
	FilesCount            int                  `json:"files_count"`
	SkippedJunctions      int                  `json:"skipped_junctions"`
	SkippedSleekMUPlugins int                  `json:"skipped_sleek_mu_plugins"`
	Mounts                []ExportMountSummary `json:"mounts,omitempty"`
	DurationMs            int64                `json:"duration_ms"`
}

// SiteImportParams is the typed parameter payload for site.import.
type SiteImportParams struct {
	ZipPath    string `json:"zip_path"`
	Slug       string `json:"slug"`
	PHPVersion string `json:"php_version,omitempty"`
	DBMode     string `json:"db_mode,omitempty"`
	HTTPS      bool   `json:"https,omitempty"`
	PortOnly   bool   `json:"port_only,omitempty"`
	TLD        string `json:"tld,omitempty"`
	NoStart    bool   `json:"no_start,omitempty"`
	Async      bool   `json:"async,omitempty"`
}

// SiteImportResult is returned by site.import.
type SiteImportResult struct {
	Slug           string               `json:"slug"`
	URL            string               `json:"url"`
	Port           int                  `json:"port"`
	HTTPSEnabled   bool                 `json:"https_enabled"`
	Status         string               `json:"status"`
	PHPVersion     string               `json:"php_version"`
	DBMode         string               `json:"db_mode"`
	DBVersion      string               `json:"db_version"`
	WPVersion      string               `json:"wp_version"`
	SourceKind     string               `json:"source_kind"`
	BlueprintName  string               `json:"blueprint_name,omitempty"`
	OldURL         string               `json:"old_url,omitempty"`
	URLReplacePass int                  `json:"url_replace_passes"`
	DiviCacheClear bool                 `json:"divi_cache_cleared"`
	SkippedMounts  []ExportMountSummary `json:"skipped_mounts,omitempty"`
	CAWarning      string               `json:"ca_warning,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
	DurationMs     int64                `json:"duration_ms"`
}

// BlueprintSummary describes one saved blueprint archive.
type BlueprintSummary struct {
	Name       string `json:"name"`
	ZipPath    string `json:"zip_path"`
	SizeBytes  int64  `json:"size_bytes"`
	CreatedAt  string `json:"created_at"`
	SourceSlug string `json:"source_slug,omitempty"`
	PHPVersion string `json:"php_version,omitempty"`
	DBMode     string `json:"db_mode,omitempty"`
	WPVersion  string `json:"wp_version,omitempty"`
	Sanitized  bool   `json:"sanitized"`
}

// BlueprintListResult is returned by blueprint.list.
type BlueprintListResult struct {
	Count      int                `json:"count"`
	Blueprints []BlueprintSummary `json:"blueprints"`
}

// BlueprintSaveParams is the typed parameter payload for blueprint.save.
type BlueprintSaveParams struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Sanitize bool   `json:"sanitize"`
	Async    bool   `json:"async,omitempty"`
}

// BlueprintSanitizeSummary mirrors sites.SanitizeSummary for IPC transport.
type BlueprintSanitizeSummary struct {
	RemovedNonAdminUsers int  `json:"removed_non_admin_users"`
	StrippedWCOrders     int  `json:"stripped_wc_orders"`
	StrippedWCSessions   bool `json:"stripped_wc_sessions"`
	AnonymizedEmails     bool `json:"anonymized_emails"`
	AdminPasswordReset   bool `json:"admin_password_reset"`
}

// BlueprintSaveResult is returned by blueprint.save.
type BlueprintSaveResult struct {
	Name                  string                    `json:"name"`
	SourceSlug            string                    `json:"source_slug"`
	ZipPath               string                    `json:"zip_path"`
	SizeBytes             int64                     `json:"size_bytes"`
	FilesCount            int                       `json:"files_count"`
	SkippedJunctions      int                       `json:"skipped_junctions"`
	SkippedSleekMUPlugins int                       `json:"skipped_sleek_mu_plugins"`
	Sanitized             bool                      `json:"sanitized"`
	SanitizeSummary       *BlueprintSanitizeSummary `json:"sanitize_summary,omitempty"`
	DevAdminPassword      string                    `json:"dev_admin_password,omitempty"`
	DurationMs            int64                     `json:"duration_ms"`
}

// BlueprintDeleteParams is the typed parameter payload for blueprint.delete.
type BlueprintDeleteParams struct {
	Name string `json:"name"`
}

// BlueprintDeleteResult is returned by blueprint.delete.
type BlueprintDeleteResult struct {
	Name       string `json:"name"`
	Deleted    bool   `json:"deleted"`
	FreedBytes int64  `json:"freed_bytes"`
	ZipPath    string `json:"zip_path"`
}

// SiteShareParams is the typed parameter payload for site.share.
type SiteShareParams struct {
	Slug                string `json:"slug"`
	Action              string `json:"action"` // "start", "stop", "status"
	TTL                 string `json:"ttl,omitempty"`
	NoAuth              bool   `json:"no_auth,omitempty"`
	ConfirmNoAuth       bool   `json:"confirm_no_auth,omitempty"`
	ConfirmCustomerData bool   `json:"confirm_customer_data,omitempty"`
}

// SiteShareResult is returned by site.share.
type SiteShareResult struct {
	Slug                string `json:"slug"`
	Action              string `json:"action"`
	Active              bool   `json:"active"`
	PublicURL           string `json:"public_url,omitempty"`
	PreviewListenerURL  string `json:"preview_listener_url,omitempty"`
	PreviewPort         int    `json:"preview_port,omitempty"`
	AuthEnabled         bool   `json:"auth_enabled"`
	AuthUsername        string `json:"auth_username,omitempty"`
	AuthPassword        string `json:"auth_password,omitempty"`
	ExpiresAt           string `json:"expires_at,omitempty"`
	TTLSeconds          int64  `json:"ttl_seconds,omitempty"`
	LogPath             string `json:"log_path,omitempty"`
	CloudflaredPID      uint32 `json:"cloudflared_pid,omitempty"`
	CustomerDataWarning string `json:"customer_data_warning,omitempty"`
	Message             string `json:"message,omitempty"`
}

// --- Milestone 3: Desktop GUI & System Tray RPC Types ---

// SiteStopAllResult is returned by site.stop_all.
type SiteStopAllResult struct {
	StoppedSlugs []string `json:"stopped_slugs"`
	StoppedCount int      `json:"stopped_count"`
	TotalRAMMB   float64  `json:"total_ram_mb"`
	DurationMs   int64    `json:"duration_ms"`
}

// SiteIdleStopParams is the typed parameter payload for site.idle_stop.
type SiteIdleStopParams struct {
	Slug            string `json:"slug"`
	IdleStopMinutes int    `json:"idle_stop_minutes"` // 0 disables idle-stop; otherwise 1..1440 minutes
}

// SiteIdleStopResult is returned by site.idle_stop.
type SiteIdleStopResult struct {
	Slug            string `json:"slug"`
	IdleStopMinutes int    `json:"idle_stop_minutes"`
	Enabled         bool   `json:"enabled"`
}

// RuntimeItemInfo describes one runtime catalog entry and its install status.
type RuntimeItemInfo struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Version         string `json:"version"`
	Default         bool   `json:"default"`
	Installed       bool   `json:"installed"`
	InstallState    string `json:"install_state,omitempty"` // "pending", "downloading", "extracting", "cached", "installed", "failed"
	InstallPath     string `json:"install_path,omitempty"`
	DownloadedBytes int64  `json:"downloaded_bytes,omitempty"`
	TotalBytes      int64  `json:"total_bytes,omitempty"`
	BytesPerSec     int64  `json:"bytes_per_sec,omitempty"`
	InUse           bool   `json:"in_use"`
	SizeBytes       int64  `json:"size_bytes"`
	StatusNote      string `json:"status_note,omitempty"`
}

// RuntimesListResult is returned by runtimes.list.
type RuntimesListResult struct {
	ManifestSource string            `json:"manifest_source"`
	UpdatedAt      string            `json:"updated_at"`
	RuntimesDir    string            `json:"runtimes_dir,omitempty"`
	DefaultsReady  bool              `json:"defaults_ready"`
	TotalBytes     int64             `json:"total_bytes"`
	HomeDiskBytes  int64             `json:"home_disk_bytes"`
	Runtimes       []RuntimeItemInfo `json:"runtimes"`
}

// SystemInitRuntimesParams controls async first-time runtime initialization via system.init_runtimes.
type SystemInitRuntimesParams struct {
	Async bool `json:"async,omitempty"`
}

// SystemInitRuntimesResult summarizes the completed default runtime initialization.
type SystemInitRuntimesResult struct {
	TotalCount     int      `json:"total_count"`
	InstalledCount int      `json:"installed_count"`
	CachedCount    int      `json:"cached_count"`
	RuntimeIDs     []string `json:"runtime_ids"`
	TotalBytes     int64    `json:"total_bytes"`
	DurationMs     int64    `json:"duration_ms"`
}

// UpdateStatusResult is returned by system.update.status and system.update.stage.
type UpdateStatusResult struct {
	CurrentVersion   string   `json:"current_version"`
	Staged           bool     `json:"staged"`
	StagedAt         string   `json:"staged_at,omitempty"`
	ReleaseURL       string   `json:"release_url,omitempty"`
	VerifiedKeyIndex int      `json:"verified_key_index,omitempty"`
	VerifiedKeyLabel string   `json:"verified_key_label,omitempty"`
	TrustedComment   string   `json:"trusted_comment,omitempty"`
	StagedBinaries   []string `json:"staged_binaries,omitempty"`
	BinDir           string   `json:"bin_dir,omitempty"`
	Message          string   `json:"message,omitempty"`
}

// UpdateStageParams is the typed parameter payload for system.update.stage.
type UpdateStageParams struct {
	ReleaseURL string `json:"release_url,omitempty"`
}

// MarshalParams encodes v to json.RawMessage for an RPCRequest.
func MarshalParams(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal rpc params: %w", err)
	}
	return json.RawMessage(b), nil
}
