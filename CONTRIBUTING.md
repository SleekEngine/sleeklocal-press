# Contributing to SleekLocal Press

Thanks for helping improve **SleekLocal Press**. Whether you build WordPress sites, maintain plugins or themes, or write Go, your help is welcome.

Please read our [Code of Conduct](CODE_OF_CONDUCT.md) before participating. **All pull requests require maintainer review and passing CI checks before merging.**

---

## Ways Anyone Can Help (No Go Required)

You do not need to write Go code to help make SleekLocal Press better:

- **Test real WordPress plugins and themes:** Try SleekLocal Press with WooCommerce, major page builders, ACF, Yoast, Gravity Forms, or your agency stack and report anything that breaks or feels slow.
- **Report bugs clearly:** Open a [Bug Report](https://github.com/SleekEngine/sleeklocal-press/issues/new/choose) with your Windows version, `slpress version`, reproduction steps, and (optionally) a redacted diagnostics bundle from **Tools & Maintenance -> CLI & Diagnostics -> Export Diagnostic Logs (.zip)** or `slpress doctor --bundle .\slpress-diagnostics.zip`.
- **Suggest UX improvements:** If any wording, dialog, or workflow in the Desktop app feels confusing for WordPress users, open a [Feature Request](https://github.com/SleekEngine/sleeklocal-press/issues/new/choose).
- **Improve documentation:** Fix typos, clarify install steps, or improve examples in `README.md` and related docs.

---

## Developer Prerequisites (Go Contributors)

SleekLocal Press builds on Windows with minimal tooling:

- **Go 1.27+** (`CGO_ENABLED=0`; no Visual Studio C++ Build Tools, GCC, Docker, WSL2, or Node.js required)
- **Git** (the upstream repository uses `object-format=sha256`; standard `git clone` handles this automatically)
- **Inno Setup 6** (optional; only needed to compile the Windows `.exe` installer via `packaging/build-release.ps1`)

## Core Architecture Rules

Keep these rules intact in every pull request:

1. **Pure Go (`CGO_ENABLED=0`):** Do not add CGO dependencies. Use pure-Go SQLite (`modernc.org/sqlite`) and pure-Go Win32 syscalls (`golang.org/x/sys/windows`).
2. **Strict Thin-Client Split (`0` SQLite outside `slpressd`):**
   - `cmd/slpress` (`slpress.exe`) must never import `modernc.org/sqlite` or `internal/state`.
   - `cmd/slpress-desktop` (`slpress-desktop.exe`) must never import `modernc.org/sqlite`, `internal/state`, `internal/sites`, `internal/runtimes`, or `internal/daemon`.
   - Only `cmd/slpressd` (`slpressd.exe`) opens `state.db` and supervises runtimes.
3. **Clean `C:` Drive:** Do not write caches, temp files, Caddy storage, WP-CLI caches, or WebView2 user data to default `C:\Users\...` paths when `SLPRESS_HOME` points elsewhere. Only `%LOCALAPPDATA%\SleekLocal\Press\home.toml` and the per-user Scheduled Task belong on `C:`.
4. **NTFS Junction Safety:** Site deletion and directory walks must check `FILE_ATTRIBUTE_REPARSE_POINT` and unlink junctions without descending into external linked plugin or theme folders.
5. **Security Guardrails:** Never expose `protect off` as an MCP tool, never return protection challenge codes over IPC, never let non-interactive `slpress uninstall --yes` delete sites without `--keep-sites` or explicit `--delete-all-sites` (and always refuse protected sites without `--keep-sites`), and preserve default AI secret redaction.
6. **UTF-8 (no BOM)** for all source files and scripts.

## Building & Testing Locally

```powershell
$env:CGO_ENABLED = "0"

# 1. Verify embedded runtime manifest signature
go run ./tools/sign-manifest -verify-file runtimes.json

# 2. Generate Windows PE .syso resources (gitignored)
go run ./tools/gen-syso -version 0.1.0-dev

# 3. Build all 3 binaries
go build -trimpath -ldflags="-s -w -X main.Version=0.1.0-dev" -o bin/slpress.exe ./cmd/slpress
go build -trimpath -ldflags="-H=windowsgui -s -w -X main.Version=0.1.0-dev" -o bin/slpressd.exe ./cmd/slpressd
go build -tags "desktop,production" -trimpath -ldflags="-H=windowsgui -s -w -X main.Version=0.1.0-dev" -o bin/slpress-desktop.exe ./cmd/slpress-desktop

# 4. Run the full unit test suite
go test -count=1 ./...

# 5. Clean generated .syso files before committing
go run ./tools/gen-syso -clean
```

To build a full local release bundle (written inside gitignored `.local/release/`):

```powershell
./packaging/build-release.ps1 -Version 0.1.0
```

## Pull Request Checklist

All pull requests are reviewed by a maintainer before merging. Before opening a PR, check that:

- [ ] `go test -count=1 ./...` passes with `CGO_ENABLED=0`
- [ ] `cmd/slpress` and `cmd/slpress-desktop` retain `0` SQLite dependencies (enforced by `.github/workflows/ci.yml`)
- [ ] No private keys, binaries, `.syso` files, personal machine paths, or `.local/` files are staged in Git
- [ ] UI or Windows runtime changes have been verified on a real Windows machine

## Licensing

By contributing to SleekLocal Press, you agree that your contributions are licensed under:
- **MIT License** for all Go code, Desktop UI, packaging scripts, and docs (`LICENSE`).
- **GPL-2.0-or-later** for WordPress helper MU-plugins (`internal/sites/muplugins.go`).
