package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

const (
	// EnvHomeOverride is an optional temporary override; home.toml is always the primary source of truth.
	EnvHomeOverride = "SLPRESS_HOME"
)

// PointerFilePathOverride allows unit tests to redirect home.toml without touching %LOCALAPPDATA%.
var PointerFilePathOverride string

// HomePointer is stored in %LOCALAPPDATA%\SleekLocal\Press\home.toml.
type HomePointer struct {
	Home string `toml:"home" json:"home"`
}

// HomeResolution describes how SLPRESS_HOME was resolved.
type HomeResolution struct {
	Home        string `json:"home"`
	Source      string `json:"source"`       // "home.toml" or "env_override"
	PointerFile string `json:"pointer_file"` // %LOCALAPPDATA%\SleekLocal\Press\home.toml
	PointerHome string `json:"pointer_home,omitempty"`
}

// DefaultPointerFilePath returns %LOCALAPPDATA%\SleekLocal\Press\home.toml on Windows.
func DefaultPointerFilePath() (string, error) {
	if PointerFilePathOverride != "" {
		return PointerFilePathOverride, nil
	}
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		var err error
		localAppData, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("resolve user local app data dir: %w", err)
		}
	}
	return filepath.Join(localAppData, "SleekLocal", "Press", "home.toml"), nil
}

// ReadHomePointer reads %LOCALAPPDATA%\SleekLocal\Press\home.toml.
func ReadHomePointer() (HomePointer, string, error) {
	pPath, err := DefaultPointerFilePath()
	if err != nil {
		return HomePointer{}, "", err
	}
	var ptr HomePointer
	data, err := os.ReadFile(pPath)
	if err != nil {
		return HomePointer{}, pPath, err
	}
	if _, err := toml.Decode(string(data), &ptr); err != nil {
		return HomePointer{}, pPath, fmt.Errorf("parse %s: %w", pPath, err)
	}
	ptr.Home = strings.TrimSpace(ptr.Home)
	if ptr.Home == "" {
		return HomePointer{}, pPath, fmt.Errorf("%s has empty home path", pPath)
	}
	return ptr, pPath, nil
}

// ValidateHomePath checks that a SleekLocal data home path does not contain
// characters that break Windows PATH splitting or MariaDB/PHP INI parsing (such as ';' or control characters).
func ValidateHomePath(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			"SleekLocal home path cannot be empty.",
			"Provide a valid directory path such as D:\\SleekLocal-Press-Data.",
			false,
		)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("SleekLocal home path %q contains unsupported control characters.", trimmed),
				"Choose a standard directory path without control characters (e.g. D:\\SleekLocal-Press-Data).",
				false,
			)
		}
	}
	if strings.Contains(trimmed, ";") {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("SleekLocal home path %q contains a semicolon (';'), which is unsupported on Windows because PATH and runtime INI files treat ';' as a delimiter.", trimmed),
			"Choose a directory path without ';' (e.g. D:\\SleekLocal-Press-Data).",
			false,
		)
	}
	return nil
}

// WriteHomePointer atomically writes %LOCALAPPDATA%\SleekLocal\Press\home.toml.
func WriteHomePointer(homeDir string) (string, error) {
	if err := ValidateHomePath(homeDir); err != nil {
		return "", err
	}
	absHome, err := filepath.Abs(strings.TrimSpace(homeDir))
	if err != nil {
		return "", fmt.Errorf("resolve absolute home path: %w", err)
	}
	pPath, err := DefaultPointerFilePath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(pPath), 0o700); err != nil {
		return "", fmt.Errorf("create pointer directory: %w", err)
	}
	var buf bytes.Buffer
	buf.WriteString("# SleekLocal data home pointer (managed by `slpress init --home <path>`)\n")
	if err := toml.NewEncoder(&buf).Encode(HomePointer{Home: absHome}); err != nil {
		return "", fmt.Errorf("encode home.toml: %w", err)
	}
	tmpPath := pPath + ".tmp"
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0o600); err != nil {
		return "", fmt.Errorf("write temp home.toml: %w", err)
	}
	if err := os.Rename(tmpPath, pPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("commit home.toml: %w", err)
	}
	return pPath, nil
}

// ResolveHome reads home.toml first, honoring SLPRESS_HOME only as an optional temporary override.
func ResolveHome() (HomeResolution, error) {
	ptr, pPath, ptrErr := ReadHomePointer()
	envOverride := strings.TrimSpace(os.Getenv(EnvHomeOverride))

	if envOverride != "" {
		if err := ValidateHomePath(envOverride); err != nil {
			return HomeResolution{}, err
		}
		absEnv, err := filepath.Abs(envOverride)
		if err != nil {
			return HomeResolution{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Invalid SLPRESS_HOME override %q: %v", envOverride, err),
				"Unset SLPRESS_HOME or provide a valid directory path.",
				false,
			)
		}
		return HomeResolution{
			Home:        absEnv,
			Source:      "env_override",
			PointerFile: pPath,
			PointerHome: ptr.Home,
		}, nil
	}

	if ptrErr != nil {
		if errors.Is(ptrErr, os.ErrNotExist) {
			return HomeResolution{}, ipc.NewError(
				ipc.CodeInitRequired,
				fmt.Sprintf("SleekLocal is not initialized (%s not found).", pPath),
				"Run `slpress init --home <path>` (prefer a non-C: drive such as D:\\...).",
				false,
			)
		}
		return HomeResolution{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to read %s: %v", pPath, ptrErr),
			"Re-run `slpress init --home <path>` to repair home.toml.",
			false,
		)
	}

	if err := ValidateHomePath(ptr.Home); err != nil {
		return HomeResolution{}, err
	}
	absHome, err := filepath.Abs(ptr.Home)
	if err != nil {
		return HomeResolution{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Invalid path in %s: %v", pPath, err),
			"Re-run `slpress init --home <path>` with a valid absolute path.",
			false,
		)
	}

	return HomeResolution{
		Home:        absHome,
		Source:      "home.toml",
		PointerFile: pPath,
		PointerHome: absHome,
	}, nil
}

// Paths holds every SleekLocal directory and C:-redirect target strictly under <SLPRESS_HOME>.
type Paths struct {
	Home        string `json:"home"`
	ConfigFile  string `json:"config_file"`
	SecretsFile string `json:"secrets_file"`
	StateDB     string `json:"state_db"`

	TmpDir       string `json:"tmp_dir"`
	TmpPHP       string `json:"tmp_php"`
	TmpMariaDB   string `json:"tmp_mariadb"`
	TmpOpcache   string `json:"tmp_opcache"`
	TmpDownloads string `json:"tmp_downloads"`
	TmpWPCLI     string `json:"tmp_wpcli"`

	RuntimesDir    string `json:"runtimes_dir"`
	CaddyDir       string `json:"caddy_dir"`
	PHPDir         string `json:"php_dir"`
	MariaDBDir     string `json:"mariadb_dir"`
	WPCLIDir       string `json:"wpcli_dir"`
	WPCLICacheDir  string `json:"wpcli_cache_dir"`
	WPCLIPkgDir    string `json:"wpcli_packages_dir"`
	WPCLIConfig    string `json:"wpcli_config_path"`
	AdminerDir     string `json:"adminer_dir"`
	XdebugDir      string `json:"xdebug_dir"`
	ImagickDir     string `json:"imagick_dir"`
	CloudflaredDir string `json:"cloudflared_dir"`
	WPCoreCacheDir string `json:"wp_core_cache_dir"`

	ServicesDir        string `json:"services_dir"`
	CaddyServiceDir    string `json:"caddy_service_dir"`
	CaddyAdminSock     string `json:"caddy_admin_sock"`
	CaddyConfigFile    string `json:"caddy_config_file"`
	CaddyDataDir       string `json:"caddy_data_dir"`
	CaddyXDGData       string `json:"caddy_xdg_data"`
	CaddyXDGConfig     string `json:"caddy_xdg_config"`
	CAWarningShownFile string `json:"ca_warning_shown_file"`
	AdminerServiceDir  string `json:"adminer_service_dir"`
	WPVersionCacheFile string `json:"wp_version_cache_file"`
	TokensDir          string `json:"tokens_dir"`
	WebViewDir         string `json:"webview_dir"`

	LogsDir      string `json:"logs_dir"`
	AuditLogFile string `json:"audit_log_file"`

	BlueprintsDir string `json:"blueprints_dir"`
	SitesDir      string `json:"sites_dir"`
}

// NewPaths constructs all C:-clean paths anchored inside home.
func NewPaths(home string) Paths {
	cleanHome := filepath.Clean(home)
	tmpDir := filepath.Join(cleanHome, "tmp")
	runtimesDir := filepath.Join(cleanHome, "runtimes")
	servicesDir := filepath.Join(cleanHome, "services")
	caddyServiceDir := filepath.Join(servicesDir, "caddy")
	wpcliDir := filepath.Join(runtimesDir, "wp-cli")
	logsDir := filepath.Join(cleanHome, "logs")

	return Paths{
		Home:        cleanHome,
		ConfigFile:  filepath.Join(cleanHome, "config.toml"),
		SecretsFile: filepath.Join(cleanHome, "secrets.dpapi"),
		StateDB:     filepath.Join(cleanHome, "state.db"),

		TmpDir:       tmpDir,
		TmpPHP:       filepath.Join(tmpDir, "php"),
		TmpMariaDB:   filepath.Join(tmpDir, "mariadb"),
		TmpOpcache:   filepath.Join(tmpDir, "opcache"),
		TmpDownloads: filepath.Join(tmpDir, "downloads"),
		TmpWPCLI:     filepath.Join(tmpDir, "wp-cli"),

		RuntimesDir:    runtimesDir,
		CaddyDir:       filepath.Join(runtimesDir, "caddy"),
		PHPDir:         filepath.Join(runtimesDir, "php"),
		MariaDBDir:     filepath.Join(runtimesDir, "mariadb"),
		WPCLIDir:       wpcliDir,
		WPCLICacheDir:  filepath.Join(tmpDir, "wp-cli", "cache"),
		WPCLIPkgDir:    filepath.Join(wpcliDir, "packages"),
		WPCLIConfig:    filepath.Join(wpcliDir, "config.yml"),
		AdminerDir:     filepath.Join(runtimesDir, "adminer"),
		XdebugDir:      filepath.Join(runtimesDir, "xdebug"),
		ImagickDir:     filepath.Join(runtimesDir, "imagick"),
		CloudflaredDir: filepath.Join(runtimesDir, "cloudflared"),
		WPCoreCacheDir: filepath.Join(runtimesDir, "wp-core-cache"),

		ServicesDir:        servicesDir,
		CaddyServiceDir:    caddyServiceDir,
		CaddyAdminSock:     filepath.Join(caddyServiceDir, "admin.sock"),
		CaddyConfigFile:    filepath.Join(caddyServiceDir, "config.json"),
		CaddyDataDir:       filepath.Join(caddyServiceDir, "data"),
		CaddyXDGData:       filepath.Join(caddyServiceDir, "xdg-data"),
		CaddyXDGConfig:     filepath.Join(caddyServiceDir, "xdg-config"),
		CAWarningShownFile: filepath.Join(caddyServiceDir, ".ca-warning-shown"),
		AdminerServiceDir:  filepath.Join(servicesDir, "adminer"),
		WPVersionCacheFile: filepath.Join(servicesDir, "wp-version-cache.json"),
		TokensDir:          filepath.Join(servicesDir, "tokens"),
		WebViewDir:         filepath.Join(servicesDir, "webview"),

		LogsDir:      logsDir,
		AuditLogFile: filepath.Join(logsDir, "audit.log"),

		BlueprintsDir: filepath.Join(cleanHome, "blueprints"),
		SitesDir:      filepath.Join(cleanHome, "sites"),
	}
}

// EnsureDirs creates the complete directory tree inside <SLPRESS_HOME>.
func (p Paths) EnsureDirs() error {
	dirs := []string{
		p.Home,
		p.TmpDir, p.TmpPHP, p.TmpMariaDB, p.TmpOpcache, p.TmpDownloads, p.TmpWPCLI, p.WPCLICacheDir,
		p.RuntimesDir, p.CaddyDir, p.PHPDir, p.MariaDBDir, p.WPCLIDir, p.WPCLIPkgDir, p.AdminerDir, p.XdebugDir, p.ImagickDir, p.WPCoreCacheDir,
		p.ServicesDir, p.CaddyServiceDir, p.CaddyDataDir, p.CaddyXDGData, p.CaddyXDGConfig, p.AdminerServiceDir, p.TokensDir, p.WebViewDir,
		p.LogsDir, p.BlueprintsDir, p.SitesDir,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create dir %s: %w", d, err)
		}
	}
	if err := ProtectHomeACL(p.Home); err != nil {
		return fmt.Errorf("protect SLPRESS_HOME ACL %s: %w", p.Home, err)
	}
	return nil
}

// WPCLIEnv returns the mandatory C:-redirect environment variables for every WP-CLI invocation.
func (p Paths) WPCLIEnv() map[string]string {
	return map[string]string{
		"WP_CLI_CACHE_DIR":    p.WPCLICacheDir,
		"WP_CLI_PACKAGES_DIR": p.WPCLIPkgDir,
		"WP_CLI_CONFIG_PATH":  p.WPCLIConfig,
		"TEMP":                p.TmpWPCLI,
		"TMP":                 p.TmpWPCLI,
	}
}

// PHPIniRedirects returns the mandatory C:-redirect directives for generated php.ini files.
// opcache.file_cache is intentionally omitted on Windows to avoid 260-char MAX_PATH file cache paths
// (in-memory OPcache SHM remains enabled per worker).
func (p Paths) PHPIniRedirects() map[string]string {
	return map[string]string{
		"sys_temp_dir":      p.TmpPHP,
		"upload_tmp_dir":    p.TmpPHP,
		"session.save_path": p.TmpPHP,
	}
}

// CaddyEnv returns environment variables that keep Caddy storage and XDG state strictly off C:.
func (p Paths) CaddyEnv() map[string]string {
	return map[string]string{
		"XDG_DATA_HOME":   p.CaddyXDGData,
		"XDG_CONFIG_HOME": p.CaddyXDGConfig,
		"HOME":            p.CaddyServiceDir,
		"TEMP":            p.TmpDir,
		"TMP":             p.TmpDir,
	}
}

// GlobalConfig is stored in <SLPRESS_HOME>\config.toml.
type GlobalConfig struct {
	DefaultPHP             string `toml:"default_php" json:"default_php"`
	DefaultMariaDB         string `toml:"default_mariadb" json:"default_mariadb"`
	DefaultDBMode          string `toml:"default_db_mode" json:"default_db_mode"`
	MariaDBPort            int    `toml:"mariadb_port" json:"mariadb_port"`
	SMTPPort               int    `toml:"smtp_port" json:"smtp_port"`
	InnoDBBufferPoolSize   string `toml:"innodb_buffer_pool_size" json:"innodb_buffer_pool_size"`
	UltraLowRAM            bool   `toml:"ultra_low_ram" json:"ultra_low_ram"`
	PHPWorkersPerSite      int    `toml:"php_workers_per_site" json:"php_workers_per_site"`
	IdleStopMinutes        int    `toml:"idle_stop_minutes" json:"idle_stop_minutes"`
	RebootRestore          string `toml:"reboot_restore" json:"reboot_restore"`
	CaddyAdminFallbackPort int    `toml:"caddy_admin_fallback_port" json:"caddy_admin_fallback_port"`
	Theme                  string `toml:"theme" json:"theme"`
	StartAtSignIn          bool   `toml:"start_at_sign_in" json:"start_at_sign_in"`
	PreferredEditor        string `toml:"preferred_editor,omitempty" json:"preferred_editor,omitempty"`
	CustomEditorPath       string `toml:"custom_editor_path,omitempty" json:"custom_editor_path,omitempty"`
	BackupExportDir        string `toml:"backup_export_dir,omitempty" json:"backup_export_dir,omitempty"`
}

// hasUnsafeWindowsPrefix reports whether raw starts with Win32 device, extended-length,
// or UNC network prefixes (`\\?\`, `\\.\`, `\\`, `//`) that could bypass path policy checks.
func hasUnsafeWindowsPrefix(raw string) bool {
	if strings.HasPrefix(raw, `\\?\`) || strings.HasPrefix(raw, `\\.\`) ||
		strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) ||
		strings.HasPrefix(raw, `/\`) || strings.HasPrefix(raw, `\/`) {
		return true
	}
	return false
}

func checkBlockedSystemOrRootDir(cleaned string, label string) error {
	vol := filepath.VolumeName(cleaned)
	if vol != "" {
		rest := strings.TrimPrefix(cleaned, vol)
		if rest == "" || rest == `\` || rest == `/` {
			return ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing drive root %q as %s.", cleaned, label), "Pick a dedicated subfolder such as D:\\SleekLocal-Backups.", false)
		}
	}
	lower := strings.ToLower(cleaned)
	sysDrive := strings.ToLower(strings.TrimSpace(os.Getenv("SystemDrive")))
	if sysDrive == "" {
		sysDrive = "c:"
	}
	blockedPrefixes := []string{
		`c:\windows`,
		`c:\program files`,
		`c:\program files (x86)`,
		`c:\programdata`,
		`c:\$recycle.bin`,
		`c:\system volume information`,
		sysDrive + `\windows`,
		sysDrive + `\program files`,
		sysDrive + `\program files (x86)`,
		sysDrive + `\programdata`,
	}
	for _, envName := range []string{"WINDIR", "SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		if ev := strings.TrimSpace(os.Getenv(envName)); ev != "" {
			blockedPrefixes = append(blockedPrefixes, strings.ToLower(filepath.Clean(ev)))
		}
	}
	for _, bp := range blockedPrefixes {
		if bp == "" {
			continue
		}
		if lower == bp || strings.HasPrefix(lower, bp+`\`) {
			return ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing Windows system directory %q as %s.", cleaned, label), "Pick a user-owned folder or cloud-synced subfolder (Dropbox, Google Drive, OneDrive).", false)
		}
	}
	return nil
}

// ValidateBackupExportDir validates an optional custom default export/backup folder,
// refusing device/extended/UNC paths, drive roots, and Windows system directories to protect user files.
func ValidateBackupExportDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Backup/export folder path contains invalid control characters.", "Choose a normal local or cloud-synced folder (e.g. D:\\Backups\\SleekLocal).", false)
	}
	if hasUnsafeWindowsPrefix(trimmed) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing device, extended-length, or UNC path %q as a backup/export folder.", trimmed), "Choose a standard local drive subfolder such as D:\\Backups\\SleekLocal.", false)
	}
	if !filepath.IsAbs(trimmed) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Backup/export folder %q must be an absolute path.", trimmed), "Choose a full folder path such as D:\\Backups\\SleekLocal or your Dropbox/OneDrive/Google Drive subfolder.", false)
	}
	cleaned := filepath.Clean(trimmed)
	if hasUnsafeWindowsPrefix(cleaned) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing device, extended-length, or UNC path %q as a backup/export folder.", cleaned), "Choose a standard local drive subfolder such as D:\\Backups\\SleekLocal.", false)
	}
	if err := checkBlockedSystemOrRootDir(cleaned, "a backup/export folder"); err != nil {
		return "", err
	}
	if eval, err := filepath.EvalSymlinks(cleaned); err == nil && eval != "" {
		evalClean := filepath.Clean(eval)
		if hasUnsafeWindowsPrefix(evalClean) {
			return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing symlink target %q as a backup/export folder.", evalClean), "Choose a standard local drive subfolder.", false)
		}
		if err := checkBlockedSystemOrRootDir(evalClean, "a backup/export folder"); err != nil {
			return "", err
		}
	}
	return cleaned, nil
}

// ValidateExportOutputPath validates an explicit `--out` path for `slpress export`.
// Refuses device/extended/UNC paths, drive roots, and Windows/Program Files system directories.
// If the validated target is an existing directory (or ends with a path separator), appends `<slug>.zip`.
func ValidateExportOutputPath(raw, slug string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Export output path contains invalid control characters.", "Choose a normal local subfolder and filename (e.g. D:\\Backups\\site.zip).", false)
	}
	if hasUnsafeWindowsPrefix(trimmed) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing device, extended-length, or UNC path %q as an export destination.", trimmed), "Choose a standard local drive subfolder such as D:\\Backups\\site.zip.", false)
	}
	absOut, err := filepath.Abs(trimmed)
	if err != nil {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid export output path %q: %v", trimmed, err), "Provide a valid file or folder path.", false)
	}
	cleaned := filepath.Clean(absOut)
	if hasUnsafeWindowsPrefix(cleaned) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Refusing device, extended-length, or UNC path %q as an export destination.", cleaned), "Choose a standard local drive subfolder such as D:\\Backups\\site.zip.", false)
	}

	isDirTarget := strings.HasSuffix(trimmed, `\`) || strings.HasSuffix(trimmed, `/`)
	if !isDirTarget {
		if fi, statErr := os.Stat(cleaned); statErr == nil && fi.IsDir() {
			isDirTarget = true
		}
	}
	if isDirTarget {
		validDir, vErr := ValidateBackupExportDir(cleaned)
		if vErr != nil {
			return "", vErr
		}
		fileName := strings.TrimSpace(slug)
		if fileName == "" {
			fileName = "site-export"
		}
		return filepath.Join(validDir, fileName+".zip"), nil
	}

	// File target: validate its parent directory against drive-root and system-directory policy.
	parentDir := filepath.Dir(cleaned)
	if _, vErr := ValidateBackupExportDir(parentDir); vErr != nil {
		return "", vErr
	}
	return cleaned, nil
}

// NormalizeTheme validates and normalizes a UI theme preference ("system", "light", or "dark").
func NormalizeTheme(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "system":
		return "system", true
	case "light":
		return "light", true
	case "dark":
		return "dark", true
	default:
		return "", false
	}
}

// DefaultGlobalConfig returns SleekLocal's low-RAM global defaults.
func DefaultGlobalConfig() GlobalConfig {
	return GlobalConfig{
		DefaultPHP:             "8.4",
		DefaultMariaDB:         "11.4",
		DefaultDBMode:          "mariadb",
		MariaDBPort:            3307,
		SMTPPort:               1025,
		InnoDBBufferPoolSize:   "32M",
		UltraLowRAM:            false,
		PHPWorkersPerSite:      2,
		IdleStopMinutes:        0,
		RebootRestore:          "none",
		CaddyAdminFallbackPort: 20190,
		Theme:                  "system",
	}
}

// LoadOrCreateGlobalConfig loads config.toml or writes defaults if missing.
func LoadOrCreateGlobalConfig(configPath string) (GlobalConfig, error) {
	cfg := DefaultGlobalConfig()
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if writeErr := WriteGlobalConfig(configPath, cfg); writeErr != nil {
				return cfg, writeErr
			}
			return cfg, nil
		}
		return cfg, err
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", configPath, err)
	}
	if norm, ok := NormalizeTheme(cfg.Theme); ok {
		cfg.Theme = norm
	} else {
		cfg.Theme = "system"
	}
	return cfg, nil
}

// WriteGlobalConfig atomically writes <SLPRESS_HOME>\config.toml.
func WriteGlobalConfig(configPath string, cfg GlobalConfig) error {
	var buf bytes.Buffer
	buf.WriteString("# SleekLocal global configuration\n")
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return fmt.Errorf("encode config.toml: %w", err)
	}
	tmpPath := configPath + ".tmp"
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write temp config.toml: %w", err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit config.toml: %w", err)
	}
	return nil
}
