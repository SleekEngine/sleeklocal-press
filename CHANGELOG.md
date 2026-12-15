# Changelog

All notable changes to **SleekLocal Press** are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and SleekLocal Press uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-12-16 - Initial Public Release

### Added
- **Lightweight Native Windows Architecture (`CGO_ENABLED=0`):**
  - Three-binary split: `slpressd.exe` (~14-18 MB idle RAM + invisible Windows system tray service with automatic MariaDB/Caddy crash recovery), `slpress-desktop.exe` (native WebView2 desktop app exiting cleanly to `0 MB` UI RAM when closed), and `slpress.exe` (fast CLI + native MCP server with zero SQLite dependencies).
  - Frameless Light & Dark Master-Detail Desktop UI with custom titlebar, bundled offline Inter typography, slim scrollbars, collapsible **Site Groups** & 6-color **Tag Badges**, **`Ctrl+K`** Command Palette, **`Ctrl+N`** shortcut, sidebar right-click menu, and guided parallel **First-Time Setup** with live MB/speed progress and mirror failover.
  - Zero-Admin Inno Setup `.exe` installer (~9.1 MB) and portable `.zip` (~14.4 MB) that keep `C:` clean by storing all sites, databases, and runtimes on any NTFS drive via `%LOCALAPPDATA%\SleekLocal\Press\home.toml`.
- **WordPress Site Management & PHP Stack:**
  - 1-click **MariaDB 11.4 LTS** sites (with isolated per-site RW and read-only DB users) and lightweight **SQLite Quick Sandboxes**, plus custom or auto-generated WordPress Admin credentials and 1-click **WP Admin** login.
  - Default local HTTPS (`https://<slug>.test`) with pure-Go Win32 `ShellExecuteExW` + `crypt32.dll` certificate management, automatic fallback to loopback port mode (`127.0.0.1:18000-18999`), page-builder-safe URL updates, and safe `ca-recovery` uninstall cleanup.
  - On-demand switching for **PHP 8.1-8.6** (default 8.4), **WordPress Core**, and **MariaDB 10.11, 11.4, 11.8, 12.3** or SQLite with automatic safety backups before every switch.
  - Clean WordPress Site Health out of the box (`php_sockets`, `php_gettext`, `mariadb-check`), optional per-site **Xdebug** (with VS Code `launch.json`) and **Imagick** (0 bytes until enabled), direct **Open `php.ini`**, **Open `wp-config.php`**, **Reload PHP**, and **1-Click Flush Caches**.
  - Color-coded filterable **Live Logs**, built-in offline **Mail Inbox**, **Backups** (with custom cloud-synced export folder), **Site Cloning**, **Sanitized Starter Blueprints**, non-destructive **LocalWP Importer**, zero-Admin **Linked Plugin/Theme Folders**, and password-protected **Client Preview Links**.
- **1-Click Developer Tools & CLI (`slpress`):**
  - **1-Click Site Shell** (`windows.CreateProcess` console launch with `wp`, site-exact `php`, `mariadb`, and `slpress`), **Open in Code Editor** (auto-detects VS Code, Cursor, Windsurf, Antigravity, Kiro, PhpStorm), **Adminer + TablePlus/HeidiSQL/DBeaver** credentials + `mysql://` link, **Redacted Diagnostic Logs `.zip`** (`slpress doctor --bundle`), and `--json` output on every CLI command.
- **AI Coding Assistants (MCP) & Security Hardening:**
  - Built-in local `stdio` MCP server (`slpress mcp`, plus optional Bearer-authenticated loopback `--http`) with 32 typed WordPress tools and 1-click presets for 9 AI editors.
  - Protected user-only Windows DACL on `SLPRESS_HOME`, `403` blocks on sensitive files (`.env`, `.ht.sqlite`, `.git/`, `debug.log`, `wp-config*`, `.sql` dumps), strict local `Host` checks, exact-secret redaction across AI outputs and diagnostic logs, **AI-Locked** client sites requiring an out-of-band Windows confirmation code, and Minisign-verified runtime/app checksums.
