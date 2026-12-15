package ipc

// AgentInstructions is sent in the MCP initialize response, printed verbatim by `slpress agent-guide`,
// and displayed live in SleekLocal Press Desktop's AI / MCP Connect panel.
// Kept concise (10-15 lines) to minimize per-turn AI agent token overhead.
const AgentInstructions = `SleekLocal Local WordPress Workspace Guide:
1. Never guess site slugs; call site_list first to see sites, URLs, versions, and protection flags.
2. Verify code/config changes live using site_request (guest or as_admin: true) — it returns HTTP status, key headers, latency, 8 KB body, and ONLY the new debug.log/PHP error lines produced by that request.
3. Long operations (>10s: site_create, site_clone, site_set_port, snapshot_save/restore, site_switch_runtime, site_core_update, site_export, blueprint_save, site_import_localwp) return { ok: true, job_id, status: "running", stage } immediately; poll job_status(job_id) until completed or failed.
4. Take a snapshot_save before risky edits; wp_cli automatically snapshots before risky writes (plugin/theme/option/search-replace/db).
5. Use db_query_readonly for SELECT-only DB inspection (5s timeout, 200 rows) and mail_list for emails caught by the built-in local SMTP catcher.
6. Sensitive values (user_pass, session_tokens, API keys/secrets/tokens) are redacted as «redacted» by default.
7. Protected sites (protected: true) refuse all mutating tools with PROTECTED_SITE_BLOCKED; there is no MCP tool to unprotect a site — ask the human to run ` + "`slpress protect <slug> off`" + ` in an interactive terminal.
8. Use plugin_mount/plugin_unmount for local plugin or theme folders (NTFS junctions; site_delete never touches external directories).
9. Every error returns { schema: 1, ok: false, code, message, hint, retryable } — follow the actionable hint to recover.`
