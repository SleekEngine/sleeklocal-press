//go:build windows

package sites

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

const (
	SitePortMin = 18000
	SitePortMax = 18999

	SQLiteSandboxNotice = "Quick Sandbox Mode (best for core WP & simple plugins; some WooCommerce/page-builder SQL queries may require MariaDB)."
)

// AllocateSitePort finds the lowest unused port in 18000-18999 that is neither reserved by another site
// nor currently bound on 127.0.0.1.
func AllocateSitePort(usedPorts map[int]bool) (int, error) {
	for port := SitePortMin; port <= SitePortMax; port++ {
		if usedPorts[port] {
			continue
		}
		if supervisor.IsLocalPortFree(port) {
			return port, nil
		}
	}
	return 0, ipc.NewError(
		ipc.CodePortInUse,
		fmt.Sprintf("No free site port available in range %d-%d.", SitePortMin, SitePortMax),
		"Stop unused services or delete old sites to free a port in 18000-18999.",
		false,
	)
}

// CreateOptions specifies inputs to CreateSiteFilesAndDB.
type CreateOptions struct {
	Slug         string
	DBMode       string // "mariadb" (default) or "sqlite"
	PHPVersion   string // default from global config ("8.4")
	HTTPS        bool
	Domain       string // optional pre-resolved domain (e.g. "<slug>.test") when HTTPS is enabled
	HTTPSPort    int    // optional pre-resolved HTTPS port (443 or 8443)
	Title        string
	AdminUser    string
	AdminPass    string
	AdminEmail   string
	Group        string
	FixedPort    int
	UsedPorts    map[int]bool
	OnProgress   func(stage string, progress int)
}

// ValidateAdminCredentials validates optional WP admin_user and admin_email up front
// before extracting WordPress files (<50ms fast fail).
func ValidateAdminCredentials(adminUser, adminEmail string) error {
	user := strings.TrimSpace(adminUser)
	if user != "" {
		for _, r := range user {
			if r < 0x20 || r == 0x7f {
				return ipc.NewError(
					ipc.CodeInvalidArgument,
					"Admin username cannot contain control characters.",
					"Provide a plain-text WordPress admin username (up to 60 characters).",
					false,
				)
			}
		}
		if len(user) > 60 {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Admin username %q exceeds WordPress's 60-character limit.", user),
				"Use an admin username of 60 characters or fewer.",
				false,
			)
		}
	}

	email := strings.TrimSpace(adminEmail)
	if email != "" {
		for _, r := range email {
			if r < 0x20 || r == 0x7f || r == ' ' {
				return ipc.NewError(
					ipc.CodeInvalidArgument,
					fmt.Sprintf("Invalid --admin-email %q: email addresses cannot contain spaces or control characters.", adminEmail),
					"Pass a valid email address such as admin@example.test.",
					false,
				)
			}
		}
		addr, err := mail.ParseAddress(email)
		if err != nil || addr.Address != email {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Invalid --admin-email %q.", adminEmail),
				"Pass a valid email address such as admin@example.test (must include @ and a domain).",
				false,
			)
		}
		at := strings.LastIndexByte(email, '@')
		if at <= 0 || at >= len(email)-1 {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Invalid --admin-email %q.", adminEmail),
				"Pass a valid email address such as admin@example.test.",
				false,
			)
		}
		domain := email[at+1:]
		dot := strings.LastIndexByte(domain, '.')
		if dot <= 0 || dot >= len(domain)-2 || strings.Contains(domain, "..") || strings.HasPrefix(domain, ".") {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Invalid --admin-email %q: domain %q must include a valid TLD (e.g. .test or .com).", adminEmail, domain),
				"Pass a valid email address such as admin@example.test.",
				false,
			)
		}
	}
	return nil
}

// ProvisionedSite holds the artifacts created by ProvisionSite (before daemon registration/start).
type ProvisionedSite struct {
	Manifest      config.SiteManifest
	SitePaths     config.SitePaths
	AdminUser     string
	AdminPassword string
	AdminEmail    string
	WPCoreCached  bool
	SQLiteNotice  string
	MariaDBCold   bool
	MariaDBMs     int64
}

// ProvisionSite creates a complete WordPress site directory, database (MariaDB RW+RO or SQLite drop-in),
// host-gated GPL-2.0-or-later MU-plugins, wp-config.php, and runs `wp core install`.
// On any error, it rolls back partial files, host keys, and MariaDB DB/users cleanly.
func ProvisionSite(
	ctx context.Context,
	paths config.Paths,
	globalCfg config.GlobalConfig,
	mariadbMgr *supervisor.MariaDBManager,
	opts CreateOptions,
) (ProvisionedSite, error) {
	if err := config.ValidateSlug(opts.Slug); err != nil {
		return ProvisionedSite{}, err
	}
	if err := ValidateAdminCredentials(opts.AdminUser, opts.AdminEmail); err != nil {
		return ProvisionedSite{}, err
	}
	normGroup, err := config.NormalizeSiteGroup(opts.Group)
	if err != nil {
		return ProvisionedSite{}, err
	}

	dbMode := strings.ToLower(strings.TrimSpace(opts.DBMode))
	if dbMode == "" {
		dbMode = globalCfg.DefaultDBMode
		if dbMode == "" {
			dbMode = "mariadb"
		}
	}
	if dbMode != "mariadb" && dbMode != "sqlite" {
		return ProvisionedSite{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported --db mode %q (expected mariadb or sqlite).", dbMode),
			"Use `--db mariadb` (default) or `--db sqlite` (Quick Sandbox Mode).",
			false,
		)
	}

	phpBranch := strings.TrimSpace(opts.PHPVersion)
	if phpBranch == "" {
		phpBranch = globalCfg.DefaultPHP
		if phpBranch == "" {
			phpBranch = "8.4"
		}
	}

	dbBranch := globalCfg.DefaultMariaDB
	if dbBranch == "" {
		dbBranch = "11.4"
	}
	if dbMode == "sqlite" {
		dbBranch = "sqlite"
	}

	sp := paths.SitePathsFor(opts.Slug)
	if _, err := os.Stat(sp.Root); err == nil {
		// If an earlier interrupted create left an empty unregistered folder without sleek.site.toml,
		// reclaim it cleanly instead of blocking the slug permanently.
		if _, mErr := os.Stat(sp.ManifestFile); os.IsNotExist(mErr) {
			if isDirEmptyOrTrivial(sp.Root) {
				_ = SafeRemoveSiteDir(sp.Root)
			}
		}
	}
	if _, err := os.Stat(sp.Root); err == nil {
		return ProvisionedSite{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site directory %s already exists.", sp.Root),
			fmt.Sprintf("Choose another slug, delete it with `slpress delete %s`, or remove the orphaned folder %s.", opts.Slug, sp.Root),
			false,
		)
	}

	// Verify signed runtime manifest (honoring verified disk update if present).
	rtManifest, _, _, _, err := runtimes.LoadEffectiveManifest(
		paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return ProvisionedSite{}, err
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)

	// 1. Ensure requested PHP branch is installed (on-demand download if needed).
	phpEntry, ok := rtManifest.FindByID("php-" + phpBranch)
	if !ok {
		return ProvisionedSite{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported PHP branch %q.", phpBranch),
			"Run `slpress runtimes list` to see supported PHP versions (e.g. 8.4, 8.5, 8.3).",
			false,
		)
	}
	if _, err := rtMgr.EnsureInstalled(ctx, phpEntry); err != nil {
		return ProvisionedSite{}, err
	}

	// 2. Ensure WP-CLI is installed.
	wpCLIEntry, ok := rtManifest.FindByID("wp-cli")
	if !ok {
		return ProvisionedSite{}, ipc.NewError(ipc.CodeRuntimeMissing, "wp-cli missing from runtimes.json.", "Re-run `slpress init`.", false)
	}
	if _, err := rtMgr.EnsureInstalled(ctx, wpCLIEntry); err != nil {
		return ProvisionedSite{}, err
	}

	// 3. Ensure WordPress core zip is available (offline cache reuse first!).
	wpCoreEntry, ok := rtManifest.FindByID("wp-core")
	if !ok {
		return ProvisionedSite{}, ipc.NewError(ipc.CodeRuntimeMissing, "wp-core missing from runtimes.json.", "Re-run `slpress init`.", false)
	}
	wpCoreRes, err := rtMgr.EnsureInstalled(ctx, wpCoreEntry)
	if err != nil {
		return ProvisionedSite{}, err
	}
	wpCoreZip := wpCoreRes.PrimaryBinary
	wpCoreCached := wpCoreRes.Status == "cached"

	// 4. If SQLite mode, ensure official WordPress sqlite-database-integration zip is cached (on-demand).
	var sqliteZipPath string
	if dbMode == "sqlite" {
		sqliteEntry, ok := rtManifest.FindByID("wp-sqlite-integration")
		if !ok {
			return ProvisionedSite{}, ipc.NewError(ipc.CodeRuntimeMissing, "wp-sqlite-integration missing from runtimes.json.", "Update SleekLocal or check runtimes.json.", false)
		}
		sqRes, err := rtMgr.EnsureInstalled(ctx, sqliteEntry)
		if err != nil {
			return ProvisionedSite{}, err
		}
		sqliteZipPath = sqRes.PrimaryBinary
	}

	// 5. Allocate permanent fixed port in 18000-18999 (or use pre-reserved daemon port from daemon port allocator).
	port := opts.FixedPort
	if port <= 0 {
		var pErr error
		port, pErr = AllocateSitePort(opts.UsedPorts)
		if pErr != nil {
			return ProvisionedSite{}, pErr
		}
	}

	// Track cleanup on error so failed creates never leave half-created sites behind.
	var (
		createdDir    bool
		createdDB     bool
		mariaDBPort   int
		mariaDBRootPW string
		mariaDBCold   bool
		mariaDBMs     int64
	)
	rollback := func() {
		if createdDB && mariaDBPort > 0 && mariaDBRootPW != "" {
			_ = DropMariaDBSite(context.Background(), paths, dbBranch, mariaDBPort, mariaDBRootPW, opts.Slug)
		}
		_ = os.Remove(sp.HostKeyFile)
		_ = os.Remove(sp.LoginTokFile)
		if createdDir {
			_ = SafeRemoveSiteDir(sp.Root)
		}
	}

	if err := sp.EnsureDirs(); err != nil {
		return ProvisionedSite{}, err
	}
	createdDir = true

	report := func(stage string, progress int) {
		if opts.OnProgress != nil {
			opts.OnProgress(stage, progress)
		}
	}

	// 6. Provision DB: start MariaDB & create isolated RW+RO users (or prepare SQLite mode).
	report("preparing_database", 22)
	var dbSecrets SiteDBSecrets
	var wpCfgOpts WPConfigOptions
	if dbMode == "mariadb" {
		mPort, cold, ms, err := mariadbMgr.EnsureRunning(ctx, dbBranch)
		if err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
		mariaDBPort = mPort
		mariaDBCold = cold
		mariaDBMs = ms

		rootPW, err := mariadbMgr.RootPassword()
		if err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
		mariaDBRootPW = rootPW

		sec, err := ProvisionMariaDBSite(ctx, paths, dbBranch, mariaDBPort, rootPW, opts.Slug)
		if err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
		createdDB = true
		dbSecrets = sec

		if err := SaveSiteDBSecrets(sp.SecretsFile, dbSecrets); err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
		wpCfgOpts = WPConfigOptions{
			DBMode:     "mariadb",
			DBName:     dbSecrets.DBName,
			DBUser:     dbSecrets.DBUser,
			DBPassword: dbSecrets.DBPassword,
			DBHost:     fmt.Sprintf("127.0.0.1:%d", mariaDBPort),
		}
	} else {
		wpCfgOpts = WPConfigOptions{
			DBMode: "sqlite",
		}
	}

	// 7. Extract cached WordPress core zip into public/ (stripping top-level "wordpress/" folder, Zip-Slip safe).
	report("extracting_wordpress", 32)
	lastExtractPct := 32
	if _, err := runtimes.ExtractZipTrimmedWithProgress(wpCoreZip, sp.PublicDir, "strip_top", func(done, total int) {
		if total <= 0 {
			return
		}
		pct := 32 + (done*32)/total
		if pct > 64 {
			pct = 64
		}
		if pct > lastExtractPct {
			lastExtractPct = pct
			report("extracting_wordpress", pct)
		}
	}); err != nil {
		rollback()
		return ProvisionedSite{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to extract WordPress core into %s: %v", sp.PublicDir, err),
			"Verify free disk space and retry.",
			true,
		)
	}
	if dbMode == "sqlite" {
		if err := InstallSQLiteDropIn(sp.PublicDir, sqliteZipPath); err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
	}

	// 8. Generate wp-config.php (WP_DEBUG=true, WP_DEBUG_LOG=true, WP_DEBUG_DISPLAY=false, fresh 64-char salts).
	report("configuring_wordpress", 68)
	if err := WriteWPConfig(sp.PublicDir, wpCfgOpts); err != nil {
		rollback()
		return ProvisionedSite{}, err
	}

	// 9. Install host-gated GPL-2.0-or-later MU-plugins + host key outside public/.
	if err := InstallMUPlugins(sp); err != nil {
		rollback()
		return ProvisionedSite{}, err
	}

	// 10. Build manifest and write php.ini before running `wp core install`.
	adminUser := strings.TrimSpace(opts.AdminUser)
	if adminUser == "" {
		adminUser = "admin"
	}
	adminPass := opts.AdminPass
	if adminPass == "" {
		adminPass, err = randomHex(10)
		if err != nil {
			rollback()
			return ProvisionedSite{}, err
		}
	}
	adminEmail := strings.TrimSpace(opts.AdminEmail)
	if adminEmail == "" {
		adminEmail = fmt.Sprintf("admin@%s.test", opts.Slug)
	}
	siteTitle := strings.TrimSpace(opts.Title)
	if siteTitle == "" {
		siteTitle = opts.Slug
	}

	workers := globalCfg.PHPWorkersPerSite
	if workers <= 0 {
		workers = 2
	}
	now := time.Now().UTC().Format(time.RFC3339)
	manifestDomain := ""
	manifestHTTPS := false
	manifestHTTPSPort := 0
	if opts.HTTPS && strings.TrimSpace(opts.Domain) != "" {
		manifestDomain = strings.TrimSpace(opts.Domain)
		manifestHTTPS = true
		manifestHTTPSPort = opts.HTTPSPort
		if manifestHTTPSPort <= 0 {
			manifestHTTPSPort = 443
		}
	}
	manifest := config.SiteManifest{
		Slug:              opts.Slug,
		Port:              port,
		Domain:            manifestDomain,
		HTTPSEnabled:      manifestHTTPS,
		HTTPSPort:         manifestHTTPSPort,
		PHPVersion:        phpBranch,
		DBMode:            dbMode,
		DBVersion:         dbBranch,
		DBName:            dbSecrets.DBName,
		DBUser:            dbSecrets.DBUser,
		DBROUser:          dbSecrets.DBROUser,
		WPVersion:         wpCoreEntry.Version,
		AdminUser:         adminUser,
		Protected:         false,
		Group:             normGroup,
		MemoryLimit:       "256M",
		MaxExecutionTime:  120,
		UploadMaxFilesize: "128M",
		Workers:           workers,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if _, err := supervisor.GeneratePHPIni(paths, manifest, sp); err != nil {
		rollback()
		return ProvisionedSite{}, err
	}

	// 11. Complete WordPress installation via WP-CLI using site's exact php.exe (C:-clean env).
	report("installing_wordpress", 74)
	siteURL := manifest.URL()
	wpRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{
		"core", "install",
		"--url=" + siteURL,
		"--title=" + siteTitle,
		"--admin_user=" + adminUser,
		"--admin_password=" + adminPass,
		"--admin_email=" + adminEmail,
		"--skip-email",
	}, DefaultWPCLIOutputLimit)
	if err != nil {
		rollback()
		return ProvisionedSite{}, err
	}
	if wpRes.ExitCode != 0 {
		rollback()
		return ProvisionedSite{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("WordPress core install failed (exit %d): %s %s", wpRes.ExitCode, strings.TrimSpace(wpRes.Stdout), strings.TrimSpace(wpRes.Stderr)),
			"Inspect site logs and retry `slpress create`.",
			true,
		)
	}

	// Set pretty permalinks off or leave default, and save sleek.site.toml.
	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		rollback()
		return ProvisionedSite{}, err
	}

	notice := ""
	if dbMode == "sqlite" {
		notice = SQLiteSandboxNotice
	}

	return ProvisionedSite{
		Manifest:      manifest,
		SitePaths:     sp,
		AdminUser:     adminUser,
		AdminPassword: adminPass,
		AdminEmail:    adminEmail,
		WPCoreCached:  wpCoreCached,
		SQLiteNotice:  notice,
		MariaDBCold:   mariaDBCold,
		MariaDBMs:     mariaDBMs,
	}, nil
}

// isDirEmptyOrTrivial reports whether dir contains no files (only empty subdirectories such as
// logs/public/snapshots created by sp.EnsureDirs right before an interrupted create).
func isDirEmptyOrTrivial(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			return false
		}
		if !isDirEmptyOrTrivial(dir + string(os.PathSeparator) + ent.Name()) {
			return false
		}
	}
	return true
}
