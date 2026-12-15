//go:build windows

package sites

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"golang.org/x/crypto/bcrypt"
)

const (
	DefaultPreviewTTL = 2 * time.Hour
	MaxPreviewTTL     = 24 * time.Hour
)

var reTryCloudflareURL = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// PreviewStateFileData is written to <SLPRESS_HOME>\services\tokens\<slug>-preview.json
// strictly outside public/ and HMAC-verified by sleek-preview-proxy.php.
type PreviewStateFileData struct {
	Slug       string `json:"slug"`
	PreviewURL string `json:"preview_url"`
	ExpiresAt  int64  `json:"expires_at"`
	HMAC       string `json:"hmac"`
}

// PreviewCredentials holds freshly generated HTTP Basic Auth credentials for a preview listener.
type PreviewCredentials struct {
	Username   string
	Password   string
	BcryptHash string
}

// CustomerDataReport indicates whether a site appears to hold real customer/order data.
type CustomerDataReport struct {
	HasCustomerData bool   `json:"has_customer_data"`
	NonAdminUsers   int    `json:"non_admin_users"`
	OrderCount      int    `json:"order_count"`
	Summary         string `json:"summary,omitempty"`
}

// GeneratePreviewCredentials creates random Basic Auth credentials and a bcrypt hash for Caddy.
func GeneratePreviewCredentials() (PreviewCredentials, error) {
	uRaw := make([]byte, 4)
	pRaw := make([]byte, 12)
	if _, err := rand.Read(uRaw); err != nil {
		return PreviewCredentials{}, err
	}
	if _, err := rand.Read(pRaw); err != nil {
		return PreviewCredentials{}, err
	}
	user := "preview-" + hex.EncodeToString(uRaw)
	pass := hex.EncodeToString(pRaw)
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return PreviewCredentials{}, fmt.Errorf("hash preview basic auth password: %w", err)
	}
	return PreviewCredentials{
		Username:   user,
		Password:   pass,
		BcryptHash: string(hash),
	}, nil
}

// CreatePreviewStateFile writes the HMAC-signed host-side preview state file strictly outside public/.
func CreatePreviewStateFile(sp config.SitePaths, slug, previewURL string, expiresAt time.Time) error {
	hostKey, err := EnsureHostKey(sp)
	if err != nil {
		return err
	}
	cleanURL := strings.TrimRight(strings.TrimSpace(previewURL), "/")
	expUnix := expiresAt.UTC().Unix()
	payload := fmt.Sprintf("%s|%s|%d", slug, cleanURL, expUnix)
	mac := hmac.New(sha256.New, []byte(hostKey))
	mac.Write([]byte(payload))
	rec := PreviewStateFileData{
		Slug:       slug,
		PreviewURL: cleanURL,
		ExpiresAt:  expUnix,
		HMAC:       hex.EncodeToString(mac.Sum(nil)),
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp := sp.PreviewStateFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, sp.PreviewStateFile); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// RemovePreviewStateFile deletes the host-side preview state file cleanly.
func RemovePreviewStateFile(sp config.SitePaths) {
	_ = os.Remove(sp.PreviewStateFile)
}

// AllocatePreviewPort finds an unused loopback port for the isolated Caddy preview listener.
func AllocatePreviewPort(used map[int]bool) (int, error) {
	for port := 19500; port <= 19999; port++ {
		if used[port] {
			continue
		}
		if supervisor.IsLocalPortFree(port) {
			return port, nil
		}
	}
	return 0, ipc.NewError(
		ipc.CodePortInUse,
		"No free local port available in preview listener range 19500-19999.",
		"Stop unused preview tunnels or local services and retry.",
		false,
	)
}

// EnsureCloudflared installs the pinned official cloudflared binary on demand via signed runtimes.json.
// Zero bytes exist on disk until `slpress share <slug> start` is first invoked.
func EnsureCloudflared(ctx context.Context, paths config.Paths) (runtimes.InstallResult, error) {
	rtManifest, _, _, _, err := runtimes.LoadEffectiveManifest(paths, sleeklocal.EmbeddedRuntimesJSON, sleeklocal.EmbeddedRuntimesSig, runtimes.TrustedPublicKeys)
	if err != nil {
		return runtimes.InstallResult{}, err
	}
	entry, ok := rtManifest.FindByID("cloudflared")
	if !ok {
		return runtimes.InstallResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			"cloudflared runtime entry missing from runtimes.json.",
			"Run `slpress runtimes update` to refresh runtimes.json.",
			false,
		)
	}
	mgr := runtimes.NewManager(paths, rtManifest, nil)
	return mgr.EnsureInstalled(ctx, entry)
}

// DetectCustomerData inspects the site's database (read-only) for non-admin customer accounts
// or WooCommerce orders so sharing a site with customer data triggers explicit human confirmation.
func DetectCustomerData(
	ctx context.Context,
	paths config.Paths,
	mariadbMgr *supervisor.MariaDBManager,
	manifest config.SiteManifest,
	sp config.SitePaths,
) CustomerDataReport {
	srcCfg := parseSourceWPConfig(filepath.Join(sp.PublicDir, "wp-config.php"))
	p := sanitizeTablePrefix(srcCfg.TablePrefix)
	var rep CustomerDataReport

	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mPort, _, _, err := mariadbMgr.EnsureRunning(ctx, manifest.DBVersion)
		if err != nil {
			return rep
		}
		if _, err := LoadSiteDBSecrets(sp.SecretsFile); err != nil {
			return rep
		}
		q := func(sql string) int {
			res, qErr := QueryMariaDBReadOnly(ctx, paths, manifest, sp, mPort, sql, 5)
			if qErr != nil || len(res.Rows) == 0 {
				return 0
			}
			val := fmt.Sprint(res.Rows[0]["cnt"])
			var n int
			_, _ = fmt.Sscanf(strings.TrimSpace(val), "%d", &n)
			return n
		}
		rep.NonAdminUsers = q(fmt.Sprintf(
			"SELECT COUNT(*) AS cnt FROM `%susers` WHERE ID NOT IN (SELECT user_id FROM `%susermeta` WHERE meta_key = '%scapabilities' AND meta_value LIKE '%%administrator%%')",
			p, p, p,
		))
		rep.OrderCount += q(fmt.Sprintf(
			"SELECT COUNT(*) AS cnt FROM `%sposts` WHERE post_type IN ('shop_order','shop_order_refund','shop_subscription')",
			p,
		))
		rep.OrderCount += q(fmt.Sprintf("SELECT COUNT(*) AS cnt FROM `%swc_orders`", p))
	} else {
		// Best-effort lightweight check via WP-CLI for SQLite sites.
		if uRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"user", "list", "--role__not_in=administrator", "--format=count"}, DefaultWPCLIOutputLimit); err == nil && uRes.ExitCode == 0 {
			_, _ = fmt.Sscanf(strings.TrimSpace(uRes.Stdout), "%d", &rep.NonAdminUsers)
		}
		if oRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"post", "list", "--post_type=shop_order", "--format=count"}, DefaultWPCLIOutputLimit); err == nil && oRes.ExitCode == 0 {
			_, _ = fmt.Sscanf(strings.TrimSpace(oRes.Stdout), "%d", &rep.OrderCount)
		}
	}

	if rep.NonAdminUsers > 0 || rep.OrderCount > 0 {
		rep.HasCustomerData = true
		rep.Summary = fmt.Sprintf(
			"Site %q appears to contain customer/order data (%d non-admin user(s), %d order record(s)).",
			manifest.Slug, rep.NonAdminUsers, rep.OrderCount,
		)
	}
	return rep
}

// CloudflaredSession manages a running cloudflared quick-tunnel process inside slpressd's Job Object.
type CloudflaredSession struct {
	Slug        string
	PreviewPort int
	PublicURL   string
	LogPath     string
	Proc        *supervisor.ManagedProcess
	LogFile     *os.File
	ExpiresAt   time.Time
	AuthEnabled bool
	AuthUser    string
	StopTimer   *time.Timer
}

// StartCloudflaredTunnel launches cloudflared inside slpressd's Windows Job Object, redirecting all logs
// strictly inside <SLPRESS_HOME>\logs\ (never touching %USERPROFILE%\.cloudflared), and parses the
// temporary `https://<random>.trycloudflare.com` URL.
func StartCloudflaredTunnel(
	ctx context.Context,
	paths config.Paths,
	job *supervisor.Job,
	cloudflaredBin string,
	slug string,
	previewPort int,
) (*supervisor.ManagedProcess, *os.File, string, string, error) {
	if err := os.MkdirAll(paths.LogsDir, 0o700); err != nil {
		return nil, nil, "", "", err
	}
	logPath := filepath.Join(paths.LogsDir, fmt.Sprintf("cloudflared-%s.log", slug))
	_ = os.Remove(logPath)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("open cloudflared log: %w", err)
	}

	// Redirect HOME/USERPROFILE/TMP inside SLPRESS_HOME so cloudflared NEVER creates %USERPROFILE%\.cloudflared.
	cfTmpHome := filepath.Join(paths.TmpDir, "cloudflared-home")
	_ = os.MkdirAll(cfTmpHome, 0o700)
	env := supervisor.MergeEnv(os.Environ(), map[string]string{
		"HOME":              cfTmpHome,
		"USERPROFILE":       cfTmpHome,
		"TUNNEL_ORIGIN_CERT": "",
		"TEMP":              paths.TmpDir,
		"TMP":               paths.TmpDir,
	})

	proc, err := job.StartProcess(supervisor.ProcessSpec{
		ExePath: cloudflaredBin,
		Args: []string{
			"tunnel",
			"--no-autoupdate",
			"--url", fmt.Sprintf("http://127.0.0.1:%d", previewPort),
		},
		Dir:    paths.LogsDir,
		Env:    env,
		Stdout: logFile,
		Stderr: logFile,
	})
	if err != nil {
		_ = logFile.Close()
		return nil, nil, "", logPath, fmt.Errorf("start cloudflared: %w", err)
	}

	// Poll log file for trycloudflare.com URL (up to 25s).
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = proc.Terminate()
			_ = logFile.Close()
			return nil, nil, "", logPath, ctx.Err()
		}
		if u := scanTryCloudflareURL(logPath); u != "" {
			return proc, logFile, u, logPath, nil
		}
		if !proc.Running() {
			raw, _ := os.ReadFile(logPath)
			_ = logFile.Close()
			return nil, nil, "", logPath, ipc.NewError(
				ipc.CodeOffline,
				fmt.Sprintf("cloudflared exited before opening preview tunnel: %s", truncatePreviewErr(string(raw))),
				"Check internet connectivity or inspect "+logPath,
				true,
			)
		}
		time.Sleep(250 * time.Millisecond)
	}

	_ = proc.Terminate()
	_ = logFile.Close()
	raw, _ := os.ReadFile(logPath)
	return nil, nil, "", logPath, ipc.NewError(
		ipc.CodeTimeout,
		fmt.Sprintf("Timed out waiting for cloudflared quick tunnel URL (%s).", truncatePreviewErr(string(raw))),
		"Verify outbound HTTPS/QUIC connectivity to Cloudflare edge and retry `slpress share`.",
		true,
	)
}

func scanTryCloudflareURL(logPath string) string {
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if m := reTryCloudflareURL.FindString(line); m != "" {
			return m
		}
	}
	return ""
}

func truncatePreviewErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 320 {
		s = s[len(s)-320:]
	}
	return s
}
