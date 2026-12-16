<div align="center">

<img src="docs/images/sleeklocal-banner.png" alt="SleekLocal Press: fast local WordPress development for Windows" width="100%" />

<h1>SleekLocal Press</h1>

<p><strong>Fast, lightweight local WordPress workspace for Windows with ~14-18 MB idle RAM, 1-click HTTPS, PHP/MariaDB switching, Site Shell, and safe AI coding assistant tools.</strong></p>

<p>Part of the <a href="https://sleeklocal.com">SleekLocal</a> open-source suite by <a href="https://sleekengine.com">SleekEngine</a> | <a href="https://sleeklocal.com/press/">Website</a> | <a href="https://sleeklocal.com/press/docs">Guides</a> | <a href="https://sleeklocal.com/press/cli">CLI</a> | <a href="https://sleeklocal.com/press/mcp">AI Assistants</a></p>

<p>
  <a href="https://github.com/SleekEngine/sleeklocal-press/actions/workflows/ci.yml"><img src="https://github.com/SleekEngine/sleeklocal-press/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0F766E?style=flat-square" alt="License: MIT" /></a>
  <img src="https://img.shields.io/badge/Platform-Windows%2010%2F11%20(64--bit)-1E293B?style=flat-square" alt="Windows 10/11 64-bit" />
</p>

<p>
  <a href="#video-tour">Video Tour</a> |
  <a href="#why-sleeklocal-press">Why SleekLocal Press</a> |
  <a href="#screenshots">Screenshots</a> |
  <a href="#download--install">Download</a> |
  <a href="#key-features">Features</a> |
  <a href="#cli-slpress">CLI</a> |
  <a href="#ai-coding-assistants-mcp">AI Assistants</a> |
  <a href="#faq">FAQ</a>
</p>

</div>

---

## Video Tour

<p align="center">
  <a href="https://sleeklocal.com/press/#demo" title="Watch the 71-second SleekLocal Press product tour">
    <img src="docs/images/demo-video-poster.jpg" alt="Watch the 71-second SleekLocal Press product tour" width="100%" />
  </a>
  <br />
  <a href="https://sleeklocal.com/press/#demo"><strong>▶ Watch the 71-Second Product Tour (1080p with Narration &amp; Captions)</strong></a>
</p>

---

## Why SleekLocal Press?

SleekLocal Press is a native Windows local WordPress workspace built in pure Go so your PC stays fast without Docker, WSL2, or heavy browser-wrapped desktop apps:

- **Tiny installer, low RAM:** The Windows installer is **9.1 MB**. The background tray service idles at **~14-18 MB RAM** (and automatically restarts MariaDB or Caddy if either ever crashes). Closing the Desktop window exits the UI completely to **0 MB**.
- **Keeps your `C:` drive clean:** Store all WordPress sites, MariaDB databases, PHP versions, backups, and caches inside a single folder on `D:` or any drive.
- **Built for daily WordPress & agency work:** Automatic local HTTPS (`.test`), 1-click **WP Admin**, collapsible **Site Groups** and colorful **Tags**, **`Ctrl+K`** Command Palette, **1-click Site Shell**, **Open in VS Code / Cursor / Windsurf**, **Adminer + TablePlus/HeidiSQL**, **Local Mail Inbox**, safe **LocalWP Import**, and **Client Preview Links**.
- **AI-agent-first with real safety:** Automate everything with `slpress` (`--json` on every command), or connect Antigravity, Claude Code, Cursor, VS Code, Kiro, Windsurf, or Codex with automatic secret hiding and **AI-Locked** client sites.

### Measured Memory & Speed

Measured on a Windows 10 PC with a **2-core Intel Core i3, 8 GB RAM, and a spinning hard drive**:

| Scenario | Memory Used | Speed |
|---|---|---|
| **Idle in the Windows system tray** | **~14-18 MB** | Closing the window drops UI memory to **0 MB** |
| **1 active WordPress site (MariaDB + PHP 8.4)** | **~153 MB** (~195 MB warmed) | Warm start in **~0.5 seconds** |
| **1 SQLite sandbox site** | **~100 MB** (no separate DB server) | Warm start in **~0.3 seconds** |
| **Reopening the Desktop app** | **0 MB when closed** | Warm reopen in **~0.9 seconds** |
| **Docker / WSL2 / browser-app runtime** | **None (`0 MB`)** | Runs native Windows binaries directly |

---

## Screenshots

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-sites-dark.png" />
    <img src="docs/images/screenshot-sites-light.png" alt="SleekLocal Press workspace showing Site Groups, colorful tags, 1-click WP Admin, Site Shell, VS Code, Database, and External DB connection" width="100%" />
  </picture>
</p>

<details>
<summary><strong>View all 13 screenshots (Light &amp; Dark Mode: Sites, Create Site, PHP &amp; Settings, Backups, Linked Folders, Share &amp; Clone, Live Logs, Mail Inbox, Ctrl+K, AI Assistants, Runtimes &amp; Storage, Import &amp; Blueprints, and Site Shell)</strong></summary>

#### Sites Workspace (Light &amp; Dark)
<p align="center">
  <img src="docs/images/screenshot-sites-light.png" alt="SleekLocal Press Light Mode workspace" width="100%" />
</p>
<p align="center">
  <img src="docs/images/screenshot-sites-dark.png" alt="SleekLocal Press Dark Mode workspace" width="100%" />
</p>

#### Create New Site (MariaDB, SQLite Sandbox, Blueprint &amp; Admin Login)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-create-dark.png" />
    <img src="docs/images/screenshot-create-light.png" alt="SleekLocal Press Create New Site view" width="100%" />
  </picture>
</p>

#### PHP &amp; Settings (`WP_DEBUG`, Optional Extensions, `php.ini` &amp; `wp-config.php`)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-php-dark.png" />
    <img src="docs/images/screenshot-php-light.png" alt="SleekLocal Press PHP and Settings tab" width="100%" />
  </picture>
</p>

#### 1-Click Backups &amp; Cloud Sync Folder
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-backups-dark.png" />
    <img src="docs/images/screenshot-backups-light.png" alt="SleekLocal Press Backups and Restore tab" width="100%" />
  </picture>
</p>

#### Linked Plugin &amp; Theme Folders (Zero-Copy Local Dev)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-linked-dark.png" />
    <img src="docs/images/screenshot-linked-light.png" alt="SleekLocal Press Linked Plugin and Theme Folders tab" width="100%" />
  </picture>
</p>

#### Share &amp; Clone (Client Previews, Cloning, Exports &amp; Blueprints)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-share-dark.png" />
    <img src="docs/images/screenshot-share-light.png" alt="SleekLocal Press Share and Clone tab" width="100%" />
  </picture>
</p>

#### Color-Coded Live Logs
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-logs-dark.png" />
    <img src="docs/images/screenshot-logs-light.png" alt="SleekLocal Press color-coded Live Logs" width="100%" />
  </picture>
</p>

#### Local Mail Inbox
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-mail-dark.png" />
    <img src="docs/images/screenshot-mail-light.png" alt="SleekLocal Press Local Mail Inbox" width="100%" />
  </picture>
</p>

#### `Ctrl+K` Command Palette
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-palette-dark.png" />
    <img src="docs/images/screenshot-palette-light.png" alt="SleekLocal Press Ctrl+K Command Palette" width="100%" />
  </picture>
</p>

#### AI Assistants (MCP)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-mcp-dark.png" />
    <img src="docs/images/screenshot-mcp-light.png" alt="SleekLocal Press AI Assistants panel with 9 client presets" width="100%" />
  </picture>
</p>

#### Tools: Runtimes &amp; Storage
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-tools-dark.png" />
    <img src="docs/images/screenshot-tools-light.png" alt="SleekLocal Press Tools and Maintenance Runtimes and Storage tab" width="100%" />
  </picture>
</p>

#### Tools: Import &amp; Blueprints (Safe LocalWP Import)
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/screenshot-import-dark.png" />
    <img src="docs/images/screenshot-import-light.png" alt="SleekLocal Press Tools and Maintenance Import and Blueprints tab" width="100%" />
  </picture>
</p>

#### 1-Click Site Shell (`wp`, `php`, `mariadb`, `slpress` Pre-Wired Per Site)
<p align="center">
  <img src="docs/images/screenshot-site-shell.png" alt="SleekLocal Press 1-click Site Shell running wp plugin list" width="85%" />
</p>

</details>

---

## Download & Install

Download the latest release from [GitHub Releases](https://github.com/SleekEngine/sleeklocal-press/releases) or [sleeklocal.com/press/download](https://sleeklocal.com/press/download):

### Option 1: Windows Installer (Recommended, 9.1 MB)
1. Download **`SleekLocal-Press-v0.1.0-windows-amd64-setup.exe`** and run it (no Administrator prompt required; finishes in ~2 seconds).
2. Pick your **Sites & Data Folder** on `D:` or any drive (upgrades automatically keep your existing folder).
3. Open **SleekLocal Press**. A guided First-Time Setup screen downloads and verifies your default WordPress stack automatically.
4. Click **+ New Site** (or press `Ctrl+N`) to launch your first `https://mysite.test` site.

New to local WordPress? Follow the step-by-step **[Beginner Guides](https://sleeklocal.com/press/docs)** (no terminal experience required).

### Option 2: Portable Zip (14.4 MB)
1. Download **`SleekLocal-Press-v0.1.0-windows-amd64-portable.zip`** and extract it to any folder.
2. Run `slpress init --home D:\SleekLocal-Press-Data` (or your preferred folder), then open `slpress-desktop.exe`.

### Windows SmartScreen & Checksum Verification
Because SleekLocal Press is free open-source software without a paid commercial Authenticode certificate yet, Windows Defender SmartScreen may prompt on first run. Verify the SHA-256 hash against **`SHA256SUMS.txt`** (and **`SHA256SUMS.txt.minisig`**) on the release page, then choose **More info** -> **Run anyway**:

```powershell
Get-FileHash -Algorithm SHA256 .\SleekLocal-Press-v0.1.0-windows-amd64-setup.exe
```

---

## Key Features

### Workspace & Local Sites
- **MariaDB & SQLite Sites:** Create full **MariaDB 11.4 LTS** sites for WooCommerce, major page builders, and client builds, or fast **SQLite Quick Sandboxes** (no separate database server running).
- **Local HTTPS by Default (`.test`):** New sites launch on `https://my-site.test` with automatic fallback to `http://127.0.0.1:18000-18999` if you skip the Windows prompt or pass `--port`. Changing URLs updates standard and page-builder links and clears CSS caches automatically.
- **Groups, Tags & `Ctrl+K`:** Organize sites into collapsible **Site Groups** with colorful tag pills, jump to any site or quick action via **`Ctrl+K`**, and right-click sites in the sidebar.
- **1-Click WP Admin & Databases:** Customize WordPress Admin login on site creation (or use auto-generated credentials), log into WP Admin in one click, open **Adminer**, or copy credentials / `mysql://` URLs for **TablePlus, HeidiSQL, or DBeaver**.

### PHP, Versions & Debugging
- **PHP 8.1-8.6, MariaDB & WordPress Switching:** Switch PHP (8.1-8.6, default 8.4), WordPress Core, or MariaDB (10.11, 11.4, 11.8, 12.3) in one click with an automatic safety backup before every switch. Extra versions download on demand and can be removed anytime.
- **Clean Site Health & Optional Extensions:** Ships with standard WordPress PHP extensions out of the box (`sockets`, `gettext`, etc.) plus optional per-site extensions like **Xdebug** and **Imagick** that use 0 bytes until toggled on.
- **PHP & Config Controls:** Toggle `WP_DEBUG`, `WP_DEBUG_LOG` (blocked from HTTP with `403`), and `SCRIPT_DEBUG`, adjust `memory_limit`, `post_max_size`, and `max_input_vars`, or click **Open `php.ini`**, **Open `wp-config.php`**, **Reload PHP**, and **Flush Caches**.
- **Color-Coded Live Logs & Local Mail Inbox:** Filter WordPress `debug.log` and PHP errors by severity or keyword, and inspect trapped local `wp_mail()` HTML/plain-text emails offline.

### Client & Agency Tools
- **Non-Destructive LocalWP Importer:** Import existing LocalWP folders without ever editing or deleting your original LocalWP files, with automatic rollback on failure.
- **Backups, Cloning & Starter Blueprints:** Save fast database/file backups, choose a custom Google Drive / Dropbox / OneDrive export folder, clone sites in seconds, or save sanitized **Starter Blueprints** with customer data removed.
- **Linked Plugin & Theme Folders:** Link your local VS Code plugin or theme folder directly into WordPress with zero copying (no Admin prompt needed); unlinking or deleting the site never touches your source files.
- **Password-Protected Client Preview Links:** Share a live local site over a temporary password-protected Cloudflare Quick Tunnel with `/xmlrpc.php` and auto-login blocked and automatic expiry.

### Developer Tools
- **1-Click Site Shell & Open in Editor:** Open PowerShell or Windows Terminal inside `<site>\public` with `wp` (WP-CLI), that site's exact `php`, `mariadb`, and `slpress` pre-wired, or launch **VS Code, Cursor, Windsurf, Antigravity, Kiro, or PhpStorm** directly.
- **Redacted Diagnostics Bundle:** Export secret-scrubbed support logs via **Tools & Maintenance -> CLI & Diagnostics** or `slpress doctor --bundle .\slpress-diagnostics.zip`.

---

## CLI (`slpress`)

The Windows installer adds `slpress` to your user `PATH` automatically (Portable Zip users can toggle it in 1 click from **Tools & Maintenance**).

| Task | Command |
|---|---|
| **Initialize / start tray service** | `slpress init --home D:\SleekLocal-Press-Data` / `slpress daemon start --tray` |
| **Create / start / stop a site** | `slpress create my-shop` (add `--port` or `--db sqlite`) / `slpress start my-shop` / `slpress stop my-shop` |
| **List & filter sites** | `slpress list` / `slpress list --group "Clients" --tag woo` |
| **Organize groups & tags** | `slpress meta my-shop --group "Clients" --tags "woo:purple,live:emerald"` |
| **Run WP-CLI** | `slpress wp my-shop -- plugin list` |
| **Switch PHP / toggle extensions** | `slpress php my-shop 8.3` / `slpress imagick my-shop on` |
| **Flush caches** | `slpress flush-cache my-shop` |
| **Backups, export & LocalWP import** | `slpress snapshot save my-shop before-update` / `slpress export my-shop` / `slpress import-localwp <dir>` |
| **Diagnostics & support zip** | `slpress doctor` / `slpress doctor --bundle .\slpress-diagnostics.zip` |
| **Live preview link** | `slpress share my-shop start` |
| **Launch Desktop UI / MCP server** | `slpress ui` / `slpress mcp` |

Every command supports `--json` for PowerShell automation:

```powershell
(slpress list --group "Clients" --json | ConvertFrom-Json).data.sites |
  Where-Object { $_.status -eq "running" } |
  Select-Object slug, url, php_version
```

Full CLI reference: **[sleeklocal.com/press/cli](https://sleeklocal.com/press/cli)**

---

## AI Coding Assistants (MCP)

Connect any stdio MCP client directly to SleekLocal Press with 32 typed WordPress tools, automatic secret hiding, and **AI-Locked** client sites. Open **AI Assistants (MCP)** in the Desktop app for 1-click configs for **Antigravity, Claude Code, Codex, Cursor, VS Code (Copilot), Windsurf, Kiro, Claude Desktop, and Other MCP Clients**, or add this directly:

```json
{
  "mcpServers": {
    "sleeklocal-press": {
      "command": "slpress",
      "args": ["mcp"]
    }
  }
}
```

Run `slpress agent-guide` to print built-in instructions for AI coding agents.

---

## System Requirements

| Requirement | Details |
|---|---|
| **Operating System** | Windows 10 & 11 (64-bit) *(verified on Windows 10 64-bit; Windows 11 64-bit supported)* |
| **Memory (RAM)** | 4 GB minimum (8 GB recommended) |
| **Disk Space** | ~600 MB on any NTFS drive (`D:` or another non-`C:` drive recommended) |
| **WebView2 Runtime** | Microsoft Edge WebView2 (pre-installed on Windows 10 & 11) |
| **Visual C++ Runtime** | [Microsoft Visual C++ 2015-2022 Redistributable (x64)](https://aka.ms/vs/17/release/vc_redist.x64.exe) (checked automatically by `slpress doctor`) |
| **Extra Software Needed** | None. No Docker, no WSL2, and no Administrator password required. |

---

## FAQ

- **Does SleekLocal Press slow down my PC when I close it?**
  No. Closing the Desktop window exits WebView2 completely (`0 MB` UI RAM). When sites are stopped, only the ~14-18 MB background service stays in the tray, or you can quit it from the tray menu with `0` processes left running.
- **Will upgrading or uninstalling delete my WordPress sites?**
  No. Installer upgrades keep your existing `home.toml` data folder automatically. During uninstall, choosing **Keep Data** (`--keep-sites`) preserves `sites\`, MariaDB databases, `secrets.dpapi`, `blueprints\`, and `config.toml`.
- **Does it work with WooCommerce, ACF, and modern page builders?**
  Yes. Default sites run MariaDB 11.4 LTS with WordPress-ready PHP defaults (`max_input_vars = 3000`, `post_max_size = 128M`) and clean Site Health. Changing domains, cloning, or importing updates standard and page-builder URLs and clears CSS caches automatically.
- **Can I move existing sites from LocalWP?**
  Yes. Use **Tools & Maintenance -> Import & Blueprints** (or `slpress import-localwp`). It copies your LocalWP site without modifying the original folder and rolls back automatically if an import fails.

---

## Security, Building from Source & License

- **Security & Zero Telemetry:** SleekLocal Press collects zero analytics or telemetry, locks `SLPRESS_HOME` to user-only Windows permissions, blocks sensitive files (`.env`, `.ht.sqlite`, `debug.log`, `wp-config*`, backups) with `403`, hides secrets from AI tool output by default, protects AI-Locked sites with a separate Windows confirmation dialog, and verifies downloads with Minisign signatures. See [SECURITY.md](SECURITY.md) and [sleeklocal.com/press/privacy](https://sleeklocal.com/press/privacy).
- **Contributing:** See [CONTRIBUTING.md](CONTRIBUTING.md), [CHANGELOG.md](CHANGELOG.md), and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

<details>
<summary><strong>Building & Packaging from Source (Go 1.27+, CGO_ENABLED=0)</strong></summary>

No Visual Studio C++ Build Tools, GCC, or Node.js required:

```powershell
$env:CGO_ENABLED = "0"
go run ./tools/sign-manifest -verify-file runtimes.json
go run ./tools/gen-syso -version 0.1.0
go build -trimpath -ldflags="-s -w -X main.Version=0.1.0" -o bin/slpress.exe ./cmd/slpress
go build -trimpath -ldflags="-H=windowsgui -s -w -X main.Version=0.1.0" -o bin/slpressd.exe ./cmd/slpressd
go build -tags "desktop,production" -trimpath -ldflags="-H=windowsgui -s -w -X main.Version=0.1.0" -o bin/slpress-desktop.exe ./cmd/slpress-desktop
go test -count=1 ./...

# Optional: package portable .zip + Inno Setup .exe + SHA256SUMS.txt into .local/release/
./packaging/build-release.ps1 -Version 0.1.0
```

</details>

### Licensing
- **SleekLocal Press Go binaries (`slpress`, `slpressd`, `slpress-desktop`), Desktop UI, and packaging scripts:** [MIT License](LICENSE).
- **WordPress helper MU-plugins** (`sleek-autologin.php`, `sleek-mail-tag.php`, `sleek-preview-proxy.php`): **GPL-2.0-or-later** (host-gated so they stay inert if copied to a live server).
