package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// ToolDef describes one MCP tool in tools/list.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strProp(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func boolProp(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
func intProp(desc string) map[string]any  { return map[string]any{"type": "integer", "description": desc} }
func strArrProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}
func strMapProp(desc string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": desc}
}

// AllTools returns the complete SleekLocal MCP tool catalog.
// Note: There is intentionally NO tool to turn site protection off.
func AllTools() []ToolDef {
	return []ToolDef{
		{
			Name:        "site_list",
			Description: "List all local WordPress sites with URLs, status, PHP/WP/DB versions, update badges, protection flags, RAM, and snapshot size.",
			InputSchema: objSchema(map[string]any{}),
		},
		{
			Name:        "site_status",
			Description: "Detailed site health: HTTP reachability, latency, versions, mounts, worker PIDs, and RAM.",
			InputSchema: objSchema(map[string]any{"slug": strProp("Site slug.")}, "slug"),
		},
		{
			Name:        "site_create",
			Description: "Create a fresh WordPress site (async: returns job_id immediately; poll job_status).",
			InputSchema: objSchema(map[string]any{
				"slug":        strProp("Site slug (^[a-z][a-z0-9-]{1,30}$)."),
				"db_mode":     strProp("Database engine: mariadb (default) or sqlite (Quick Sandbox)."),
				"php_version": strProp("PHP branch, e.g. 8.4 (default), 8.5, 8.3."),
				"blueprint":   strProp("Optional blueprint name to provision from."),
				"https":       boolProp("Enable https://<slug>.test domain (default true; falls back to localhost port if skipped). Set false for zero-UAC port mode."),
				"title":       strProp("Optional WordPress site title."),
			}, "slug"),
		},
		{
			Name:        "site_start",
			Description: "Start a site's supervised PHP-CGI pool, Caddy route, and shared MariaDB if needed.",
			InputSchema: objSchema(map[string]any{
				"slug":  strProp("Site slug."),
				"async": boolProp("If true, run in background and return job_id."),
			}, "slug"),
		},
		{
			Name:        "site_stop",
			Description: "Stop a site's PHP-CGI pool and Caddy route (stops shared MariaDB if no MariaDB sites remain).",
			InputSchema: objSchema(map[string]any{
				"slug":  strProp("Site slug."),
				"async": boolProp("If true, run in background and return job_id."),
			}, "slug"),
		},
		{
			Name:        "site_delete",
			Description: "Delete a site cleanly, unlinking mounted NTFS junctions only (refused if protected or if manual snapshots exist).",
			InputSchema: objSchema(map[string]any{"slug": strProp("Site slug.")}, "slug"),
		},
		{
			Name:        "site_clone",
			Description: "Clone a site to a new slug (recreating junctions + 3-pass ReplaceSiteURL). Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"source_slug": strProp("Source site slug."),
				"dest_slug":   strProp("Destination site slug."),
				"https":       boolProp("Enable https://<dest_slug>.test on cloned site (default true; falls back to localhost port if skipped)."),
			}, "source_slug", "dest_slug"),
		},
		{
			Name:        "site_set_port",
			Description: "Move a site to a new fixed port or 'auto' with auto-snapshot and 3-pass ReplaceSiteURL. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug": strProp("Site slug."),
				"port": strProp("Target port number (1024-65535) or 'auto'."),
			}, "slug", "port"),
		},
		{
			Name:        "site_export",
			Description: "Export a portable site .zip excluding sleek-*.php and NTFS junctions. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug":     strProp("Site slug."),
				"out_path": strProp("Optional destination .zip path."),
			}, "slug"),
		},
		{
			Name:        "site_import_localwp",
			Description: "Non-destructively import a LocalWP site folder with automatic rollback on failure. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"folder": strProp("Path to LocalWP site folder."),
				"slug":   strProp("Optional target site slug."),
				"https":  boolProp("Enable https://<slug>.test domain (default true; falls back to localhost port if skipped)."),
			}, "folder"),
		},
		{
			Name:        "blueprint_list",
			Description: "List saved reusable site blueprints.",
			InputSchema: objSchema(map[string]any{}),
		},
		{
			Name:        "blueprint_save",
			Description: "Save a site as a reusable blueprint (sanitize=true by default). Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug":     strProp("Source site slug."),
				"name":     strProp("Blueprint name."),
				"sanitize": boolProp("Strip non-admin users/orders/emails and reset admin password (default true)."),
			}, "slug", "name"),
		},
		{
			Name:        "blueprint_delete",
			Description: "Delete a saved blueprint.",
			InputSchema: objSchema(map[string]any{"name": strProp("Blueprint name.")}, "name"),
		},
		{
			Name:        "site_request",
			Description: "Test a running site via HTTP (guest or as_admin: true). Returns status, headers, latency, 8 KB body, and ONLY new debug.log/PHP error lines from this request.",
			InputSchema: objSchema(map[string]any{
				"slug":     strProp("Site slug."),
				"method":   strProp("HTTP method (default GET; protected sites allow GET/HEAD only)."),
				"path":     strProp("Request path starting with '/' (default '/')."),
				"body":     strProp("Optional request body."),
				"headers":  strMapProp("Optional HTTP request headers."),
				"as_admin": boolProp("If true, authenticate as site admin via internal single-use HMAC token."),
			}, "slug"),
		},
		{
			Name:        "wp_cli",
			Description: "Run WP-CLI against a site (no shell). Auto-snapshots before risky writes; redacts secret outputs by default; protected sites allow read-only commands only.",
			InputSchema: objSchema(map[string]any{
				"slug":  strProp("Site slug."),
				"args":  strArrProp("WP-CLI arguments, e.g. ['plugin', 'list', '--format=json']."),
				"async": boolProp("If true, run in background and return job_id."),
			}, "slug", "args"),
		},
		{
			Name:        "site_core_update",
			Description: "Update WordPress core to latest (or specified version) with automatic pre-update snapshot. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug":    strProp("Site slug (omit if all=true)."),
				"all":     boolProp("Update all unprotected sites."),
				"version": strProp("Optional target WP version (default 'latest')."),
			}),
		},
		{
			Name:        "site_switch_runtime",
			Description: "Switch php_version, wp_version, and/or db_version (MariaDB 11.4/11.8/12.3/10.11 or sqlite) with pre-switch snapshot. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug":        strProp("Site slug."),
				"php_version": strProp("Optional PHP branch (8.4, 8.5, 8.6, 8.3, 8.2, 8.1)."),
				"wp_version":  strProp("Optional WordPress version."),
				"db_version":  strProp("Optional DB version: 11.4, 11.8, 12.3, 10.11, or sqlite."),
			}, "slug"),
		},
		{
			Name:        "site_dev_toggles",
			Description: "Read or update WP_DEBUG, SCRIPT_DEBUG, WP_DEBUG_LOG, WP_DEBUG_DISPLAY, WP_ENVIRONMENT_TYPE, PHP limits (memory_limit, max_execution_time, upload_max_filesize, post_max_size, max_input_vars), reload_php, Xdebug, or Imagick.",
			InputSchema: objSchema(map[string]any{
				"slug":                strProp("Site slug."),
				"wp_debug":            boolProp("Set WP_DEBUG."),
				"wp_debug_log":        boolProp("Set WP_DEBUG_LOG."),
				"wp_debug_display":    boolProp("Set WP_DEBUG_DISPLAY."),
				"script_debug":        boolProp("Set SCRIPT_DEBUG."),
				"wp_environment_type": strProp("Set WP_ENVIRONMENT_TYPE (local, development, staging)."),
				"memory_limit":        strProp("Set PHP memory_limit (e.g. 256M, 512M)."),
				"max_execution_time":  intProp("Set PHP max_execution_time seconds."),
				"upload_max_filesize": strProp("Set PHP upload_max_filesize (e.g. 128M)."),
				"post_max_size":       strProp("Set PHP post_max_size (e.g. 128M, 256M, 512M, 1024M)."),
				"max_input_vars":      intProp("Set PHP max_input_vars (e.g. 3000, 5000, 10000)."),
				"reload_php":          boolProp("If true, gracefully restart this site's PHP-CGI workers to pick up php.ini edits."),
				"xdebug":              boolProp("Enable (true) or disable (false) on-demand Xdebug."),
				"imagick":             boolProp("Enable (true) or disable (false) on-demand ImageMagick (Imagick) PHP extension."),
			}, "slug"),
		},
		{
			Name:        "plugin_mount",
			Description: "Mount a local plugin or theme directory into a site via zero-Admin NTFS junction.",
			InputSchema: objSchema(map[string]any{
				"slug":      strProp("Site slug."),
				"local_dir": strProp("Absolute path to local plugin/theme directory."),
				"type":      strProp("Mount type: plugin (default) or theme."),
				"as_name":   strProp("Optional folder name inside wp-content/plugins or themes."),
			}, "slug", "local_dir"),
		},
		{
			Name:        "plugin_unmount",
			Description: "Unmount a mounted plugin/theme NTFS junction without touching the external source directory.",
			InputSchema: objSchema(map[string]any{
				"slug": strProp("Site slug."),
				"name": strProp("Mount name to unlink."),
			}, "slug", "name"),
		},
		{
			Name:        "snapshot_save",
			Description: "Save a manual database (and optional wp-content files) snapshot. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug":  strProp("Site slug."),
				"label": strProp("Snapshot label."),
				"files": boolProp("If true, also archive wp-content (excluding uploads/cache/junctions)."),
			}, "slug", "label"),
		},
		{
			Name:        "snapshot_list",
			Description: "List saved manual and automatic snapshots for a site.",
			InputSchema: objSchema(map[string]any{"slug": strProp("Site slug.")}, "slug"),
		},
		{
			Name:        "snapshot_restore",
			Description: "Restore a site's database (and files if included) from a snapshot. Async: returns job_id.",
			InputSchema: objSchema(map[string]any{
				"slug": strProp("Site slug."),
				"id":   strProp("Snapshot ID from snapshot_list."),
			}, "slug", "id"),
		},
		{
			Name:        "snapshot_delete",
			Description: "Delete a saved snapshot.",
			InputSchema: objSchema(map[string]any{
				"slug": strProp("Site slug."),
				"id":   strProp("Snapshot ID."),
			}, "slug", "id"),
		},
		{
			Name:        "site_preview_tunnel",
			Description: "Start or stop an optional hardened cloudflared preview link (refused on protected sites).",
			InputSchema: objSchema(map[string]any{
				"slug":    strProp("Site slug."),
				"action":  strProp("Action: start or stop."),
				"ttl":     strProp("Optional TTL duration (default 2h)."),
				"no_auth": boolProp("Disable default HTTP Basic Auth (for webhook testing only)."),
			}, "slug", "action"),
		},
		{
			Name:        "logs_tail",
			Description: "Tail debug.log, php-error.log, or caddy-error.log with optional severity filter and default secret redaction.",
			InputSchema: objSchema(map[string]any{
				"slug":     strProp("Site slug."),
				"source":   strProp("Log source: debug, php, caddy, or all (default)."),
				"tail":     intProp("Number of lines to return (default 50, max 1000)."),
				"severity": strProp("Optional severity filter: fatal, error, warning, notice, all."),
			}, "slug"),
		},
		{
			Name:        "mail_list",
			Description: "List captured local emails sent by a site via the built-in SMTP catcher.",
			InputSchema: objSchema(map[string]any{
				"slug":         strProp("Site slug."),
				"limit":        intProp("Max emails to return (default 50)."),
				"include_body": boolProp("Include plain text and HTML bodies (default false)."),
			}, "slug"),
		},
		{
			Name:        "mail_clear",
			Description: "Clear all captured local emails for a site (refused if protected).",
			InputSchema: objSchema(map[string]any{"slug": strProp("Site slug.")}, "slug"),
		},
		{
			Name:        "db_query_readonly",
			Description: "Execute a read-only SELECT query (5s timeout, 200 rows max) with default secret redaction.",
			InputSchema: objSchema(map[string]any{
				"slug":  strProp("Site slug."),
				"sql":   strProp("Single read-only SELECT/SHOW/DESCRIBE/EXPLAIN query."),
				"limit": intProp("Max rows to return (default/max 200)."),
			}, "slug", "sql"),
		},
		{
			Name:        "site_login_url",
			Description: "Generate a 60-second single-use local-only auto-login URL for WordPress admin.",
			InputSchema: objSchema(map[string]any{
				"slug": strProp("Site slug."),
				"user": strProp("Optional WordPress username (default site admin)."),
			}, "slug"),
		},
		{
			Name:        "job_status",
			Description: "Inspect status, progress stage, and final result or error of an async background job.",
			InputSchema: objSchema(map[string]any{"job_id": strProp("Job ID returned by an async tool.")}, "job_id"),
		},
		{
			Name:        "job_list",
			Description: "List recent async background jobs, optionally filtered by site_slug or status.",
			InputSchema: objSchema(map[string]any{
				"site_slug": strProp("Optional site slug filter."),
				"status":    strProp("Optional status filter: running, completed, failed."),
				"limit":     intProp("Max jobs to return (default 50)."),
			}),
		},
	}
}

func (s *Server) dispatchTool(ctx context.Context, name string, rawArgs json.RawMessage) (any, *ipc.JobInfo, error) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}

	switch name {
	case "site_list":
		var out []ipc.SiteSummary
		if err := s.caller.Call(ctx, ipc.OpSiteList, nil, &out); err != nil {
			return nil, nil, err
		}
		return map[string]any{"sites": out, "count": len(out)}, nil, nil

	case "site_status":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteDetail
		if err := s.caller.Call(ctx, ipc.OpSiteStatus, ipc.SiteSlugParams{Slug: a.Slug}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_create":
		var a struct {
			Slug       string `json:"slug"`
			DBMode     string `json:"db_mode"`
			PHPVersion string `json:"php_version"`
			Blueprint  string `json:"blueprint"`
			HTTPS      *bool  `json:"https"`
			Title      string `json:"title"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		useHTTPS := true
		if a.HTTPS != nil {
			useHTTPS = *a.HTTPS
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteCreate, ipc.SiteCreateParams{
			Slug:       a.Slug,
			DBMode:     a.DBMode,
			PHPVersion: a.PHPVersion,
			Blueprint:  a.Blueprint,
			HTTPS:      useHTTPS,
			PortOnly:   !useHTTPS,
			Title:      a.Title,
			Async:      true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_start":
		var a struct {
			Slug  string `json:"slug"`
			Async bool   `json:"async"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		if a.Async {
			var job ipc.JobInfo
			if err := s.caller.Call(ctx, ipc.OpSiteStart, ipc.SiteSlugParams{Slug: a.Slug, Async: true}, &job); err != nil {
				return nil, nil, err
			}
			return job, &job, nil
		}
		var out ipc.SiteActionResult
		if err := s.caller.Call(ctx, ipc.OpSiteStart, ipc.SiteSlugParams{Slug: a.Slug}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_stop":
		var a struct {
			Slug  string `json:"slug"`
			Async bool   `json:"async"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		if a.Async {
			var job ipc.JobInfo
			if err := s.caller.Call(ctx, ipc.OpSiteStop, ipc.SiteSlugParams{Slug: a.Slug, Async: true}, &job); err != nil {
				return nil, nil, err
			}
			return job, &job, nil
		}
		var out ipc.SiteActionResult
		if err := s.caller.Call(ctx, ipc.OpSiteStop, ipc.SiteSlugParams{Slug: a.Slug}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_delete":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteDeleteResult
		// MCP NEVER sets ConfirmManualSnapshots=true; sites with manual snapshots require human confirmation.
		if err := s.caller.Call(ctx, ipc.OpSiteDelete, ipc.SiteSlugParams{Slug: a.Slug, ConfirmManualSnapshots: false}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_clone":
		var a struct {
			SourceSlug string `json:"source_slug"`
			DestSlug   string `json:"dest_slug"`
			HTTPS      *bool  `json:"https"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		useHTTPS := true
		if a.HTTPS != nil {
			useHTTPS = *a.HTTPS
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteClone, ipc.SiteCloneParams{
			SourceSlug: a.SourceSlug,
			DestSlug:   a.DestSlug,
			HTTPS:      useHTTPS,
			PortOnly:   !useHTTPS,
			Async:      true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_set_port":
		var a struct {
			Slug string `json:"slug"`
			Port any    `json:"port"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		portStr := ""
		switch v := a.Port.(type) {
		case string:
			portStr = strings.TrimSpace(v)
		case float64:
			portStr = strconv.Itoa(int(v))
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSitePort, ipc.SitePortParams{
			Slug:    a.Slug,
			NewPort: portStr,
			Async:   true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_request":
		var p ipc.SiteRequestParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteRequestResult
		if err := s.caller.Call(ctx, ipc.OpSiteRequest, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "wp_cli":
		var a struct {
			Slug  string   `json:"slug"`
			Args  []string `json:"args"`
			Async bool     `json:"async"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		params := ipc.SiteWPParams{
			Slug:    a.Slug,
			Args:    a.Args,
			Async:   a.Async,
			FromMCP: true,
		}
		if a.Async {
			var job ipc.JobInfo
			if err := s.caller.Call(ctx, ipc.OpSiteWP, params, &job); err != nil {
				return nil, nil, err
			}
			return job, &job, nil
		}
		var out ipc.SiteWPResult
		if err := s.caller.Call(ctx, ipc.OpSiteWP, params, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_core_update":
		var a struct {
			Slug    string `json:"slug"`
			All     bool   `json:"all"`
			Version string `json:"version"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteCoreUpdate, ipc.SiteCoreUpdateParams{
			Slug:    a.Slug,
			All:     a.All,
			Version: a.Version,
			Async:   true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_switch_runtime":
		var a struct {
			Slug       string `json:"slug"`
			PHPVersion string `json:"php_version"`
			WPVersion  string `json:"wp_version"`
			DBVersion  string `json:"db_version"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteSwitchRuntime, ipc.SiteSwitchRuntimeParams{
			Slug:       a.Slug,
			PHPVersion: a.PHPVersion,
			WPVersion:  a.WPVersion,
			DBVersion:  a.DBVersion,
			Async:      true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_dev_toggles":
		var a struct {
			Slug              string  `json:"slug"`
			WPDebug           *bool   `json:"wp_debug"`
			WPDebugLog        *bool   `json:"wp_debug_log"`
			WPDebugDisplay    *bool   `json:"wp_debug_display"`
			ScriptDebug       *bool   `json:"script_debug"`
			WPEnvironmentType *string `json:"wp_environment_type"`
			MemoryLimit       *string `json:"memory_limit"`
			MaxExecutionTime  *int    `json:"max_execution_time"`
			UploadMaxFilesize *string `json:"upload_max_filesize"`
			PostMaxSize       *string `json:"post_max_size"`
			MaxInputVars      *int    `json:"max_input_vars"`
			ReloadPHP         bool    `json:"reload_php"`
			Xdebug            *bool   `json:"xdebug"`
			Imagick           *bool   `json:"imagick"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var cfgRes ipc.SiteConfigResult
		err := s.caller.Call(ctx, ipc.OpSiteConfig, ipc.SiteConfigParams{
			Slug:              a.Slug,
			WPDebug:           a.WPDebug,
			WPDebugLog:        a.WPDebugLog,
			WPDebugDisplay:    a.WPDebugDisplay,
			ScriptDebug:       a.ScriptDebug,
			WPEnvironmentType: a.WPEnvironmentType,
			MemoryLimit:       a.MemoryLimit,
			MaxExecutionTime:  a.MaxExecutionTime,
			UploadMaxFilesize: a.UploadMaxFilesize,
			PostMaxSize:       a.PostMaxSize,
			MaxInputVars:      a.MaxInputVars,
			ReloadPHP:         a.ReloadPHP,
		}, &cfgRes)
		if err != nil {
			return nil, nil, err
		}
		if a.Xdebug != nil {
			action := "off"
			if *a.Xdebug {
				action = "on"
			}
			var xdRes ipc.SiteXdebugResult
			if xErr := s.caller.Call(ctx, ipc.OpSiteXdebug, ipc.SiteXdebugParams{Slug: a.Slug, Action: action}, &xdRes); xErr != nil {
				return nil, nil, xErr
			}
			cfgRes.XdebugEnabled = xdRes.Enabled
			if xdRes.Restarted {
				cfgRes.PHPRestarted = true
			}
		}
		if a.Imagick != nil {
			action := "off"
			if *a.Imagick {
				action = "on"
			}
			var imRes ipc.SiteImagickResult
			if iErr := s.caller.Call(ctx, ipc.OpSiteImagick, ipc.SiteImagickParams{Slug: a.Slug, Action: action}, &imRes); iErr != nil {
				return nil, nil, iErr
			}
			cfgRes.ImagickEnabled = imRes.Enabled
			if imRes.Restarted {
				cfgRes.PHPRestarted = true
			}
		}
		return cfgRes, nil, nil

	case "plugin_mount":
		var p ipc.SiteMountParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteMountResult
		if err := s.caller.Call(ctx, ipc.OpSiteMount, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "plugin_unmount":
		var p ipc.SiteUnmountParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteMountResult
		if err := s.caller.Call(ctx, ipc.OpSiteUnmount, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "snapshot_save":
		var a struct {
			Slug  string `json:"slug"`
			Label string `json:"label"`
			Files bool   `json:"files"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSnapshotSave, ipc.SnapshotSaveParams{
			Slug:         a.Slug,
			Label:        a.Label,
			IncludeFiles: a.Files,
			Async:        true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "snapshot_list":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.SnapshotListResult
		if err := s.caller.Call(ctx, ipc.OpSnapshotList, ipc.SiteSlugParams{Slug: a.Slug}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "snapshot_restore":
		var a struct {
			Slug string `json:"slug"`
			ID   string `json:"id"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSnapshotRestore, ipc.SnapshotIDParams{
			Slug:  a.Slug,
			ID:    a.ID,
			Async: true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "snapshot_delete":
		var a struct {
			Slug string `json:"slug"`
			ID   string `json:"id"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.SnapshotActionResult
		if err := s.caller.Call(ctx, ipc.OpSnapshotDelete, ipc.SnapshotIDParams{Slug: a.Slug, ID: a.ID}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "logs_tail":
		var p ipc.SiteLogsParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteLogsResult
		if err := s.caller.Call(ctx, ipc.OpSiteLogs, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "mail_list":
		var p ipc.MailListParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.MailListResult
		if err := s.caller.Call(ctx, ipc.OpMailList, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "mail_clear":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.MailClearResult
		if err := s.caller.Call(ctx, ipc.OpMailClear, ipc.SiteSlugParams{Slug: a.Slug}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "db_query_readonly":
		var p ipc.SiteDBQueryParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteDBQueryResult
		if err := s.caller.Call(ctx, ipc.OpSiteDBQuery, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_login_url":
		var p ipc.SiteLoginURLParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.SiteLoginURLResult
		if err := s.caller.Call(ctx, ipc.OpSiteLoginURL, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "job_status":
		var p ipc.JobStatusParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.JobInfo
		if err := s.caller.Call(ctx, ipc.OpJobStatus, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "job_list":
		var p ipc.JobListParams
		if err := decodeArgs(rawArgs, &p); err != nil {
			return nil, nil, err
		}
		var out ipc.JobListResult
		if err := s.caller.Call(ctx, ipc.OpJobList, p, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_export":
		var a struct {
			Slug    string `json:"slug"`
			OutPath string `json:"out_path"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteExport, ipc.SiteExportParams{
			Slug:    a.Slug,
			OutPath: a.OutPath,
			Async:   true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "site_import_localwp":
		var a struct {
			Folder string `json:"folder"`
			Slug   string `json:"slug"`
			HTTPS  *bool  `json:"https"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		useHTTPS := true
		if a.HTTPS != nil {
			useHTTPS = *a.HTTPS
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpSiteImportLocalWP, ipc.SiteImportLocalWPParams{
			Folder:   a.Folder,
			Slug:     a.Slug,
			HTTPS:    useHTTPS,
			PortOnly: !useHTTPS,
			Async:    true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "blueprint_list":
		var out ipc.BlueprintListResult
		if err := s.caller.Call(ctx, ipc.OpBlueprintList, nil, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "blueprint_save":
		var a struct {
			Slug     string `json:"slug"`
			Name     string `json:"name"`
			Sanitize *bool  `json:"sanitize"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		sanitize := true
		if a.Sanitize != nil {
			sanitize = *a.Sanitize
		}
		var job ipc.JobInfo
		err := s.caller.Call(ctx, ipc.OpBlueprintSave, ipc.BlueprintSaveParams{
			Slug:     a.Slug,
			Name:     a.Name,
			Sanitize: sanitize,
			Async:    true,
		}, &job)
		if err != nil {
			return nil, nil, err
		}
		return job, &job, nil

	case "blueprint_delete":
		var a struct {
			Name string `json:"name"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		var out ipc.BlueprintDeleteResult
		if err := s.caller.Call(ctx, ipc.OpBlueprintDelete, ipc.BlueprintDeleteParams{Name: a.Name}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	case "site_preview_tunnel":
		var a struct {
			Slug   string `json:"slug"`
			Action string `json:"action"`
			TTL    string `json:"ttl"`
			NoAuth bool   `json:"no_auth"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return nil, nil, err
		}
		if a.NoAuth && (strings.EqualFold(strings.TrimSpace(a.Action), "start") || strings.TrimSpace(a.Action) == "") {
			return nil, nil, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"MCP agents cannot start a --no-auth (unauthenticated) public preview tunnel without explicit human confirmation.",
				fmt.Sprintf("Omit no_auth (default HTTP Basic Auth) or ask the user to run `slpress share %s start --no-auth` interactively.", a.Slug),
				false,
			)
		}
		var out ipc.SiteShareResult
		// MCP NEVER sets ConfirmCustomerData=true or ConfirmNoAuth=true; both require explicit human confirmation.
		if err := s.caller.Call(ctx, ipc.OpSiteShare, ipc.SiteShareParams{
			Slug:                a.Slug,
			Action:              a.Action,
			TTL:                 a.TTL,
			NoAuth:              false,
			ConfirmNoAuth:       false,
			ConfirmCustomerData: false,
		}, &out); err != nil {
			return nil, nil, err
		}
		return out, nil, nil

	default:
		return nil, nil, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unknown MCP tool %q.", name),
			"Call tools/list to inspect supported SleekLocal MCP tools.",
			false,
		)
	}
}

func decodeArgs(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid tool arguments: %v", err),
			"Match the JSON schema returned by tools/list.",
			false,
		)
	}
	return nil
}
