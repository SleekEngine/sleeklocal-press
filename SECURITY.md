# Security Policy

SleekLocal Press protects local WordPress development and AI coding assistant workflows with practical OS controls and clear security boundaries.

## Supported Versions

| Version | Supported |
|---|---|
| `0.1.x` | Supported |

## Reporting a Vulnerability

Please **do not** report security vulnerabilities in public GitHub Issues.

Report vulnerabilities privately through either of these channels:

1. **GitHub Private Security Advisories (Preferred):**
   [https://github.com/SleekEngine/sleeklocal-press/security/advisories/new](https://github.com/SleekEngine/sleeklocal-press/security/advisories/new)
2. **Email:** `security@sleeklocal.com`

Include reproduction steps, affected version (`slpress version`), Windows version, and potential impact. You will receive a reply as quickly as possible.

---

## Plain-English Security Overview (For WordPress Users)

- **Your sites stay private to your Windows account:** SleekLocal Press sets user-only Windows permissions on your Sites & Data folder (`SLPRESS_HOME`), so other accounts on the same PC cannot read your `wp-config.php`, database credentials, or local HTTPS certificates.
- **Sensitive files are never served in the browser:** Dotfiles (`.env`, `.ht.sqlite`, `.git/`), `debug.log`, `wp-config*`, `.sql` dumps, and backup files return `403 Forbidden` both locally and over client preview links.
- **Client Preview Links require a password by default:** Every live preview link gets a random one-time password, expires automatically (2 hours default), blocks `/xmlrpc.php` and auto-login shortcuts, and disables Adminer.
- **Important client sites can be locked (`AI Locked`):** Marking a site **AI Locked** (`protected = true`) stops CLI scripts and AI assistants from editing, deleting, or logging into it as admin. Unlocking requires typing a one-time 6-character code shown in a separate Windows confirmation dialog.
- **Safer AI coding assistant output:** Database passwords, API keys, and tokens are replaced with `«redacted»` before tool output reaches AI assistants. Folder linking also rejects sensitive system and home paths (such as `.ssh`, `.aws`, and `C:\Windows`).
- **Verified downloads:** PHP, MariaDB, Caddy, WP-CLI, WordPress Core, and SleekLocal Press app updates are checked against cryptographically signed SHA-256 checksums before use.

---

## Technical Security Architecture & Honest Boundaries

### 1. Protected `SLPRESS_HOME` Windows ACLs & Local-Only HTTPS Root CA
- **Protected `SLPRESS_HOME` DACL:** Both `slpress init` and `slpressd` startup enforce a protected Windows DACL (`D:P(A;OICI;FA;;;<userSID>)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`) on `SLPRESS_HOME` via Win32 `SetNamedSecurityInfo`, stripping inherited permissive ACEs such as `Authenticated Users: Modify` on non-system NTFS data drives. Only your Windows user account, `SYSTEM`, and `BUILTIN\Administrators` have access to site files, `wp-config.php`, DPAPI secrets, runtimes, and local CA private keys.
- **Local HTTPS (`https://<slug>.test` default + `slpress uninstall-ca`):** New sites enable local HTTPS (`https://<slug>.test`) by default and cleanly fall back to zero-admin loopback HTTP (`http://127.0.0.1:18000-18999`) if Windows UAC is declined, elevation is unavailable, or ports `443` and `8443` are busy. You can also opt directly into zero-admin port mode anytime by passing `--port` or unchecking Local HTTPS in the Create Site dialog (leaving Windows hosts and certificate stores untouched).
- When you enable HTTPS on a site, Caddy generates a **machine-local** Root CA whose private key stays strictly inside `<SLPRESS_HOME>\services\caddy\data` under the protected `SLPRESS_HOME` DACL (never synced, never bundled, never uploaded).
- Background `caddy.exe` always runs with `install_trust: false`; Windows trust-store installation and removal only occur on explicit user action.
- **Native Win32 Elevation & Pure-Go `crypt32.dll` Certificate Operations:** SleekLocal Press uses native Win32 `ShellExecuteExW` (`"runas"`, zero PowerShell) to invoke a strictly constrained `slpress.exe _elevate-net` helper that accepts only validated `<slug>.(test|local)` hosts-block updates and exact-thumbprint local Root CA operations. Adding the local Root CA uses `crypt32.dll!CertAddEncodedCertificateToStore` directly from validated in-memory DER bytes (eliminating TOCTOU file re-reads); removing the Root CA verifies `CERT_FIND_SHA1_HASH`, CA constraints, self-signature, and the `Caddy Local Authority` Common Name prefix before calling `CertDeleteCertificateFromStore`. Store verification resolves `%SystemRoot%\System32\certutil.exe` via `GetSystemDirectory()`, fails closed unless exit code `NTE_NOT_FOUND` (`0x80090011`) is returned, and runs under fresh bounded verification contexts.
- **Safe CA Uninstall Recovery (`ca-recovery`):** If the local Root CA cannot be removed during uninstall (for example if UAC is cancelled or during a silent uninstall), SleekLocal Press copies the validated certificate to a separate `ca-recovery\root-<thumbprint>.crt` folder outside Caddy's storage tree (`<SLPRESS_HOME>\ca-recovery` on `--keep-sites`, or `%LOCALAPPDATA%\SleekLocal\Press\ca-recovery` on full uninstall) alongside a `CLEANUP.txt` file containing the exact `certutil.exe -delstore Root <thumbprint>` command, deletes `services\caddy` cleanly so future reinstalls never fail on an orphaned `root.crt`, and returns distinct exit code `3` (exit `2` is reserved for `PROTECTED_SITE_BLOCKED`). Headless `slpress uninstall --yes` without `--allow-elevate` also skips `CurrentUser\Root` deletion to avoid unexpected Windows confirmation dialogs.
- **Platform Verification Note:** All elevation, CA trust/untrust, and installer/uninstaller flows were verified interactively on **Windows 10 (64-bit)**; Windows 11 (64-bit) uses the same Win32 APIs and is supported.
- You can remove the SleekLocal Press local Root CA from the Windows trust store at any time via:
  ```powershell
  slpress uninstall-ca
  ```
  (`slpress uninstall` also runs local CA cleanup automatically).

### 2. Default AI Secret Redaction & MCP Execution Guardrails
To reduce accidental secret leakage into AI model contexts and transcripts:
- `db_query_readonly`, `wp_cli` (`option get`, `config get`, `config list` in JSON/table/TSV/YAML), `logs_tail`, `mail_list`, and `site_request` log deltas redact `user_pass`, `user_activation_key`, `session_tokens`, option/meta keys matching `/(key|secret|token|password|passwd|license|api)/i`, known plugin credentials, common inline token patterns, **and exact known site secrets (MariaDB passwords and all 8 WordPress cryptographic salts)** as `«redacted»` by default.
- Arbitrary code execution WP-CLI subcommands (`eval`, `eval-file`, `shell`) and `--exec` / `--require` flags are refused over MCP unless `allow_ai_secrets = true` is explicitly configured for that site.
- Redacted diagnostic support bundles (`slpress doctor --bundle`) apply the same pattern and exact-secret redactor across every bundled log and diagnostic file.
- Redaction can only be disabled explicitly per site by setting `allow_ai_secrets = true` in `<SLPRESS_HOME>\sites\<slug>\sleek.site.toml`.

### 3. Protected-Site Guardrail (Honest Threat Model)
- Marking a site `protected = true` (`slpress protect <slug> on`) blocks destructive and mutating CLI/MCP operations (`delete`, `port`, `domain`, `config`, `meta`, `flush-cache`, `snapshot restore/delete`, `mail clear`, `share`, `site_login_url`, `site_request` with `POST`/mutating methods or `as_admin: true`, and any non-whitelisted `wp_cli` command) with `PROTECTED_SITE_BLOCKED`.
- **Strict Read-Only WP-CLI Flag Allowlist:** On protected sites, `wp_cli` permits only explicitly allowlisted read-only subcommands and safe read-only flags (`--format`, `--fields`, `--field`, `--status`, `--count`, `--version`, `--info`) and rejects dangerous flags including `--exec`, `--require`, `--path`, `--ssh`, `--http`, `--url`, `--user`, and `--skip-*` overrides.
- **Out-of-Band Human Challenge Code:** `slpress protect <slug> off` is **never exposed as an MCP tool**, rejects `--yes`/`--force`, and **never returns the 6-character challenge code over Named Pipe IPC**. Instead, `slpressd` displays the one-time 60-second code out-of-band in a native Windows dialog, verifies the full executable path of the sibling `slpress.exe` or `slpress-desktop.exe` caller (not merely its filename), and records every protection change with timestamp and caller PID in `<SLPRESS_HOME>\logs\audit.log`.
- **Uninstall Guardrails:** Without an interactive terminal, `slpress uninstall --yes` refuses to delete sites unless `--keep-sites` or explicit `--delete-all-sites` is passed, and **always fails closed** with `PROTECTED_SITE_BLOCKED` if any site is marked `protected = true` without `--keep-sites`.
- **Honest limitation:** Because AI coding agents and local scripts typically run under your own Windows user account, `protected = true` is a strong **guardrail against accidental or automated mistakes**, not a cryptographic boundary against an arbitrary malicious process running as the same OS user. Regular snapshots and external backups remain the true safety net.

### 4. Local Web Listeners, Mount Validation, IPC & Preview Tunnels
- **Caddy Sensitive-File Deny Rules & Anti-DNS-Rebinding:** Both local site and preview listeners return `403 Forbidden` before `file_server` for dotfiles (`/.*`, `*/.*`, covering `.ht.sqlite`, `.env`, and `.git/*`), `debug.log*`, `*.sql`, `*.sql.gz`, `*.bak`, `*.old`, `*~`, `*.log`, `/wp-content/database/*`, and `/wp-config*`. Local site HTTP listeners also enforce a strict `Host` header matcher (`127.0.0.1`, `localhost`, and the site's configured domain) to block browser DNS rebinding.
- **Safe NTFS Junction Mounts & Path Validation (`slpress mount`, `slpress export`, Backup Folder):** Refuses mounting drive roots, `%USERPROFILE%` root, Windows system/program/AppData directories, or dot-folders (`.ssh`, `.aws`, `.git`, etc.). Plugin mounts require a top-level `.php` file containing a WordPress `Plugin Name:` header; theme mounts require `style.css`. Backup and export targets reject `\\?\`, `\\.\`, UNC paths, drive roots, and Windows/Program Files/ProgramData directories. Site manifests are re-validated on load before rendering `php.ini` to prevent directive injection.
- **Named Pipe IPC (`\\.\pipe\sleeklocal-press-daemon`) & Single-Instance Lock:** Created with `PIPE_REJECT_REMOTE_CLIENTS`, `FILE_FLAG_FIRST_PIPE_INSTANCE`, a protected user-only DACL (`D:P(A;;GA;;;<user-SID>)`), and a canonicalized `<home>\slpressd.lock` (`LockFileEx`) + per-home Named Mutex so duplicate instances (even via junction or `\\?\` aliases) exit cleanly without affecting active jobs. Clients verify the daemon's PID, user SID, and `slpressd.exe` executable path before sending requests. The RPC layer exposes fixed typed operations only (never arbitrary shell execution) and exposes database credentials strictly to sibling Desktop processes (never MCP).
- **MCP HTTP Mode:** `slpress mcp` defaults to local `stdio`. Optional `--http 127.0.0.1:<port>` mode binds strictly to loopback, generates a random 256-bit `Authorization: Bearer` token per session, and enforces strict `Host` and `Origin` header validation.
- **Preview Tunnels (`slpress share`):** Run on an isolated Caddy listener with random HTTP Basic Auth enabled by default, `/xmlrpc.php`, `?sleek_autologin`, and sensitive files blocked (`403`), `file_server` restricted to a safe static web asset extension allowlist, Adminer disabled, and a 2-hour auto-expiry TTL. Starting a `--no-auth` (unauthenticated) preview tunnel requires explicit human confirmation and is refused from MCP agents.
- **Host-Gated MU-Plugins:** `sleek-autologin.php` and `sleek-preview-proxy.php` require FastCGI-injected host-only key files located outside `public/`, are excluded from exports/blueprints, and are inert if manually copied to a live hosting server.

### 5. Supply-Chain Integrity & CI Isolation
- All runtime downloads (Caddy, PHP, MariaDB, WP-CLI, Adminer, Imagick, Xdebug, `cloudflared`, WordPress Core) are verified against SHA-256 hashes inside `runtimes.json`, signed with **Minisign Ed25519** (`runtimes.json.minisig`) and verified against **two embedded public keys** (`current` + `spare` for key rotation).
- Release self-updates (`slpress update` / `slpress self-update`) verify `SHA256SUMS.txt.minisig` against the same embedded dual public keys before staging binaries.
- GitHub Actions CI and Release workflows pin third-party actions by full commit SHA, pass workflow inputs strictly through environment variables, and isolate release checksum signing into a dedicated minimal job separate from third-party build tool installers.
