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
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

// EnsureHostKey creates (or reads) the host-only per-site secret key outside public/
// at <SLPRESS_HOME>\services\tokens\<slug>.key.
func EnsureHostKey(sp config.SitePaths) (string, error) {
	if raw, err := os.ReadFile(sp.HostKeyFile); err == nil {
		key := string(raw)
		if len(key) >= 32 {
			return key, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(sp.HostKeyFile), 0o700); err != nil {
		return "", fmt.Errorf("create tokens dir: %w", err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate host key: %w", err)
	}
	key := hex.EncodeToString(buf)
	if err := os.WriteFile(sp.HostKeyFile, []byte(key), 0o600); err != nil {
		return "", fmt.Errorf("write host key %s: %w", sp.HostKeyFile, err)
	}
	return key, nil
}

// OneTimeLoginToken is stored at <SLPRESS_HOME>\services\tokens\<slug>-login.json (outside public/).
type OneTimeLoginToken struct {
	TokenHash string `json:"token_hash"`
	UserLogin string `json:"user_login"`
	ExpiresAt int64  `json:"expires_at"`
}

// CreateOneTimeLoginToken generates a short-lived single-use auto-login token verified by sleek-autologin.php.
func CreateOneTimeLoginToken(sp config.SitePaths, userLogin string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	hostKey, err := EnsureHostKey(sp)
	if err != nil {
		return "", err
	}
	rawTok := make([]byte, 24)
	if _, err := rand.Read(rawTok); err != nil {
		return "", err
	}
	token := hex.EncodeToString(rawTok)

	mac := hmac.New(sha256.New, []byte(hostKey))
	mac.Write([]byte(token))
	tokenHash := hex.EncodeToString(mac.Sum(nil))

	rec := OneTimeLoginToken{
		TokenHash: tokenHash,
		UserLogin: userLogin,
		ExpiresAt: time.Now().UTC().Add(ttl).Unix(),
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	tmp := sp.LoginTokFile + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, sp.LoginTokFile); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return token, nil
}

// InstallMUPlugins writes SleekLocal's host-gated GPL-2.0-or-later MU-plugins into wp-content/mu-plugins/.
// Both plugins are 100% inert if accidentally uploaded to a live host.
func InstallMUPlugins(sp config.SitePaths) error {
	if _, err := EnsureHostKey(sp); err != nil {
		return err
	}
	muDir := filepath.Join(sp.PublicDir, "wp-content", "mu-plugins")
	if err := os.MkdirAll(muDir, 0o700); err != nil {
		return fmt.Errorf("create mu-plugins dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(muDir, "sleek-autologin.php"), []byte(sleekAutoLoginPHP), 0o644); err != nil {
		return fmt.Errorf("write sleek-autologin.php: %w", err)
	}
	if err := os.WriteFile(filepath.Join(muDir, "sleek-mail-tag.php"), []byte(sleekMailTagPHP), 0o644); err != nil {
		return fmt.Errorf("write sleek-mail-tag.php: %w", err)
	}
	if err := os.WriteFile(filepath.Join(muDir, "sleek-preview-proxy.php"), []byte(sleekPreviewProxyPHP), 0o644); err != nil {
		return fmt.Errorf("write sleek-preview-proxy.php: %w", err)
	}
	return nil
}

const sleekAutoLoginPHP = `<?php
/**
 * Plugin Name: SleekLocal Local Auto-Login Helper
 * Description: Host-gated one-time local admin login for SleekLocal. Completely inert outside SleekLocal.
 * Version: 1.0.0
 * Author: SleekLocal Contributors
 * License: GPL-2.0-or-later
 * License URI: https://www.gnu.org/licenses/gpl-2.0.html
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

// Strictly require FastCGI-injected host-only flags and a host key file strictly outside public/.
if ( ( $_SERVER['SLEEK_LOCAL_ONLY'] ?? '' ) !== '1' ) {
	return;
}
if ( empty( $_SERVER['SLEEK_HOST_KEY'] ) || empty( $_SERVER['SLEEK_LOGIN_TOKEN_FILE'] ) ) {
	return;
}

add_action(
	'init',
	static function () {
		if ( empty( $_GET['sleek_autologin'] ) || ! is_string( $_GET['sleek_autologin'] ) ) {
			return;
		}

		$key_file   = (string) $_SERVER['SLEEK_HOST_KEY'];
		$token_file = (string) $_SERVER['SLEEK_LOGIN_TOKEN_FILE'];

		$real_key     = realpath( $key_file );
		$real_abspath = realpath( ABSPATH );
		if ( ! $real_key || ! $real_abspath || ! is_readable( $real_key ) ) {
			return;
		}
		// Refuse if key file is ever inside ABSPATH.
		if ( stripos( $real_key, rtrim( $real_abspath, "\\/" ) . DIRECTORY_SEPARATOR ) === 0 ) {
			return;
		}
		if ( ! is_readable( $token_file ) ) {
			status_header( 403 );
			exit( 'Invalid or expired SleekLocal login token.' );
		}

		$host_key = trim( (string) file_get_contents( $real_key ) );
		$raw_json = (string) file_get_contents( $token_file );
		// Single-use: consume immediately upon attempt.
		@unlink( $token_file );

		$data = json_decode( $raw_json, true );
		if ( ! is_array( $data ) || empty( $data['token_hash'] ) || empty( $data['expires_at'] ) ) {
			status_header( 403 );
			exit( 'Invalid SleekLocal login token.' );
		}
		if ( time() > (int) $data['expires_at'] ) {
			status_header( 403 );
			exit( 'Expired SleekLocal login token.' );
		}

		$provided = (string) $_GET['sleek_autologin'];
		$computed = hash_hmac( 'sha256', $provided, $host_key );
		if ( ! hash_equals( (string) $data['token_hash'], $computed ) ) {
			status_header( 403 );
			exit( 'Unauthorized SleekLocal login token.' );
		}

		$user = false;
		if ( ! empty( $data['user_login'] ) ) {
			$user = get_user_by( 'login', (string) $data['user_login'] );
		}
		if ( ! $user ) {
			$admins = get_users(
				array(
					'role'   => 'administrator',
					'number' => 1,
				)
			);
			if ( ! empty( $admins ) ) {
				$user = $admins[0];
			}
		}
		if ( ! $user ) {
			status_header( 404 );
			exit( 'No administrator user found.' );
		}

		wp_clear_auth_cookie();
		wp_set_current_user( $user->ID, $user->user_login );
		wp_set_auth_cookie( $user->ID, false );
		do_action( 'wp_login', $user->user_login, $user );

		wp_safe_redirect( admin_url() );
		exit;
	},
	1
);
`

const sleekMailTagPHP = `<?php
/**
 * Plugin Name: SleekLocal Local Mail Tagger
 * Description: Stamps X-Sleek-Site on local WordPress emails and routes to SleekLocal SMTP catcher when active. Completely inert outside SleekLocal.
 * Version: 1.0.0
 * Author: SleekLocal Contributors
 * License: GPL-2.0-or-later
 * License URI: https://www.gnu.org/licenses/gpl-2.0.html
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

if ( ( $_SERVER['SLEEK_LOCAL_ONLY'] ?? '' ) !== '1' ) {
	return;
}
if ( empty( $_SERVER['SLEEK_SITE_SLUG'] ) ) {
	return;
}

add_action(
	'phpmailer_init',
	static function ( $phpmailer ) {
		$slug = preg_replace( '/[^a-z0-9-]/', '', strtolower( (string) $_SERVER['SLEEK_SITE_SLUG'] ) );
		if ( '' === $slug ) {
			return;
		}
		if ( method_exists( $phpmailer, 'addCustomHeader' ) ) {
			$phpmailer->addCustomHeader( 'X-Sleek-Site', $slug );
		}
		if ( ( $_SERVER['SLEEK_SMTP_ACTIVE'] ?? '' ) === '1' && ! empty( $_SERVER['SLEEK_SMTP_PORT'] ) ) {
			$port = (int) $_SERVER['SLEEK_SMTP_PORT'];
			if ( $port > 0 && $port < 65536 ) {
				$phpmailer->isSMTP();
				$phpmailer->Host        = '127.0.0.1';
				$phpmailer->Port        = $port;
				$phpmailer->SMTPAuth    = false;
				$phpmailer->SMTPSecure  = '';
				$phpmailer->SMTPAutoTLS = false;
				$phpmailer->Username    = $slug;
			}
		}
	},
	9999
);
`

const sleekPreviewProxyPHP = `<?php
/**
 * Plugin Name: SleekLocal Preview Proxy Helper
 * Description: Host-gated temporary preview URL rewriter for SleekLocal cloudflared preview listeners. 100% inert on live hosts.
 * Version: 1.0.0
 * Author: SleekLocal Contributors
 * License: GPL-2.0-or-later
 * License URI: https://www.gnu.org/licenses/gpl-2.0.html
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

// Strictly inert unless invoked through SleekLocal's isolated preview Caddy listener
// with host-side key and preview state files located strictly outside ABSPATH.
if ( ( $_SERVER['SLEEK_PREVIEW_ACTIVE'] ?? '' ) !== '1' ) {
	return;
}
if ( empty( $_SERVER['SLEEK_HOST_KEY'] ) || empty( $_SERVER['SLEEK_PREVIEW_STATE_FILE'] ) ) {
	return;
}

( static function () {
	$key_file   = (string) $_SERVER['SLEEK_HOST_KEY'];
	$state_file = (string) $_SERVER['SLEEK_PREVIEW_STATE_FILE'];

	$real_key     = realpath( $key_file );
	$real_state   = realpath( $state_file );
	$real_abspath = realpath( ABSPATH );
	if ( ! $real_key || ! $real_state || ! $real_abspath || ! is_readable( $real_key ) || ! is_readable( $real_state ) ) {
		return;
	}
	$abspath_prefix = rtrim( $real_abspath, "\\/" ) . DIRECTORY_SEPARATOR;
	if ( stripos( $real_key, $abspath_prefix ) === 0 || stripos( $real_state, $abspath_prefix ) === 0 ) {
		return;
	}

	$host_key = trim( (string) file_get_contents( $real_key ) );
	$state    = json_decode( (string) file_get_contents( $real_state ), true );
	if ( ! is_array( $state ) || empty( $state['slug'] ) || empty( $state['preview_url'] ) || empty( $state['expires_at'] ) || empty( $state['hmac'] ) ) {
		return;
	}
	if ( time() > (int) $state['expires_at'] ) {
		return;
	}

	$payload  = $state['slug'] . '|' . $state['preview_url'] . '|' . (string) (int) $state['expires_at'];
	$expected = hash_hmac( 'sha256', $payload, $host_key );
	if ( ! hash_equals( (string) $state['hmac'], $expected ) ) {
		return;
	}

	$preview_base = rtrim( (string) $state['preview_url'], '/' );
	$parsed       = wp_parse_url( $preview_base );
	if ( ! is_array( $parsed ) || empty( $parsed['scheme'] ) || empty( $parsed['host'] ) ) {
		return;
	}
	// Align Host/Port/HTTPS with the verified preview URL so WordPress redirect_canonical()
	// never emits a broken 301 redirect back to 127.0.0.1 behind cloudflared.
	$_SERVER['HTTP_HOST']   = $parsed['host'];
	$_SERVER['SERVER_NAME'] = $parsed['host'];
	if ( strtolower( $parsed['scheme'] ) === 'https' ) {
		$_SERVER['HTTPS']       = 'on';
		$_SERVER['SERVER_PORT'] = '443';
	}

	$rewrite = static function ( $url ) use ( $preview_base ) {
		if ( ! is_string( $url ) || $url === '' ) {
			return $url;
		}
		$p = wp_parse_url( $url );
		if ( ! is_array( $p ) || empty( $p['host'] ) ) {
			return $url;
		}
		$host     = strtolower( (string) $p['host'] );
		$is_local = ( $host === '127.0.0.1' || $host === 'localhost' || str_ends_with( $host, '.test' ) || str_ends_with( $host, '.local' ) );
		if ( ! $is_local ) {
			return $url;
		}
		$path  = isset( $p['path'] ) ? $p['path'] : '';
		$query = isset( $p['query'] ) ? '?' . $p['query'] : '';
		$frag  = isset( $p['fragment'] ) ? '#' . $p['fragment'] : '';
		return $preview_base . $path . $query . $frag;
	};

	add_filter( 'option_home', static function () use ( $preview_base ) { return $preview_base; }, 999 );
	add_filter( 'option_siteurl', static function () use ( $preview_base ) { return $preview_base; }, 999 );
	add_filter( 'home_url', $rewrite, 999 );
	add_filter( 'site_url', $rewrite, 999 );
	add_filter( 'wp_get_attachment_url', $rewrite, 999 );
} )();
`
