//go:build windows

package sites

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// AdminerSession describes a localhost-only on-demand Adminer database viewer session.
type AdminerSession struct {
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

type adminerTokenFile struct {
	TokenHash     string `json:"token_hash"`
	CookieSecret  string `json:"cookie_secret"`
	ExpiresAt     int64  `json:"expires_at"`
	DBMode        string `json:"db_mode"`
	Server        string `json:"server"`
	DBUser        string `json:"db_user"`
	DBPassword    string `json:"db_password"`
	DBName        string `json:"db_name"`
	SQLitePath    string `json:"sqlite_path,omitempty"`
}

// PrepareAdminerSession creates an isolated localhost-only Adminer wrapper strictly OUTSIDE <site>\public\
// at <SLPRESS_HOME>\services\adminer\<slug>\index.php, backed by a 60s single-use token, connecting ONLY as the
// site's own DB user (`sleek_<slug>`, NEVER `root`) or the site's SQLite file with arbitrary server connect disabled.
func PrepareAdminerSession(
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	mariadbPort int,
) (AdminerSession, map[string]string, error) {
	adminerPHP := filepath.Join(paths.AdminerDir, "adminer.php")
	if _, err := os.Stat(adminerPHP); err != nil {
		return AdminerSession{}, nil, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("Pinned Adminer runtime not found at %s.", adminerPHP),
			"Run `slpress init` to install default runtimes.",
			false,
		)
	}

	hostKey, err := EnsureHostKey(sp)
	if err != nil {
		return AdminerSession{}, nil, err
	}

	rawTok := make([]byte, 24)
	if _, err := rand.Read(rawTok); err != nil {
		return AdminerSession{}, nil, err
	}
	token := hex.EncodeToString(rawTok)

	cookieBuf := make([]byte, 24)
	if _, err := rand.Read(cookieBuf); err != nil {
		return AdminerSession{}, nil, err
	}
	cookieSecret := hex.EncodeToString(cookieBuf)

	mac := hmac.New(sha256.New, []byte(hostKey))
	mac.Write([]byte(token))
	tokenHash := hex.EncodeToString(mac.Sum(nil))

	expiresAt := time.Now().UTC().Add(60 * time.Second)
	tokRec := adminerTokenFile{
		TokenHash:    tokenHash,
		CookieSecret: cookieSecret,
		ExpiresAt:    expiresAt.Unix(),
		DBMode:       manifest.DBMode,
	}

	if strings.EqualFold(manifest.DBMode, "sqlite") {
		tokRec.Server = ""
		tokRec.DBUser = "sqlite"
		tokRec.DBName = filepath.ToSlash(filepath.Join(sp.PublicDir, "wp-content", "database", ".ht.sqlite"))
		tokRec.SQLitePath = tokRec.DBName
	} else {
		sec, err := LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			return AdminerSession{}, nil, fmt.Errorf("load site DB credentials for Adminer: %w", err)
		}
		if strings.EqualFold(sec.DBUser, "root") {
			return AdminerSession{}, nil, ipc.NewError(ipc.CodeInternalError, "Refusing to open Adminer as MariaDB root user.", "Site must use its isolated sleek_<slug> DB user.", false)
		}
		tokRec.Server = fmt.Sprintf("127.0.0.1:%d", mariadbPort)
		tokRec.DBUser = sec.DBUser
		tokRec.DBPassword = sec.DBPassword
		tokRec.DBName = sec.DBName
	}

	port, err := supervisor.PickFreeLocalPort()
	if err != nil {
		return AdminerSession{}, nil, fmt.Errorf("pick localhost port for Adminer: %w", err)
	}

	wrapperDir := filepath.Join(paths.AdminerServiceDir, manifest.Slug)
	if err := os.MkdirAll(wrapperDir, 0o700); err != nil {
		return AdminerSession{}, nil, err
	}

	tokFile := filepath.Join(paths.TokensDir, manifest.Slug+"-adminer.json")
	tokBytes, err := json.Marshal(tokRec)
	if err != nil {
		return AdminerSession{}, nil, err
	}
	if err := os.WriteFile(tokFile, tokBytes, 0o600); err != nil {
		return AdminerSession{}, nil, err
	}

	// Write minimal Adminer wrapper strictly inside <SLPRESS_HOME>\services\adminer\<slug>\index.php (NEVER in public/).
	if err := os.WriteFile(filepath.Join(wrapperDir, "index.php"), []byte(sleekAdminerWrapperPHP), 0o600); err != nil {
		return AdminerSession{}, nil, err
	}

	fcgiEnv := map[string]string{
		"SLEEK_LOCAL_ONLY":         "1",
		"SLEEK_SITE_SLUG":          manifest.Slug,
		"SLEEK_HOST_KEY":      sp.HostKeyFile,
		"SLEEK_ADMINER_TOKEN_FILE": tokFile,
		"SLEEK_ADMINER_PHP":        adminerPHP,
	}

	sessionURL := fmt.Sprintf("http://127.0.0.1:%d/?sleek_adminer_token=%s", port, token)
	return AdminerSession{
		Slug:       manifest.Slug,
		URL:        sessionURL,
		Port:       port,
		WrapperDir: wrapperDir,
		AdminerPHP: adminerPHP,
		DBMode:     manifest.DBMode,
		DBUser:     tokRec.DBUser,
		DBName:     tokRec.DBName,
		ExpiresAt:  expiresAt.Format(time.RFC3339),
	}, fcgiEnv, nil
}

const sleekAdminerWrapperPHP = `<?php
/**
 * SleekLocal Local-Only Adminer Wrapper (strictly outside site public/).
 * - Enforces one-time 60s token -> HttpOnly localhost session cookie
 * - Authenticates strictly as the site's own DB user (NEVER root) or site SQLite file
 * - Disables connecting to arbitrary servers (SSRF defense)
 */

if ( ( $_SERVER['SLEEK_LOCAL_ONLY'] ?? '' ) !== '1' ) {
	http_response_code( 403 );
	exit( 'Forbidden: SleekLocal localhost only.' );
}

$key_file   = (string) ( $_SERVER['SLEEK_HOST_KEY'] ?? '' );
$tok_file   = (string) ( $_SERVER['SLEEK_ADMINER_TOKEN_FILE'] ?? '' );
$adminer_ph = (string) ( $_SERVER['SLEEK_ADMINER_PHP'] ?? '' );

if ( ! is_readable( $key_file ) || ! is_readable( $tok_file ) || ! is_readable( $adminer_ph ) ) {
	http_response_code( 403 );
	exit( 'Invalid or expired SleekLocal Adminer session.' );
}

$host_key = trim( (string) file_get_contents( $key_file ) );
$cfg      = json_decode( (string) file_get_contents( $tok_file ), true );
if ( ! is_array( $cfg ) || empty( $cfg['cookie_secret'] ) ) {
	http_response_code( 403 );
	exit( 'Malformed Adminer session.' );
}

$cookie_name = 'sleek_adminer_sess';
$authorized  = false;

if ( isset( $_GET['sleek_adminer_token'] ) && is_string( $_GET['sleek_adminer_token'] ) ) {
	if ( empty( $cfg['token_hash'] ) || time() > (int) ( $cfg['expires_at'] ?? 0 ) ) {
		http_response_code( 403 );
		exit( 'Expired or already-used SleekLocal Adminer token.' );
	}
	$computed = hash_hmac( 'sha256', $_GET['sleek_adminer_token'], $host_key );
	if ( ! hash_equals( (string) $cfg['token_hash'], $computed ) ) {
		http_response_code( 403 );
		exit( 'Unauthorized SleekLocal Adminer token.' );
	}
	// Invalidate the one-time token immediately upon first redemption!
	$cfg['token_hash'] = '';
	@file_put_contents( $tok_file, json_encode( $cfg ), LOCK_EX );

	$sig = hash_hmac( 'sha256', (string) $cfg['cookie_secret'], $host_key );
	setcookie( $cookie_name, $sig, array(
		'expires'  => time() + 3600,
		'path'     => '/',
		'httponly' => true,
		'samesite' => 'Lax',
	) );
	$authorized = true;

	// Redirect to localhost Adminer root without leaking token in URL/Referer.
	header( 'Location: /' );
	exit;
}

if ( isset( $_COOKIE[ $cookie_name ] ) && is_string( $_COOKIE[ $cookie_name ] ) ) {
	$expected = hash_hmac( 'sha256', (string) $cfg['cookie_secret'], $host_key );
	if ( hash_equals( $expected, $_COOKIE[ $cookie_name ] ) ) {
		$authorized = true;
	}
}

if ( ! $authorized ) {
	http_response_code( 403 );
	exit( 'SleekLocal Adminer session required. Run slpress adminer <slug>.' );
}

// Block arbitrary-server connection attempts (both GET and POST).
if ( ( $cfg['db_mode'] ?? '' ) === 'sqlite' ) {
	if ( isset( $_GET['server'] ) && $_GET['server'] !== '' ) {
		http_response_code( 403 );
		exit( 'Arbitrary server connections are disabled in SleekLocal Adminer.' );
	}
	if ( isset( $_POST['auth']['server'] ) && $_POST['auth']['server'] !== '' ) {
		http_response_code( 403 );
		exit( 'Arbitrary server connections are disabled in SleekLocal Adminer.' );
	}
	if ( isset( $_GET['db'] ) && $_GET['db'] !== '' && $_GET['db'] !== (string) $cfg['sqlite_path'] ) {
		http_response_code( 403 );
		exit( 'Access limited to the selected SleekLocal site SQLite database.' );
	}
} else {
	$allowed_server = (string) $cfg['server'];
	if ( isset( $_GET['server'] ) && $_GET['server'] !== '' && $_GET['server'] !== $allowed_server ) {
		http_response_code( 403 );
		exit( 'Arbitrary server connections are disabled in SleekLocal Adminer.' );
	}
	if ( isset( $_POST['auth']['server'] ) && $_POST['auth']['server'] !== $allowed_server ) {
		http_response_code( 403 );
		exit( 'Arbitrary server connections are disabled in SleekLocal Adminer.' );
	}
	if ( isset( $_GET['username'] ) && $_GET['username'] !== '' && $_GET['username'] !== (string) $cfg['db_user'] ) {
		http_response_code( 403 );
		exit( 'Access limited to the site database user.' );
	}
}

$GLOBALS['SLEEK_ADMINER_CFG'] = $cfg;

function adminer_object() {
	$cfg = $GLOBALS['SLEEK_ADMINER_CFG'];
	class SleekLocalAdminer extends \Adminer\Adminer {
		private $cfg;
		public function __construct( $cfg ) {
			$this->cfg = $cfg;
		}
		public function name() {
			return 'SleekLocal DB (' . htmlspecialchars( (string) ( $_SERVER['SLEEK_SITE_SLUG'] ?? '' ), ENT_QUOTES ) . ')';
		}
		public function credentials() {
			if ( ( $this->cfg['db_mode'] ?? '' ) === 'sqlite' ) {
				return array( '', '', '' );
			}
			return array(
				(string) $this->cfg['server'],
				(string) $this->cfg['db_user'],
				(string) $this->cfg['db_password'],
			);
		}
		public function database() {
			return (string) $this->cfg['db_name'];
		}
		public function login( $login, $password ) {
			if ( ( $this->cfg['db_mode'] ?? '' ) === 'sqlite' ) {
				return true;
			}
			return $login === (string) $this->cfg['db_user'];
		}
		public function loginForm() {
			echo '<p>SleekLocal locks Adminer to this site&rsquo;s local database only (arbitrary server connections are disabled).</p>';
			echo '<form method="post">';
			if ( ( $this->cfg['db_mode'] ?? '' ) === 'sqlite' ) {
				echo '<input type="hidden" name="auth[driver]" value="sqlite">';
				echo '<input type="hidden" name="auth[server]" value="">';
				echo '<input type="hidden" name="auth[username]" value="">';
				echo '<input type="hidden" name="auth[password]" value="">';
				echo '<input type="hidden" name="auth[db]" value="' . htmlspecialchars( (string) $this->cfg['sqlite_path'], ENT_QUOTES ) . '">';
			} else {
				echo '<input type="hidden" name="auth[driver]" value="server">';
				echo '<input type="hidden" name="auth[server]" value="' . htmlspecialchars( (string) $this->cfg['server'], ENT_QUOTES ) . '">';
				echo '<input type="hidden" name="auth[username]" value="' . htmlspecialchars( (string) $this->cfg['db_user'], ENT_QUOTES ) . '">';
				echo '<input type="hidden" name="auth[password]" value="">';
				echo '<input type="hidden" name="auth[db]" value="' . htmlspecialchars( (string) $this->cfg['db_name'], ENT_QUOTES ) . '">';
			}
			echo '<p><input type="submit" value="Open Site Database"></p>';
			echo '</form>';
		}
	}
	return new SleekLocalAdminer( $cfg );
}

// Auto-authenticate initial GET session cleanly once Adminer's session cookie exists.
if ( $_SERVER['REQUEST_METHOD'] === 'GET' && ! empty( $_COOKIE['adminer_sid'] ) && empty( $_SESSION['pwds'] ) && empty( $_GET['server'] ) && empty( $_GET['sqlite'] ) ) {
	if ( ( $cfg['db_mode'] ?? '' ) === 'sqlite' ) {
		$_POST['auth'] = array(
			'driver'   => 'sqlite',
			'server'   => '',
			'username' => '',
			'password' => '',
			'db'       => (string) $cfg['sqlite_path'],
		);
	} else {
		$_POST['auth'] = array(
			'driver'   => 'server',
			'server'   => (string) $cfg['server'],
			'username' => (string) $cfg['db_user'],
			'password' => (string) $cfg['db_password'],
			'db'       => (string) $cfg['db_name'],
		);
	}
}

require $adminer_ph;
`
