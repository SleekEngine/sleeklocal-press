package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// AllowedTagColors defines the curated 6-color workspace tag palette.
var AllowedTagColors = map[string]bool{
	"mint":    true,
	"blue":    true,
	"purple":  true,
	"amber":   true,
	"rose":    true,
	"emerald": true,
}

// SiteTag is a colorful label badge attached to a local WordPress site.
type SiteTag struct {
	Name  string `toml:"name" json:"name"`
	Color string `toml:"color" json:"color"` // mint, blue, purple, amber, rose, emerald
}

// NormalizeSiteGroup validates and trims an optional site group name (max 32 characters).
func NormalizeSiteGroup(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return "", ipc.NewError(ipc.CodeInvalidArgument, "Site group name cannot contain control characters.", "Use a short plain-text group name (up to 32 characters).", false)
		}
	}
	if utf8.RuneCountInString(s) > 32 {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Site group name must be 32 characters or fewer.", "Shorten the group name to 32 characters or fewer.", false)
	}
	return s, nil
}

// NormalizeSiteTags validates, trims, deduplicates, and normalizes site tag badges.
func NormalizeSiteTags(tags []SiteTag) ([]SiteTag, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	if len(tags) > 8 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "A site can have at most 8 tags.", "Keep 8 or fewer tags per site.", false)
	}
	seen := make(map[string]bool, len(tags))
	out := make([]SiteTag, 0, len(tags))
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		for _, r := range name {
			if r < 32 || r == 127 {
				return nil, ipc.NewError(ipc.CodeInvalidArgument, "Tag name cannot contain control characters.", "Use plain text up to 24 characters.", false)
			}
		}
		if utf8.RuneCountInString(name) > 24 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Tag %q exceeds 24 characters.", name), "Shorten each tag to 24 characters or fewer.", false)
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		color := strings.ToLower(strings.TrimSpace(t.Color))
		if color == "" {
			color = "mint"
		} else if !AllowedTagColors[color] {
			return nil, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Unknown tag color %q for tag %q.", t.Color, name),
				"Valid tag colors: mint, blue, purple, amber, rose, emerald.",
				false,
			)
		}
		out = append(out, SiteTag{Name: name, Color: color})
	}
	return out, nil
}

// MountRecord tracks a mounted local plugin or theme directory linked via NTFS junction.
type MountRecord struct {
	Name       string `toml:"name" json:"name"`
	Type       string `toml:"type" json:"type"` // "plugin" or "theme"
	SourceDir  string `toml:"source_dir" json:"source_dir"`
	TargetPath string `toml:"target_path" json:"target_path"`
	CreatedAt  string `toml:"created_at" json:"created_at"`
}

// SiteManifest is persisted at <SLPRESS_HOME>\sites\<slug>\sleek.site.toml.
type SiteManifest struct {
	Slug              string        `toml:"slug" json:"slug"`
	Port              int           `toml:"port" json:"port"`
	Domain            string        `toml:"domain" json:"domain"`
	HTTPSEnabled      bool          `toml:"https_enabled" json:"https_enabled"`
	HTTPSPort         int           `toml:"https_port,omitempty" json:"https_port,omitempty"`
	PHPVersion        string        `toml:"php_version" json:"php_version"`
	DBMode            string        `toml:"db_mode" json:"db_mode"`
	DBVersion         string        `toml:"db_version" json:"db_version"`
	DBName            string        `toml:"db_name,omitempty" json:"db_name,omitempty"`
	DBUser            string        `toml:"db_user,omitempty" json:"db_user,omitempty"`
	DBROUser          string        `toml:"db_ro_user,omitempty" json:"db_ro_user,omitempty"`
	WPVersion         string        `toml:"wp_version,omitempty" json:"wp_version,omitempty"`
	AdminUser         string        `toml:"admin_user,omitempty" json:"admin_user,omitempty"`
	Protected         bool          `toml:"protected" json:"protected"`
	AllowAISecrets    bool          `toml:"allow_ai_secrets" json:"allow_ai_secrets"`
	XdebugEnabled     bool          `toml:"xdebug_enabled" json:"xdebug_enabled"`
	ImagickEnabled    bool          `toml:"imagick_enabled" json:"imagick_enabled"`
	Group             string        `toml:"group,omitempty" json:"group,omitempty"`
	Tags              []SiteTag     `toml:"tags,omitempty" json:"tags,omitempty"`
	MemoryLimit       string        `toml:"memory_limit" json:"memory_limit"`
	MaxExecutionTime  int           `toml:"max_execution_time" json:"max_execution_time"`
	UploadMaxFilesize string        `toml:"upload_max_filesize" json:"upload_max_filesize"`
	PostMaxSize       string        `toml:"post_max_size,omitempty" json:"post_max_size,omitempty"`
	MaxInputVars      int           `toml:"max_input_vars,omitempty" json:"max_input_vars,omitempty"`
	Workers           int           `toml:"workers" json:"workers"`
	IdleStopMinutes   int           `toml:"idle_stop_minutes,omitempty" json:"idle_stop_minutes"`
	Mounts            []MountRecord `toml:"mounts,omitempty" json:"mounts,omitempty"`
	CreatedAt         string        `toml:"created_at" json:"created_at"`
	UpdatedAt         string        `toml:"updated_at" json:"updated_at"`
}

// SitePaths holds all paths belonging to a single site strictly inside <SLPRESS_HOME>\sites\<slug>.
type SitePaths struct {
	Root         string
	ManifestFile string
	SecretsFile  string
	LockFile     string
	PublicDir    string
	LogsDir      string
	PHPErrorLog   string
	PHPIniFile    string
	XdebugIniFile string
	SnapshotsDir  string
	HostKeyFile      string
	LoginTokFile     string
	PreviewStateFile string
}

// SitePathsFor returns the standard paths for a site slug under p.SitesDir.
func (p Paths) SitePathsFor(slug string) SitePaths {
	root := filepath.Join(p.SitesDir, slug)
	logsDir := filepath.Join(root, "logs")
	return SitePaths{
		Root:         root,
		ManifestFile: filepath.Join(root, "sleek.site.toml"),
		SecretsFile:  filepath.Join(root, ".secrets.dpapi"),
		LockFile:     filepath.Join(root, ".sleek.lock"),
		PublicDir:    filepath.Join(root, "public"),
		LogsDir:      logsDir,
		PHPErrorLog:   filepath.Join(logsDir, "php-error.log"),
		PHPIniFile:    filepath.Join(root, "php.ini"),
		XdebugIniFile: filepath.Join(root, "xdebug.ini"),
		SnapshotsDir:  filepath.Join(root, "snapshots"),
		HostKeyFile:      filepath.Join(p.TokensDir, slug+".key"),
		LoginTokFile:     filepath.Join(p.TokensDir, slug+"-login.json"),
		PreviewStateFile: filepath.Join(p.TokensDir, slug+"-preview.json"),
	}
}

// EnsureSiteDirs creates a site's standard directory layout.
func (sp SitePaths) EnsureDirs() error {
	for _, d := range []string{sp.Root, sp.PublicDir, sp.LogsDir, sp.SnapshotsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create site dir %s: %w", d, err)
		}
	}
	return nil
}

// DefaultSiteURL returns the effective URL for a site manifest.
func (m SiteManifest) URL() string {
	if m.HTTPSEnabled && m.Domain != "" {
		if m.HTTPSPort > 0 && m.HTTPSPort != 443 {
			return fmt.Sprintf("https://%s:%d", m.Domain, m.HTTPSPort)
		}
		return "https://" + m.Domain
	}
	return fmt.Sprintf("http://127.0.0.1:%d", m.Port)
}

// parsePHPByteSizeMiB parses a positive integer followed by M or G (case-insensitive)
// and returns the normalized uppercase string (e.g. "256M", "2G") and its value in MiB.
func parsePHPByteSizeMiB(raw string) (normalized string, mib int, ok bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) < 2 {
		return "", 0, false
	}
	unit := s[len(s)-1]
	if unit != 'M' && unit != 'G' {
		return "", 0, false
	}
	numStr := s[:len(s)-1]
	if len(numStr) == 0 || len(numStr) > 6 || numStr[0] == '0' {
		return "", 0, false
	}
	for i := 0; i < len(numStr); i++ {
		if numStr[i] < '0' || numStr[i] > '9' {
			return "", 0, false
		}
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	if unit == 'G' {
		return s, n * 1024, true
	}
	return s, n, true
}

// ValidatePHPMemoryLimit validates memory_limit strictly in [32M, 8G] (32-8192 MiB).
func ValidatePHPMemoryLimit(raw string) (string, error) {
	norm, mib, ok := parsePHPByteSizeMiB(raw)
	if !ok || mib < 32 || mib > 8*1024 {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid memory_limit %q (expected 32M-8G, e.g. 256M, 512M, 1G, 2G).", raw),
			"Use a value between 32M and 8G such as 256M, 512M, 1G, or 2G.",
			false,
		)
	}
	return norm, nil
}

// ValidatePHPUploadSize validates upload_max_filesize or post_max_size strictly in [1M, 4G] (1-4096 MiB).
func ValidatePHPUploadSize(raw, fieldName string) (string, error) {
	norm, mib, ok := parsePHPByteSizeMiB(raw)
	if !ok || mib < 1 || mib > 4*1024 {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid %s %q (expected 1M-4G, e.g. 64M, 128M, 512M, 1G).", fieldName, raw),
			"Use a value between 1M and 4G such as 64M, 128M, 256M, or 1G.",
			false,
		)
	}
	return norm, nil
}

// ValidatePHPMaxExecutionTime validates max_execution_time strictly in [5, 3600] seconds.
func ValidatePHPMaxExecutionTime(v int) error {
	if v < 5 || v > 3600 {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid max_execution_time %d (expected 5-3600 seconds).", v),
			"Use a preset like 60, 120, or 300.",
			false,
		)
	}
	return nil
}

// ValidatePHPMaxInputVars validates max_input_vars strictly in [500, 100000].
func ValidatePHPMaxInputVars(v int) error {
	if v < 500 || v > 100000 {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid max_input_vars %d (expected 500-100000).", v),
			"Use a preset like 1000, 3000, 5000, or 10000.",
			false,
		)
	}
	return nil
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateSiteManifest re-validates persisted sleek.site.toml fields to prevent php.ini injection
// or out-of-range directives from tampered manifests.
func ValidateSiteManifest(m *SiteManifest) error {
	for name, val := range map[string]string{
		"slug":                m.Slug,
		"domain":              m.Domain,
		"php_version":         m.PHPVersion,
		"db_mode":             m.DBMode,
		"db_version":          m.DBVersion,
		"memory_limit":        m.MemoryLimit,
		"upload_max_filesize": m.UploadMaxFilesize,
		"post_max_size":       m.PostMaxSize,
		"group":               m.Group,
	} {
		if containsControlChars(val) {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Site manifest field %q contains forbidden control characters or newlines.", name),
				"Repair sleek.site.toml by removing control characters or newlines from site settings.",
				false,
			)
		}
	}
	if strings.TrimSpace(m.MemoryLimit) == "" {
		m.MemoryLimit = "256M"
	} else {
		norm, err := ValidatePHPMemoryLimit(m.MemoryLimit)
		if err != nil {
			return err
		}
		m.MemoryLimit = norm
	}
	if strings.TrimSpace(m.UploadMaxFilesize) == "" {
		m.UploadMaxFilesize = "128M"
	} else {
		norm, err := ValidatePHPUploadSize(m.UploadMaxFilesize, "upload_max_filesize")
		if err != nil {
			return err
		}
		m.UploadMaxFilesize = norm
	}
	if strings.TrimSpace(m.PostMaxSize) == "" {
		m.PostMaxSize = m.UploadMaxFilesize
	} else {
		norm, err := ValidatePHPUploadSize(m.PostMaxSize, "post_max_size")
		if err != nil {
			return err
		}
		m.PostMaxSize = norm
	}
	if m.MaxExecutionTime == 0 {
		m.MaxExecutionTime = 120
	} else if err := ValidatePHPMaxExecutionTime(m.MaxExecutionTime); err != nil {
		return err
	}
	if m.MaxInputVars == 0 {
		m.MaxInputVars = 3000
	} else if err := ValidatePHPMaxInputVars(m.MaxInputVars); err != nil {
		return err
	}
	return nil
}

// LoadSiteManifest loads <site>\sleek.site.toml, fills sensible defaults, and re-validates fields.
func LoadSiteManifest(path string) (SiteManifest, error) {
	m := SiteManifest{
		PHPVersion:        "8.4",
		DBMode:            "mariadb",
		DBVersion:         "11.4",
		MemoryLimit:       "256M",
		MaxExecutionTime:  120,
		UploadMaxFilesize: "128M",
		PostMaxSize:       "128M",
		MaxInputVars:      3000,
		Workers:           2,
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if _, err := toml.Decode(string(data), &m); err != nil {
		return m, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := ValidateSiteManifest(&m); err != nil {
		return m, err
	}
	return m, nil
}

// SaveSiteManifest atomically writes <site>\sleek.site.toml.
func SaveSiteManifest(path string, m SiteManifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# SleekLocal site manifest\n")
	if err := toml.NewEncoder(&buf).Encode(m); err != nil {
		return fmt.Errorf("encode sleek.site.toml: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
