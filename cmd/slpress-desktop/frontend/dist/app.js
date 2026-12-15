// SleekLocal Press Desktop UI — Pure Vanilla ES2022 Thin Client over Wails v2 Named Pipe Bridge.
(() => {
  "use strict";

  const api = () => window.go.main.App;

  const state = {
    view: "sites", // "setup" | "sites" (empty state) | "create" | "creating" | "detail" | "mcp" | "tools"
    previousView: "sites",
    selectedSlug: null,
    detailTab: "overview", // overview | snapshots | logs | mail | mounts | dev | share
    toolsTab: "general", // general | import | runtimes | cli
    toolsLoading: false,
    tabLoading: null,
    tabCounts: { snapshots: null, mail: null },
    searchQuery: "",
    searchVisible: false,
    collapsedGroups: new Set(JSON.parse(localStorage.getItem("sleek_collapsed_groups") || "[]")),
    appInfo: null,
    theme: "system",
    daemon: null,
    daemonOffline: false,
    daemonError: null,
    cliStatus: null,
    workspacePrefs: null,
    sites: [],
    siteDetail: null,
    siteConfig: null,
    devDirty: false,
    dbCreds: null,
    dbPasswordRevealed: false,
    snapshots: null,
    logs: null,
    logSource: "debug",
    logSeverity: "all",
    logTail: 100,
    logFilter: "",
    logAutoRefresh: false,
    logFollowLatest: true,
    mail: null,
    selectedMailId: null,
    mailBodyMode: "html",
    shareState: null,
    lastShareCreds: null,
    shareStarting: false,
    domainSwitching: false,
    imagickBusy: false,
    xdebugBusy: false,
    runtimes: null,
    blueprints: [],
    mcpInfo: null,
    mcpActiveClient: "antigravity",
    mcpGuideOpen: false,
    updateStatus: null,
    updateBannerDismissed: false,
    gcResult: null,
    jobs: [],
    activeJobs: new Map(),
    busyActions: new Set(),
    lastImportWarning: "",
    lastLaunchJSON: "",
    lastSanitizeSummary: null,
    setupState: {
      jobId: null,
      startedAt: 0,
      progress: 5,
      completed: false,
      error: null,
    },
    createForm: {
      slug: "",
      dbMode: "mariadb",
      phpVersion: "8.4",
      blueprint: "",
      group: "",
      adminUser: "admin",
      adminPass: "",
      adminEmail: "",
      https: true,
      advancedOpen: false,
    },
    creatingSite: null,
  };

  let logTimer = null;
  let pollTimer = null;
  let jobTimer = null;
  let jobPollingInFlight = false;
  let elapsedTicker = null;
  let detailLoadSeq = 0;
  let themeReqId = 0;
  let modalLocked = false;
  let modalOpenerEl = null;

  // --- Crisp Inline SVG Icons (14px / 12px Lucide-style stroke) ---
  const ICONS = {
    plus: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><path d="M8 3.25v9.5M3.25 8h9.5"/></svg>`,
    play: `<svg viewBox="0 0 16 16" width="13" height="13" fill="currentColor"><path d="M4.5 3.4a.75.75 0 011.13-.65l7.2 4.6a.75.75 0 010 1.3l-7.2 4.6A.75.75 0 014.5 12.6V3.4z"/></svg>`,
    stop: `<svg viewBox="0 0 16 16" width="12" height="12" fill="currentColor"><rect x="3.5" y="3.5" width="9" height="9" rx="1.6"/></svg>`,
    lock: `<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="3.2" y="7.2" width="9.6" height="6.6" rx="1.5"/><path d="M5.4 7.2V5.3a2.6 2.6 0 015.2 0v1.9"/></svg>`,
    unlock: `<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="3.2" y="7.2" width="9.6" height="6.6" rx="1.5"/><path d="M5.4 7.2V5.2a2.6 2.6 0 014.9-1.2"/></svg>`,
    padlock: `<svg class="url-pill-lock" viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3.2" y="7.2" width="9.6" height="6.6" rx="1.5"/><path d="M5.4 7.2V5.3a2.6 2.6 0 015.2 0v1.9"/></svg>`,
    globe: `<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.5"><circle cx="8" cy="8" r="5.5"/><path d="M2.6 8h10.8M8 2.5a8.5 8.5 0 010 11M8 2.5a8.5 8.5 0 000 11"/></svg>`,
    wpAdmin: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="2.2" y="2.6" width="11.6" height="10.8" rx="1.8"/><path d="M2.2 5.8h11.6M6 5.8v7.6"/></svg>`,
    database: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><ellipse cx="8" cy="4" rx="5" ry="2"/><path d="M3 4v4c0 1.1 2.24 2 5 2s5-.9 5-2V4"/><path d="M3 8v4c0 1.1 2.24 2 5 2s5-.9 5-2V8"/></svg>`,
    folder: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M2.2 4.3a1.3 1.3 0 011.3-1.3h3l1.3 1.5h4.7a1.3 1.3 0 011.3 1.3v5.9a1.3 1.3 0 01-1.3 1.3h-9a1.3 1.3 0 01-1.3-1.3V4.3z"/></svg>`,
    refresh: `<svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M13.2 8A5.2 5.2 0 1111.7 4.3"/><path d="M13.3 2.7v2.6h-2.6"/></svg>`,
    copy: `<svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><rect x="5.5" y="5.5" width="8" height="8" rx="1.4"/><path d="M3.8 10.5H3.3A1.3 1.3 0 012 9.2V3.3A1.3 1.3 0 013.3 2h5.9a1.3 1.3 0 011.3 1.3v.5"/></svg>`,
    fileCode: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M9.5 2H4.2A1.2 1.2 0 003 3.2v9.6A1.2 1.2 0 004.2 14h7.6a1.2 1.2 0 001.2-1.2V5.5L9.5 2z"/><path d="M9.5 2v3.5H13"/><path d="M6.3 9l-1.3 1.2 1.3 1.2M9.7 9l1.3 1.2-1.3 1.2"/></svg>`,
    terminal: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><rect x="1.8" y="2.6" width="12.4" height="10.8" rx="1.8"/><path d="M4.6 6.2L6.8 8l-2.2 1.8M8 10h3.2"/></svg>`,
    codeEditor: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M5.2 4.5L2 8l3.2 3.5M10.8 4.5L14 8l-3.2 3.5M9.3 3.2L6.7 12.8"/></svg>`,
    tag: `<svg viewBox="0 0 16 16" width="12.5" height="12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2.5 8.5V3.7A1.2 1.2 0 013.7 2.5h4.8l5 5a1.2 1.2 0 010 1.7l-4.3 4.3a1.2 1.2 0 01-1.7 0l-5-5z"/><circle cx="5.7" cy="5.7" r="0.9" fill="currentColor"/></svg>`,
    sparkles: `<svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.2l1.2 3.6 3.6 1.2-3.6 1.2L8 11.8 6.8 8.2 3.2 7l3.6-1.2L8 2.2z"/><path d="M12.6 10.6l.5 1.4 1.4.5-1.4.5-.5 1.4-.5-1.4-1.4-.5 1.4-.5.5-1.4z"/></svg>`,
    chevronDown: `<svg class="site-group-chev" viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4.2 6.2L8 10l3.8-3.8"/></svg>`,
    download: `<svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.5v7.5M5 7.4L8 10.4l3-3M2.5 12.8h11"/></svg>`,
    close: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><path d="M4 4l8 8M12 4l-8 8"/></svg>`,
    check: `<svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 8.4l3.1 3.1L12.8 4.8"/></svg>`,
    checkCircle: `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="6"/><path d="M5.4 8.2l1.8 1.8 3.5-3.7"/></svg>`,
    infoCircle: `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="6"/><path d="M8 7.3v3.4"/><circle cx="8" cy="5.1" r="0.6" fill="currentColor"/></svg>`,
    alertTriangle: `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.4L14 13H2L8 2.4z"/><path d="M8 6.4v3"/><circle cx="8" cy="11.2" r="0.55" fill="currentColor"/></svg>`,
    xCircle: `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="6"/><path d="M6 6l4 4M10 6l-4 4"/></svg>`,
    search: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><circle cx="7.2" cy="7.2" r="4.5"/><path d="M10.7 10.7L13.8 13.8"/></svg>`,
    arrowLeft: `<svg viewBox="0 0 16 16" width="13.5" height="13.5" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M10.5 3.5L6 8l4.5 4.5"/></svg>`,
    shield: `<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.1l5 2v3.7c0 3.1-2.1 5.4-5 6.3-2.9-.9-5-3.2-5-6.3V4.1l5-2z"/></svg>`,
    server: `<svg viewBox="0 0 20 20" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3.5" width="14" height="5.5" rx="1.6"/><rect x="3" y="11" width="14" height="5.5" rx="1.6"/><circle cx="6.2" cy="6.25" r="0.8" fill="currentColor"/><circle cx="6.2" cy="13.75" r="0.8" fill="currentColor"/></svg>`,
  };

  // --- Utilities ---
  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function fmtBytes(bytes) {
    const n = Number(bytes || 0);
    if (n <= 0) return "0 B";
    const units = ["B", "KB", "MB", "GB"];
    let i = 0;
    let v = n;
    while (v >= 1024 && i < units.length - 1) {
      v /= 1024;
      i++;
    }
    return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
  }

  function fmtMB(mb) {
    const n = Number(mb || 0);
    if (n <= 0) return "0 MB";
    if (n < 0.1) return `${Math.max(1, Math.round(n * 1024))} KB`;
    if (n >= 10) return `${Math.round(n)} MB`;
    return `${n.toFixed(1)} MB`;
  }

  function fmtMBDetailed(mb) {
    const n = Number(mb || 0);
    if (n <= 0) return "0 MB";
    if (n < 0.1) return `${Math.max(1, Math.round(n * 1024))} KB`;
    return `${n.toFixed(1)} MB`;
  }

  function fmtDuration(ms) {
    const n = Number(ms || 0);
    if (n <= 0) return "";
    if (n < 1000) return "in under 1s";
    const secs = n / 1000;
    if (secs < 60) return `in ${secs.toFixed(1)}s`;
    const m = Math.floor(secs / 60);
    const s = Math.round(secs % 60);
    return `in ${m}m ${s}s`;
  }

  function fmtDateTime(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return String(iso);
    const now = new Date();
    const sameDay =
      d.getFullYear() === now.getFullYear() &&
      d.getMonth() === now.getMonth() &&
      d.getDate() === now.getDate();
    const yest = new Date(now);
    yest.setDate(now.getDate() - 1);
    const isYesterday =
      d.getFullYear() === yest.getFullYear() &&
      d.getMonth() === yest.getMonth() &&
      d.getDate() === yest.getDate();
    const timeStr = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" }).format(d);
    if (sameDay) return `Today, ${timeStr}`;
    if (isYesterday) return `Yesterday, ${timeStr}`;
    const dateStr = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" }).format(d);
    return `${dateStr}, ${timeStr}`;
  }

  function fmtRelativeExpiry(iso) {
    if (!iso) return "";
    const ts = Date.parse(iso);
    if (Number.isNaN(ts)) return fmtDateTime(iso);
    const diffMs = ts - Date.now();
    if (diffMs <= 0) return "Expired";
    const mins = Math.round(diffMs / 60000);
    if (mins < 60) return `Expires in ${mins}m`;
    const h = Math.floor(mins / 60);
    const m = mins % 60;
    return m > 0 ? `Expires in ${h}h ${m}m` : `Expires in ${h}h`;
  }

  function fmtDownloadProgress(downloaded, total, bps) {
    const dl = Number(downloaded || 0);
    const tot = Number(total || 0);
    const speed = Number(bps || 0);
    const fmtMBNum = (b) => (b / (1024 * 1024)).toFixed(1);
    const fmtSpeed = (s) => {
      if (s <= 0) return "";
      if (s >= 1024 * 1024) return `${(s / (1024 * 1024)).toFixed(1)} MB/s`;
      return `${Math.max(1, Math.round(s / 1024))} KB/s`;
    };
    const sp = fmtSpeed(speed);
    if (tot > 0 && dl >= 0) {
      const part = `${fmtMBNum(dl)} / ${fmtMBNum(tot)} MB`;
      return sp ? `${part} · ${sp}` : part;
    }
    if (dl > 0) {
      const part = `${fmtBytes(dl)}`;
      return sp ? `${part} · ${sp}` : part;
    }
    return "Downloading…";
  }

  function titleCase(str) {
    const s = String(str || "").trim();
    if (!s) return "";
    return s.charAt(0).toUpperCase() + s.slice(1).toLowerCase();
  }

  // Shared zero-dead-click button helper: disables control, renders inline spinner + present-participle label,
  // and always restores cleanly in finally (fixing stuck-label bugs on error).
  async function withButtonBusy(btn, busyLabel, fn, opts = {}) {
    if (!btn) return await fn();
    if (btn.dataset.busy === "1") return;
    const origHTML = btn.innerHTML;
    const origDisabled = btn.disabled;
    btn.dataset.busy = "1";
    btn.disabled = true;
    btn.innerHTML = `<span class="mini-spinner"></span><span>${esc(busyLabel)}</span>`;
    try {
      return await fn();
    } finally {
      delete btn.dataset.busy;
      if (document.body.contains(btn)) {
        btn.innerHTML = origHTML;
        btn.disabled = typeof opts.keepDisabled === "function" ? !!opts.keepDisabled() : origDisabled;
      }
    }
  }

  function flashCopied(btn, ms = 1800) {
    if (!btn || btn.dataset.busy === "1") return;
    if (!btn.dataset.origHtml) btn.dataset.origHtml = btn.innerHTML;
    btn.innerHTML = `${ICONS.check}<span>Copied</span>`;
    clearTimeout(btn._copyFlashTimer);
    btn._copyFlashTimer = setTimeout(() => {
      if (document.body.contains(btn) && btn.dataset.origHtml && btn.dataset.busy !== "1") {
        btn.innerHTML = btn.dataset.origHtml;
      }
    }, ms);
  }

  function toast(message, kind = "info", hint = "", opts = {}) {
    const stack = document.getElementById("toastStack");
    if (!stack) return;
    // Cap visible toast stack at 4 to prevent overlapping controls.
    while (stack.children.length >= 4) {
      stack.firstElementChild.remove();
    }
    const normKind = ["success", "error", "warning", "info"].includes(kind) ? kind : "info";
    const iconSvg =
      normKind === "success"
        ? ICONS.checkCircle
        : normKind === "error"
          ? ICONS.xCircle
          : normKind === "warning"
            ? ICONS.alertTriangle
            : ICONS.infoCircle;

    const el = document.createElement("div");
    el.className = `toast toast-${normKind}`;
    if (normKind === "error" || normKind === "warning") {
      el.setAttribute("role", "alert");
    }
    el.innerHTML = `
      <span class="toast-icon" aria-hidden="true">${iconSvg}</span>
      <div class="toast-body">
        <div class="toast-title">${esc(message)}</div>
        ${hint ? `<div class="toast-hint">${esc(hint)}</div>` : ""}
        ${opts.refCode ? `<div class="toast-ref">Ref: ${esc(opts.refCode)}</div>` : ""}
        ${opts.action ? `<div class="toast-actions"><button type="button" class="toast-action-btn">${esc(opts.action.label)}</button></div>` : ""}
      </div>
      <button type="button" class="toast-close" aria-label="Dismiss notification">${ICONS.close}</button>
    `;
    stack.appendChild(el);

    const dismiss = () => {
      if (el._dismissed) return;
      el._dismissed = true;
      clearTimeout(el._timer);
      el.style.opacity = "0";
      el.style.transform = "translateY(4px)";
      setTimeout(() => el.remove(), 200);
    };

    el.querySelector(".toast-close").onclick = dismiss;
    if (opts.action && typeof opts.action.onClick === "function") {
      el.querySelector(".toast-action-btn").onclick = () => {
        dismiss();
        opts.action.onClick();
      };
    }

    const persistent = opts.persistent === true || (normKind === "error" && opts.persistent !== false && opts.duration === 0);
    const defaultMs = normKind === "error" ? 12000 : normKind === "warning" ? 8000 : 5500;
    let remaining = typeof opts.duration === "number" ? opts.duration : defaultMs;
    let startedAt = Date.now();

    const startTimer = () => {
      if (persistent || remaining <= 0) return;
      startedAt = Date.now();
      clearTimeout(el._timer);
      el._timer = setTimeout(dismiss, remaining);
    };
    const pauseTimer = () => {
      if (persistent) return;
      clearTimeout(el._timer);
      remaining = Math.max(1200, remaining - (Date.now() - startedAt));
    };

    el.addEventListener("mouseenter", pauseTimer);
    el.addEventListener("focusin", pauseTimer);
    el.addEventListener("mouseleave", startTimer);
    el.addEventListener("focusout", startTimer);
    startTimer();
  }

  async function copyText(text, label = "Copied to clipboard", triggerBtn = null) {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      const ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    if (triggerBtn) flashCopied(triggerBtn);
    toast(label, "success");
  }

  const FRIENDLY_ERROR_TITLES = {
    PROTECTED_SITE_BLOCKED: "This site is AI Locked",
    SITE_BUSY: "Another action is still running on this site",
    DAEMON_UNREACHABLE: "SleekLocal Press's background service is offline",
    TIMEOUT: "That took longer than expected",
    PORT_IN_USE: "That local port is already in use",
    OFFLINE: "Could not download required files",
    INVALID_SLUG: "Please choose a different site name",
    SITE_NOT_FOUND: "Site not found",
    CHECKSUM_MISMATCH: "Downloaded file failed verification",
    HUMAN_CONFIRM_REQUIRED: "Confirmation required",
    RUNTIME_MISSING: "Required tool is not installed yet",
  };

  function friendlyApiError(err, fallback = "Something went wrong") {
    if (!err) return { title: fallback, hint: "", code: "" };
    const code = String(err.code || "").trim();
    const rawMsg = String(err.message || "").trim();
    const headline = FRIENDLY_ERROR_TITLES[code];
    let title = rawMsg || headline || fallback;
    let hint = String(err.hint || "").trim();
    if (headline && rawMsg && !rawMsg.toLowerCase().includes(headline.toLowerCase())) {
      hint = hint ? `${rawMsg} — ${hint}` : rawMsg;
      title = headline;
    }
    return { title, hint, code };
  }

  function showApiError(res, fallback = "Something went wrong") {
    const err = res && res.error;
    if (!err) {
      toast(fallback, "error");
      return;
    }
    const f = friendlyApiError(err, fallback);
    toast(f.title, "error", f.hint, { refCode: f.code });
  }

  async function openExternalURL(url) {
    if (!url) return;
    const r = await api().OpenURL(url);
    if (!r.ok) showApiError(r, "Could not open link in browser");
  }

  async function openLocalFolder(path) {
    if (!path) return;
    const r = await api().OpenFolder(path);
    if (!r.ok) showApiError(r, "Could not open folder in File Explorer");
  }

  // Inject slim custom scrollbar + theme-aware base CSS into HTML email preview srcdoc
  function buildMailSrcdoc(rawHtml) {
    const isDark = document.documentElement.dataset.theme === "dark";
    const thumb = isDark ? "rgba(255, 255, 255, 0.18)" : "rgba(23, 23, 23, 0.18)";
    const thumbHover = isDark ? "rgba(255, 255, 255, 0.32)" : "rgba(23, 23, 23, 0.34)";
    const bg = isDark ? "#10151d" : "#ffffff";
    const fg = isDark ? "#e2e8f0" : "#171717";
    const link = isDark ? "#2dd4bf" : "#0f766e";
    const border = isDark ? "rgba(255,255,255,0.10)" : "#e4e4e4";

    const injectedStyle = `<style id="sleek-mail-theme">
      :root { color-scheme: ${isDark ? "dark" : "light"}; }
      * { box-sizing: border-box; }
      *::-webkit-scrollbar { width: 6px; height: 6px; }
      *::-webkit-scrollbar-button { display: none; width: 0; height: 0; }
      *::-webkit-scrollbar-track { background: transparent; }
      *::-webkit-scrollbar-thumb { background: ${thumb}; border-radius: 999px; }
      *::-webkit-scrollbar-thumb:hover { background: ${thumbHover}; }
      *::-webkit-scrollbar-corner { background: transparent; }
      html, body {
        margin: 0;
        padding: 0;
        background: ${bg};
        color: ${fg};
        font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif;
        font-size: 13.5px;
        line-height: 1.55;
        -webkit-font-smoothing: antialiased;
      }
      body { padding: 18px 20px; }
      a { color: ${link}; }
      img { max-width: 100%; height: auto; }
      hr { border: none; border-top: 1px solid ${border}; }
    </style>`;

    const html = String(rawHtml || "");
    if (/<\/head>/i.test(html)) {
      return html.replace(/<\/head>/i, `${injectedStyle}</head>`);
    }
    if (/<html[\s>]/i.test(html)) {
      return html.replace(/<html([^>]*)>/i, `<html$1><head>${injectedStyle}</head>`);
    }
    return `<!DOCTYPE html><html><head><meta charset="utf-8" />${injectedStyle}</head><body>${html}</body></html>`;
  }

  // --- Theme-Matched Custom Dropdowns (.select) ---
  let openCustomSelect = null;

  function closeOpenCustomSelect(restoreFocus = false) {
    if (!openCustomSelect) return;
    const { wrap, menu, trigger } = openCustomSelect;
    openCustomSelect = null;
    wrap.classList.remove("is-open");
    trigger.setAttribute("aria-expanded", "false");
    if (menu && menu.parentNode) menu.parentNode.removeChild(menu);
    if (restoreFocus && trigger && document.body.contains(trigger)) {
      trigger.focus();
    }
  }

  function enhanceCustomSelects(root) {
    if (!root) return;
    const selects = root.querySelectorAll("select.select");
    selects.forEach((sel) => {
      if (sel.dataset.cselEnhanced === "1") return;
      sel.dataset.cselEnhanced = "1";

      const wrap = document.createElement("div");
      wrap.className = "csel";
      if (sel.style.width) {
        wrap.style.width = sel.style.width;
        sel.style.width = "";
      }

      sel.parentNode.insertBefore(wrap, sel);
      wrap.appendChild(sel);
      sel.classList.add("csel-native");
      sel.tabIndex = -1;
      sel.setAttribute("aria-hidden", "true");

      const trigger = document.createElement("button");
      trigger.type = "button";
      trigger.className = "csel-trigger";
      trigger.disabled = sel.disabled;
      trigger.setAttribute("aria-haspopup", "listbox");
      trigger.setAttribute("aria-expanded", "false");

      const labelSpan = document.createElement("span");
      labelSpan.className = "csel-trigger-label";
      const caret = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      caret.setAttribute("class", "csel-caret");
      caret.setAttribute("viewBox", "0 0 20 20");
      caret.setAttribute("fill", "none");
      caret.innerHTML = `<path d="M5.5 7.75L10 12.25L14.5 7.75" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>`;

      trigger.appendChild(labelSpan);
      trigger.appendChild(caret);
      wrap.appendChild(trigger);

      const syncLabel = () => {
        const opt = sel.options[sel.selectedIndex];
        labelSpan.textContent = opt ? opt.textContent : "";
        trigger.disabled = sel.disabled;
      };
      syncLabel();
      sel.addEventListener("change", syncLabel);

      const openMenu = () => {
        if (sel.disabled) return;
        const alreadyThis = openCustomSelect && openCustomSelect.sel === sel;
        closeOpenCustomSelect(false);
        if (alreadyThis) return;

        const rect = trigger.getBoundingClientRect();
        const menu = document.createElement("div");
        menu.className = "csel-menu";
        menu.setAttribute("role", "listbox");
        menu.style.minWidth = `${Math.max(rect.width, 160)}px`;
        menu.style.maxWidth = `${Math.min(window.innerWidth - 24, Math.max(rect.width + 80, 260))}px`;

        let activeIdx = Math.max(0, sel.selectedIndex);
        const optionButtons = [];

        Array.from(sel.options).forEach((opt, idx) => {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "csel-option";
          btn.setAttribute("role", "option");
          btn.disabled = opt.disabled;
          const isSel = idx === sel.selectedIndex;
          if (isSel) btn.classList.add("is-selected");
          btn.setAttribute("aria-selected", isSel ? "true" : "false");
          btn.innerHTML = `<span>${esc(opt.textContent)}</span>${isSel ? `<span class="csel-check">✓</span>` : ""}`;
          btn.onclick = (ev) => {
            ev.stopPropagation();
            if (opt.disabled) return;
            const changed = sel.selectedIndex !== idx;
            sel.selectedIndex = idx;
            syncLabel();
            closeOpenCustomSelect(true);
            if (changed) sel.dispatchEvent(new Event("change", { bubbles: true }));
          };
          btn.onmouseenter = () => {
            optionButtons.forEach((b, i) => b.classList.toggle("is-active", i === idx));
            activeIdx = idx;
          };
          optionButtons.push(btn);
          menu.appendChild(btn);
        });

        document.body.appendChild(menu);
        const menuRect = menu.getBoundingClientRect();
        const spaceBelow = window.innerHeight - rect.bottom - 10;
        const spaceAbove = rect.top - 10;
        let top = rect.bottom + 4;
        if (spaceBelow < menuRect.height && spaceAbove > spaceBelow) {
          top = Math.max(8, rect.top - menuRect.height - 4);
        }
        let left = rect.left;
        if (left + menuRect.width > window.innerWidth - 10) {
          left = Math.max(10, window.innerWidth - menuRect.width - 10);
        }
        menu.style.top = `${top}px`;
        menu.style.left = `${left}px`;

        wrap.classList.add("is-open");
        trigger.setAttribute("aria-expanded", "true");
        openCustomSelect = {
          sel,
          wrap,
          menu,
          trigger,
          move(delta) {
            if (!optionButtons.length) return;
            let next = activeIdx;
            for (let step = 0; step < optionButtons.length; step++) {
              next = (next + delta + optionButtons.length) % optionButtons.length;
              if (!optionButtons[next].disabled) break;
            }
            activeIdx = next;
            optionButtons.forEach((b, i) => b.classList.toggle("is-active", i === activeIdx));
            optionButtons[activeIdx].scrollIntoView({ block: "nearest" });
          },
          selectActive() {
            if (optionButtons[activeIdx] && !optionButtons[activeIdx].disabled) {
              optionButtons[activeIdx].click();
            }
          },
        };
        if (optionButtons[activeIdx]) {
          optionButtons[activeIdx].classList.add("is-active");
          optionButtons[activeIdx].scrollIntoView({ block: "nearest" });
        }
      };

      trigger.onclick = (ev) => {
        ev.stopPropagation();
        openMenu();
      };
      if (sel.id) {
        const lbl = root.querySelector(`label[for="${CSS.escape(sel.id)}"]`);
        if (lbl && lbl.dataset.cselLabelBound !== "1") {
          lbl.dataset.cselLabelBound = "1";
          lbl.addEventListener("click", (ev) => {
            ev.preventDefault();
            ev.stopPropagation();
            trigger.focus();
            openMenu();
          });
        }
      }
      trigger.onkeydown = (ev) => {
        if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
          ev.preventDefault();
          if (!openCustomSelect || openCustomSelect.sel !== sel) {
            openMenu();
          } else {
            openCustomSelect.move(ev.key === "ArrowDown" ? 1 : -1);
          }
        } else if (ev.key === "Enter" || ev.key === " ") {
          if (openCustomSelect && openCustomSelect.sel === sel) {
            ev.preventDefault();
            openCustomSelect.selectActive();
          }
        }
      };
    });
  }

  document.addEventListener("click", (e) => {
    if (openCustomSelect && !openCustomSelect.menu.contains(e.target) && !openCustomSelect.wrap.contains(e.target)) {
      closeOpenCustomSelect(false);
    }
  });
  window.addEventListener("resize", () => closeOpenCustomSelect(false));
  window.addEventListener("scroll", (e) => {
    if (openCustomSelect && openCustomSelect.menu && e.target !== openCustomSelect.menu) {
      closeOpenCustomSelect(false);
    }
  }, true);

  // --- Modal Helpers (with Lock Guard & Focus Restoration) ---
  function openModal(html, opts = {}) {
    closeOpenCustomSelect(false);
    if (document.getElementById("modalBackdrop").hidden) {
      modalOpenerEl = document.activeElement;
    }
    modalLocked = false;
    const backdrop = document.getElementById("modalBackdrop");
    const dialog = document.getElementById("modalDialog");
    dialog.className = `modal-dialog${opts.dialogClass ? " " + opts.dialogClass : ""}`;
    dialog.innerHTML = html;
    backdrop.hidden = false;
    enhanceCustomSelects(dialog);
  }

  function closeModal(force = false) {
    if (modalLocked && !force) return;
    modalLocked = false;
    closeOpenCustomSelect(false);
    const backdrop = document.getElementById("modalBackdrop");
    const dialog = document.getElementById("modalDialog");
    backdrop.hidden = true;
    dialog.className = "modal-dialog";
    dialog.innerHTML = "";
    if (modalOpenerEl && document.body.contains(modalOpenerEl) && typeof modalOpenerEl.focus === "function") {
      modalOpenerEl.focus();
    }
    modalOpenerEl = null;
  }

  function confirmActionModal({ title, message, confirmLabel = "Confirm", confirmKind = "danger", busyLabel = "Working…", onConfirm }) {
    openModal(`
      <div class="modal-header">
        <h2>${esc(title)}</h2>
        <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
      </div>
      <p style="margin:0;color:var(--text-muted);line-height:1.5">${esc(message)}</p>
      <div class="modal-footer">
        <button type="button" class="btn btn-subtle" id="modalCancelBtn">Cancel</button>
        <button type="button" class="btn ${confirmKind === "danger" ? "btn-danger" : "btn-primary"}" id="btnModalConfirmAct">${esc(confirmLabel)}</button>
      </div>
    `);
    const closeBtn = document.getElementById("modalCloseBtn");
    const cancelBtn = document.getElementById("modalCancelBtn");
    const confirmBtn = document.getElementById("btnModalConfirmAct");
    closeBtn.onclick = () => closeModal();
    cancelBtn.onclick = () => closeModal();
    confirmBtn.onclick = async () => {
      modalLocked = true;
      closeBtn.disabled = true;
      cancelBtn.disabled = true;
      try {
        await withButtonBusy(confirmBtn, busyLabel, async () => {
          await onConfirm();
        });
        closeModal(true);
      } catch (e) {
        modalLocked = false;
        closeBtn.disabled = false;
        cancelBtn.disabled = false;
        throw e;
      } finally {
        modalLocked = false;
        if (document.body.contains(closeBtn)) closeBtn.disabled = false;
        if (document.body.contains(cancelBtn)) cancelBtn.disabled = false;
      }
    };
    confirmBtn.focus();
  }

  document.getElementById("modalBackdrop").addEventListener("click", (e) => {
    if (e.target.id === "modalBackdrop") closeModal();
  });

  // --- Command Palette Modal (Ctrl+K) ---
  function openCommandPalette() {
    if (state.view === "setup") return;
    let activeIdx = 0;

    openModal(
      `
      <div class="cmd-palette-input-row">
        ${ICONS.search}
        <input class="cmd-palette-input" id="cmdPaletteInput" placeholder="Jump to a site or run a command…" autocomplete="off" />
        <kbd class="kbd-hint">Esc</kbd>
      </div>
      <div class="cmd-palette-list" id="cmdPaletteList" role="listbox"></div>
      <div class="cmd-palette-foot">
        <span>↑↓ Navigate · Enter Select</span>
        <span>Ctrl+N New Site</span>
      </div>
      `,
      { dialogClass: "cmd-palette-dialog" }
    );

    const input = document.getElementById("cmdPaletteInput");
    const listEl = document.getElementById("cmdPaletteList");

    const buildItems = (query) => {
      const q = query.trim().toLowerCase();
      const items = [];
      const curSite = state.view === "detail" && state.siteDetail ? state.siteDetail : null;

      // Sites
      for (const s of state.sites) {
        const hay = `${s.slug} ${s.url || ""} ${s.group || ""} ${(s.tags || []).map((t) => t.name).join(" ")}`.toLowerCase();
        if (!q || hay.includes(q)) {
          items.push({
            group: "Sites",
            id: `site:${s.slug}`,
            title: s.slug,
            sub: `${s.status === "running" ? "Running" : "Stopped"} · ${s.url || ""}`,
            dot: s.status === "running" ? "dot-running" : "dot-stopped",
            run: () => {
              closeModal(true);
              openSiteDetail(s.slug, state.view === "detail" ? state.detailTab : "overview");
            },
          });
        }
      }

      // Quick Actions
      const actions = [];
      if (curSite) {
        const running = curSite.status === "running";
        if (running) {
          actions.push({
            title: `Open WP Admin (${curSite.slug})`,
            sub: "1-click auto-login in browser",
            icon: ICONS.wpAdmin,
            run: async () => {
              closeModal(true);
              toast(`Opening WP Admin for ${curSite.slug}…`, "info");
              const r = await api().OpenWPAdmin(curSite.slug);
              if (!r.ok) showApiError(r);
            },
          });
        }
        actions.push({
          title: `${running ? "Stop" : "Start"} ${curSite.slug}`,
          sub: running ? "Free site memory" : "Start PHP & local web server",
          icon: running ? ICONS.stop : ICONS.play,
          run: () => {
            closeModal(true);
            handleToggleSite(curSite.slug, !running);
          },
        });
        if (!curSite.protected) {
          actions.push({
            title: `Flush Caches (${curSite.slug})`,
            sub: "Clear object cache, permalinks & page-builder CSS",
            icon: ICONS.sparkles,
            run: async () => {
              closeModal(true);
              toast(`Clearing caches for ${curSite.slug}…`, "info");
              const r = await api().FlushSiteCaches(curSite.slug);
              if (!r.ok) return showApiError(r);
              toast(`Cleared caches for ${curSite.slug} ${fmtDuration(r.data.duration_ms)}`.trim(), "success");
            },
          });
        }
        actions.push({
          title: `Open Site Shell (${curSite.slug})`,
          sub: "Launch terminal with wp, php, mariadb & sleek",
          icon: ICONS.terminal,
          run: async () => {
            closeModal(true);
            const r = await api().OpenSiteShell(curSite.slug);
            if (!r.ok) showApiError(r);
            else toast(`Opened Site Shell for ${curSite.slug}`, "success");
          },
        });
        actions.push({
          title: `Open ${curSite.slug} in ${activeEditorLabel()}`,
          sub: "Open WordPress site folder in your editor",
          icon: ICONS.codeEditor,
          run: async () => {
            closeModal(true);
            const r = await api().OpenSiteInEditor(curSite.slug);
            if (!r.ok) showApiError(r);
            else toast(`Opened ${curSite.slug} in ${r.data.editor}`, "success");
          },
        });
      }

      actions.push(
        {
          title: "Create New WordPress Site",
          sub: "Ctrl+N",
          icon: ICONS.plus,
          run: () => {
            closeModal(true);
            openCreateSiteView();
          },
        },
        {
          title: "Toggle Light / Dark Theme",
          sub: `Currently ${resolveEffectiveTheme(state.theme)} mode`,
          icon: ICONS.sparkles,
          run: () => {
            closeModal(true);
            const next = resolveEffectiveTheme(state.theme) === "dark" ? "light" : "dark";
            setThemePreference(next);
          },
        },
        {
          title: "Open AI Assistants (MCP)",
          sub: "Connect Antigravity, Claude Code, Cursor, VS Code & more",
          icon: ICONS.codeEditor,
          run: () => {
            closeModal(true);
            switchTopView("mcp");
          },
        },
        {
          title: "Open Tools & Maintenance",
          sub: "Importer, Blueprints, Runtimes, Disk Cleanup & CLI",
          icon: ICONS.folder,
          run: () => {
            closeModal(true);
            switchTopView("tools");
          },
        }
      );

      for (const a of actions) {
        const hay = `${a.title} ${a.sub}`.toLowerCase();
        if (!q || hay.includes(q)) {
          items.push({ group: "Quick Actions", ...a });
        }
      }
      return items;
    };

    let currentItems = [];
    const renderPalette = () => {
      currentItems = buildItems(input.value);
      if (activeIdx >= currentItems.length) activeIdx = 0;
      if (currentItems.length === 0) {
        listEl.innerHTML = `<div class="empty-inline" style="border-top:none;padding:24px 12px">No matching sites or commands</div>`;
        return;
      }
      let html = "";
      let lastGroup = "";
      currentItems.forEach((item, idx) => {
        if (item.group !== lastGroup) {
          lastGroup = item.group;
          html += `<div class="cmd-palette-group">${esc(item.group)}</div>`;
        }
        html += `
          <button type="button" class="cmd-palette-item ${idx === activeIdx ? "is-active" : ""}" data-cp-idx="${idx}" role="option">
            <span class="cmd-palette-item-left">
              ${item.dot ? `<span class="dot ${item.dot}"></span>` : `<span style="color:var(--text-muted);display:inline-flex">${item.icon || ""}</span>`}
              <span class="cmd-palette-item-title">${esc(item.title)}</span>
            </span>
            <span class="cmd-palette-item-sub">${esc(item.sub || "")}</span>
          </button>
        `;
      });
      listEl.innerHTML = html;
      listEl.querySelectorAll("[data-cp-idx]").forEach((btn) => {
        btn.onclick = () => {
          const i = Number(btn.dataset.cpIdx);
          if (currentItems[i]) currentItems[i].run();
        };
        btn.onmouseenter = () => {
          activeIdx = Number(btn.dataset.cpIdx);
          listEl.querySelectorAll("[data-cp-idx]").forEach((b, i) => b.classList.toggle("is-active", i === activeIdx));
        };
      });
    };

    renderPalette();
    input.focus();
    input.oninput = () => {
      activeIdx = 0;
      renderPalette();
    };
    input.onkeydown = (ev) => {
      if (ev.key === "ArrowDown") {
        ev.preventDefault();
        if (currentItems.length) {
          activeIdx = (activeIdx + 1) % currentItems.length;
          renderPalette();
          const activeEl = listEl.querySelector(".cmd-palette-item.is-active");
          if (activeEl) activeEl.scrollIntoView({ block: "nearest" });
        }
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        if (currentItems.length) {
          activeIdx = (activeIdx - 1 + currentItems.length) % currentItems.length;
          renderPalette();
          const activeEl = listEl.querySelector(".cmd-palette-item.is-active");
          if (activeEl) activeEl.scrollIntoView({ block: "nearest" });
        }
      } else if (ev.key === "Enter") {
        ev.preventDefault();
        if (currentItems[activeIdx]) currentItems[activeIdx].run();
      }
    };
  }

  document.addEventListener("keydown", (e) => {
    const modalOpen = !document.getElementById("modalBackdrop").hidden;
    const isMod = (e.ctrlKey || e.metaKey) && !e.altKey;

    if (e.key === "Escape") {
      if (openCustomSelect) {
        e.preventDefault();
        closeOpenCustomSelect(true);
        return;
      }
      if (closeSiteContextMenu()) {
        e.preventDefault();
        return;
      }
      if (modalOpen) {
        e.preventDefault();
        closeModal();
        return;
      }
      const searchInput = document.getElementById("sidebarSearchInput");
      if (searchInput && document.activeElement === searchInput) {
        e.preventDefault();
        state.searchQuery = "";
        state.searchVisible = false;
        searchInput.value = "";
        searchInput.blur();
        renderSidebar();
        return;
      }
      if (state.view === "create") {
        e.preventDefault();
        cancelCreateSiteView();
        return;
      }
    }

    if (isMod && !e.shiftKey && e.key.toLowerCase() === "k") {
      if (state.view !== "setup") {
        e.preventDefault();
        if (modalOpen && document.getElementById("cmdPaletteInput")) {
          closeModal();
        } else if (!modalOpen) {
          openCommandPalette();
        }
      }
      return;
    }

    if (isMod && !e.shiftKey && e.key.toLowerCase() === "n") {
      if (!modalOpen && state.view !== "setup") {
        e.preventDefault();
        openCreateSiteView();
      }
      return;
    }
  });

  function focusSidebarSearch() {
    state.searchVisible = true;
    renderSidebar();
    const searchInput = document.getElementById("sidebarSearchInput");
    if (searchInput) {
      searchInput.focus();
      searchInput.select();
    }
  }

  function closeSiteContextMenu() {
    const menu = document.getElementById("siteCtxMenu");
    if (!menu || menu.hidden) return false;
    menu.hidden = true;
    menu.innerHTML = "";
    return true;
  }

  document.addEventListener("click", (e) => {
    const menu = document.getElementById("siteCtxMenu");
    if (menu && !menu.hidden && !menu.contains(e.target)) {
      closeSiteContextMenu();
    }
  });
  window.addEventListener("resize", () => closeSiteContextMenu());
  window.addEventListener("blur", () => closeSiteContextMenu());

  const TAG_PALETTE = ["mint", "blue", "purple", "amber", "rose", "emerald"];
  function safeTagColor(c) {
    const low = String(c || "").toLowerCase();
    return TAG_PALETTE.includes(low) ? low : "mint";
  }

  function activeEditorLabel() {
    const name = state.workspacePrefs && state.workspacePrefs.active_editor_name;
    return name || "Editor";
  }

  function persistCollapsedGroups() {
    try {
      localStorage.setItem("sleek_collapsed_groups", JSON.stringify(Array.from(state.collapsedGroups)));
    } catch {}
  }

  function syncTitlebarContext() {
    const el = document.getElementById("titlebarContext");
    if (!el) return;
    if (state.view === "setup") {
      el.textContent = "First-Time Setup";
    } else if (state.view === "create") {
      el.textContent = "New Site";
    } else if (state.view === "creating" && state.creatingSite) {
      el.textContent = `Creating ${state.creatingSite.slug}…`;
    } else if (state.view === "detail" && state.selectedSlug) {
      el.textContent = state.selectedSlug;
    } else if (state.view === "mcp") {
      el.textContent = "AI Assistants (MCP)";
    } else if (state.view === "tools") {
      el.textContent = "Tools & Maintenance";
    } else {
      el.textContent = "Local WordPress";
    }
  }

  function formatElapsed(ms) {
    const secs = Math.max(0, Math.floor(Number(ms || 0) / 1000));
    const m = Math.floor(secs / 60);
    const s = secs % 60;
    return `${m}:${String(s).padStart(2, "0")}`;
  }

  function syncElapsedTicker() {
    const shouldTick =
      (state.view === "creating" && state.creatingSite && state.creatingSite.status === "running") ||
      (state.view === "setup" && !state.setupState.completed && !state.setupState.error && state.setupState.startedAt > 0);
    if (!shouldTick) {
      if (elapsedTicker) {
        clearInterval(elapsedTicker);
        elapsedTicker = null;
      }
      return;
    }
    if (elapsedTicker) return;
    elapsedTicker = setInterval(() => {
      const el = document.getElementById("liveElapsedTimer");
      if (!el) return;
      const startTs =
        state.view === "creating" && state.creatingSite
          ? state.creatingSite.startedAt
          : state.setupState.startedAt;
      if (startTs > 0) {
        el.textContent = formatElapsed(Date.now() - startTs);
      }
    }, 1000);
  }

  const DEFAULT_RUNTIME_CHECKLIST = [
    { id: "caddy", name: "Caddy Web Server", desc: "Serves local sites and automatic local HTTPS" },
    { id: "php-8.4", name: "PHP 8.4", desc: "FastCGI runtime with WordPress extensions" },
    { id: "mariadb-11.4", name: "MariaDB 11.4 LTS", desc: "Shared low-memory MySQL-compatible database" },
    { id: "wp-cli", name: "WP-CLI", desc: "WordPress installation & site management CLI" },
    { id: "adminer", name: "Adminer", desc: "1-click browser database manager" },
    { id: "wp-core", name: "WordPress Core", desc: "Offline WordPress archive cache" },
  ];

  function areDefaultRuntimesReady(rtData) {
    if (!rtData || !Array.isArray(rtData.runtimes) || rtData.runtimes.length === 0) return true;
    if (typeof rtData.defaults_ready === "boolean") return rtData.defaults_ready;
    const defaults = rtData.runtimes.filter((r) => r.default);
    return defaults.length === 0 || defaults.every((r) => r.installed);
  }

  const JOB_STAGE_LABELS = {
    waiting_for_uac_hosts: "Waiting for Windows permission for local domain…",
    preparing_database: "Starting MariaDB & creating database…",
    extracting_wordpress: "Extracting WordPress files…",
    configuring_wordpress: "Writing wp-config.php & local helpers…",
    installing_wordpress: "Installing WordPress & admin account…",
    starting_site: "Starting PHP & local web server…",
    trusting_local_ssl: "Checking Windows HTTPS certificate trust…",
    provisioning_site: "Preparing WordPress site…",
    extracting_archive: "Extracting site archive…",
    importing_archive: "Importing starter blueprint…",
    importing_database: "Importing database…",
    rewriting_urls: "Updating site URLs & caches…",
    restarting_site: "Restarting site services…",
    cloning_site: "Cloning site files & database…",
    saving_snapshot: "Saving backup…",
    restoring_snapshot: "Restoring backup…",
    switching_runtime: "Switching version…",
    updating_wp: "Updating WordPress core…",
    downloading_runtime: "Downloading tool…",
    verifying_runtime: "Verifying download integrity…",
    extracting_runtime: "Extracting tool files…",
    init_runtimes: "Downloading core WordPress tools…",
    completed: "Completed",
  };

  function formatJobStage(stage) {
    const raw = String(stage || "").trim();
    if (!raw) return "Working…";
    if (JOB_STAGE_LABELS[raw]) return JOB_STAGE_LABELS[raw];
    if (raw.startsWith("init_runtimes:")) {
      const frac = raw.slice("init_runtimes:".length);
      return `Installing default runtimes (${frac})…`;
    }
    const clean = raw.replace(/_/g, " ");
    return clean.charAt(0).toUpperCase() + clean.slice(1) + "…";
  }

  function openSiteCreatedModal(r) {
    if (!r || !r.slug) return;
    const running = r.status === "running";
    openModal(`
      <div class="modal-header">
        <h2>Site Created: ${esc(r.slug)}</h2>
        <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
      </div>
      <div class="cred-box cred-box-mint">
        <div class="cred-row">
          <span><strong>Site URL</strong></span>
          <div style="display:flex;align-items:center;gap:6px">
            <code class="cred-code selectable">${esc(r.url || "")}</code>
            <button type="button" class="btn btn-subtle btn-sm" id="btnCopyCreatedURL">Copy</button>
          </div>
        </div>
        ${
          r.admin_user
            ? `<div class="cred-row">
                <span><strong>Admin Username</strong></span>
                <div style="display:flex;align-items:center;gap:6px">
                  <code class="cred-code selectable">${esc(r.admin_user)}</code>
                  <button type="button" class="btn btn-subtle btn-sm" id="btnCopyCreatedUser">Copy</button>
                </div>
              </div>`
            : ""
        }
        ${
          r.admin_password
            ? `<div class="cred-row">
                <span><strong>Admin Password</strong></span>
                <div style="display:flex;align-items:center;gap:6px">
                  <code class="cred-code selectable">${esc(r.admin_password)}</code>
                  <button type="button" class="btn btn-subtle btn-sm" id="btnCopyCreatedPass">Copy</button>
                </div>
              </div>`
            : ""
        }
        ${
          r.admin_email
            ? `<div class="cred-row">
                <span><strong>Admin Email</strong></span>
                <code class="cred-code selectable">${esc(r.admin_email)}</code>
              </div>`
            : ""
        }
        <div class="field-hint">Save this password now — SleekLocal Press never stores WordPress admin passwords in logs (you can always use 1-click WP Admin auto-login).</div>
      </div>
      ${r.ca_warning ? `<div class="alert-warn">${esc(r.ca_warning)}</div>` : ""}
      <div class="modal-footer">
        <button type="button" class="btn btn-subtle" id="btnCreatedOpenSite">Open Site ↗</button>
        <button type="button" class="btn btn-primary" id="btnCreatedWPAdmin" ${!running ? "disabled" : ""}>Open WP Admin</button>
        <button type="button" class="btn btn-subtle" id="btnCreatedDone">Done</button>
      </div>
    `);
    document.getElementById("modalCloseBtn").onclick = () => closeModal();
    document.getElementById("btnCreatedDone").onclick = () => closeModal();
    const btnCopyURL = document.getElementById("btnCopyCreatedURL");
    btnCopyURL.onclick = () => copyText(r.url || "", "Site URL copied", btnCopyURL);
    const btnCopyUser = document.getElementById("btnCopyCreatedUser");
    if (btnCopyUser) btnCopyUser.onclick = () => copyText(r.admin_user, "Admin username copied", btnCopyUser);
    const btnCopyPass = document.getElementById("btnCopyCreatedPass");
    if (btnCopyPass) btnCopyPass.onclick = () => copyText(r.admin_password, "Admin password copied", btnCopyPass);
    const btnOpenSite = document.getElementById("btnCreatedOpenSite");
    btnOpenSite.onclick = () => withButtonBusy(btnOpenSite, "Opening…", () => openExternalURL(r.url));
    const btnWPAdmin = document.getElementById("btnCreatedWPAdmin");
    btnWPAdmin.onclick = () =>
      withButtonBusy(btnWPAdmin, "Opening WP Admin…", async () => {
        const res = await api().OpenWPAdmin(r.slug);
        if (!res.ok) showApiError(res);
      });
  }

  // --- Async Job Tracking (Non-Overlapping Sequential setTimeout Loop) ---
  function trackJob(job, label) {
    if (!job || !job.job_id) return;
    state.activeJobs.set(job.job_id, { ...job, label: label || job.kind, _errCount: 0 });
    renderJobsStrip();
    ensureJobPolling();
  }

  function scheduleNextJobPoll(delayMs = 650) {
    if (jobTimer) {
      clearTimeout(jobTimer);
      jobTimer = null;
    }
    if (state.activeJobs.size === 0) return;
    jobTimer = setTimeout(pollNext, delayMs);
  }

  function ensureJobPolling() {
    if (jobPollingInFlight || jobTimer || state.activeJobs.size === 0) return;
    scheduleNextJobPoll(250);
  }

  async function pollNext() {
    jobTimer = null;
    if (jobPollingInFlight) return;
    if (state.activeJobs.size === 0) {
      renderJobsStrip();
      return;
    }
    jobPollingInFlight = true;
    try {
      for (const [id, prev] of Array.from(state.activeJobs.entries())) {
        let res;
        try {
          res = await api().GetJobStatus(id);
        } catch {
          res = { ok: false };
        }
        if (!res || !res.ok || !res.data) {
          const errs = (prev._errCount || 0) + 1;
          if (errs >= 15) {
            state.activeJobs.delete(id);
            const errObj = (res && res.error) || {
              code: "JOB_POLL_LOST",
              message: `Lost connection while tracking ${prev.label}.`,
              hint: "Check the site list or Tools & Maintenance to verify completion.",
            };
            if (state.creatingSite && state.creatingSite.jobId === id) {
              state.creatingSite.status = "failed";
              state.creatingSite.error = errObj;
              if (state.view === "creating") renderView();
            }
            if (state.setupState.jobId === id) {
              state.setupState.error = errObj;
              if (state.view === "setup") renderView();
            }
            showApiError({ error: errObj }, `Lost connection while tracking ${prev.label}.`);
          } else {
            state.activeJobs.set(id, { ...prev, _errCount: errs });
          }
          continue;
        }

        const job = res.data;
        if (job.status === "running") {
          state.activeJobs.set(id, { ...job, label: prev.label, _errCount: 0 });
          if (job.kind === "system_init_runtimes") {
            state.setupState.progress = Math.max(state.setupState.progress || 5, Number(job.progress || 5));
            const rtRes = await api().GetRuntimes();
            if (rtRes.ok) state.runtimes = rtRes.data;
            if (state.view === "setup") renderView();
          } else if (job.kind === "runtime_install") {
            const rtRes = await api().GetRuntimes();
            if (rtRes.ok) state.runtimes = rtRes.data;
            if (state.view === "tools" && state.toolsTab === "runtimes") renderView();
          } else if (job.kind === "site_create" && state.creatingSite && state.creatingSite.jobId === id) {
            state.creatingSite.stage = job.stage || state.creatingSite.stage;
            state.creatingSite.progress = Math.max(
              Number(state.creatingSite.progress || 5),
              Number(job.progress || 5)
            );
            state.creatingSite.status = "running";
            renderSidebar();
            if (state.view === "creating") renderView();
          }
          continue;
        }

        // Terminal state ("completed" or "failed"):
        // CRITICAL: keep job in state.activeJobs at 100% until refreshCore() has loaded the new site/state!
        state.activeJobs.set(id, {
          ...job,
          label: prev.label,
          progress: job.status === "completed" ? 100 : job.progress,
          stage: job.status === "completed" ? "completed" : job.stage,
          _finishing: true,
        });
        renderJobsStrip();

        let createdSlug = null;
        let showCreatedModalPayload = null;

        if (job.kind === "system_init_runtimes") {
          const rtRes = await api().GetRuntimes();
          if (rtRes.ok) state.runtimes = rtRes.data;
          if (job.status === "completed") {
            state.setupState.progress = 100;
            state.setupState.completed = true;
            state.setupState.error = null;
            if (state.view === "setup") renderView();
            await refreshCore();
            state.activeJobs.delete(id);
            state.setupState.jobId = null;
            toast("SleekLocal Press engine setup complete — ready to create your first site!", "success");
            if (state.view === "setup") {
              await switchTopView("sites");
            }
          } else {
            const errObj = job.error || {
              code: "INIT_FAILED",
              message: "Default runtime setup failed.",
              hint: "Check your internet connection and click Retry Setup.",
            };
            state.setupState.error = errObj;
            state.setupState.jobId = null;
            state.activeJobs.delete(id);
            showApiError({ error: errObj }, "First-time setup could not complete.");
            if (state.view === "setup") renderView();
          }
          continue;
        }

        if (job.status === "completed") {
          const wasWatchingCreate = state.view === "creating" && state.creatingSite && state.creatingSite.jobId === id;
          const modalOpenNow = !document.getElementById("modalBackdrop").hidden;
          if (job.kind === "site_create" && state.creatingSite && state.creatingSite.jobId === id) {
            state.creatingSite.stage = "completed";
            state.creatingSite.progress = 100;
            state.creatingSite.status = "completed";
            state.creatingSite.result = job.result || null;
            if (state.view === "creating") renderView();
          }
          if (job.result && typeof job.result === "object") {
            if (job.result.stale_sql_warning) {
              state.lastImportWarning = job.result.stale_sql_warning;
            }
            if (job.result.sanitize_summary) {
              state.lastSanitizeSummary = job.result;
            }
            if ((job.kind === "site_create" || job.kind === "site_import" || job.kind === "site_clone") && job.result.slug) {
              createdSlug = job.result.slug;
            }
            const hasCreds = job.kind === "site_create" && (job.result.admin_user || job.result.admin_password);
            if (job.result.ca_warning && !hasCreds) {
              toast(job.result.ca_warning, "warning");
            }
            if (Array.isArray(job.result.warnings)) {
              for (const w of job.result.warnings) {
                if (w) toast(w, "warning");
              }
            }
            if (hasCreds) {
              showCreatedModalPayload = job.result;
            }
          }
          // Load the newly created site into state.sites BEFORE removing progress UI.
          await refreshCore();
          state.activeJobs.delete(id);
          if (job.kind === "site_create" && state.creatingSite && state.creatingSite.jobId === id) {
            state.creatingSite = null;
          }
          if (createdSlug) {
            // Do not hijack focus if user navigated elsewhere or has an open modal!
            if (wasWatchingCreate && !modalOpenNow) {
              toast(`${createdSlug} is ready!`, "success");
              await openSiteDetail(createdSlug, "overview");
              if (showCreatedModalPayload) {
                openSiteCreatedModal(showCreatedModalPayload);
              }
            } else {
              const credsPayload = showCreatedModalPayload;
              toast(`${createdSlug} is ready!`, "success", "", {
                duration: 9000,
                action: {
                  label: credsPayload ? "Open & View Login" : "Open Site",
                  onClick: async () => {
                    await openSiteDetail(createdSlug, "overview");
                    if (credsPayload) openSiteCreatedModal(credsPayload);
                  },
                },
              });
            }
          } else {
            toast(`${prev.label} finished.`, "success");
            if (state.view === "detail" && state.selectedSlug) {
              await loadDetailData();
            } else if (state.view === "tools") {
              await loadToolsData();
            }
          }
        } else {
          const e = job.error || { code: "JOB_FAILED", message: `${prev.label} failed.` };
          if (job.kind === "site_create" && state.creatingSite && state.creatingSite.jobId === id) {
            state.creatingSite.status = "failed";
            state.creatingSite.error = e;
          }
          await refreshCore();
          state.activeJobs.delete(id);
          showApiError({ error: e }, `${prev.label} failed.`);
          if (state.view === "creating") {
            renderView();
          } else if (state.view === "detail" && state.selectedSlug) {
            await loadDetailData();
          } else if (state.view === "tools") {
            await loadToolsData();
          }
        }
      }
    } finally {
      jobPollingInFlight = false;
      renderJobsStrip();
      renderSidebar();
      syncElapsedTicker();
      if (state.activeJobs.size > 0) {
        scheduleNextJobPoll(650);
      }
    }
  }

  function renderJobsStrip() {
    const el = document.getElementById("jobsStrip");
    const visibleJobs = [];
    for (const job of state.activeJobs.values()) {
      if (state.view === "setup" && job.kind === "system_init_runtimes") continue;
      if (state.view === "creating" && state.creatingSite && job.job_id === state.creatingSite.jobId) continue;
      visibleJobs.push(job);
    }
    if (visibleJobs.length === 0) {
      el.hidden = true;
      el.innerHTML = "";
      return;
    }
    el.hidden = false;
    el.innerHTML = visibleJobs
      .map((job) => {
        const pct = Math.max(8, Math.min(100, Number(job.progress || 15)));
        const isCreatingJob = state.creatingSite && job.job_id === state.creatingSite.jobId;
        return `
          <div class="job-row">
            <span class="pill pill-accent">Running</span>
            <span class="job-stage">${esc(job.label)}</span>
            <span style="color:var(--text-muted)">${esc(formatJobStage(job.stage))}</span>
            <div class="job-bar-wrap"><div class="job-bar" style="width:${pct}%"></div></div>
            <span class="tabular" style="color:var(--text-muted);font-size:12px">${pct}%</span>
            ${isCreatingJob ? `<button type="button" class="btn btn-subtle btn-sm" data-open-creating="1" style="height:24px;padding:0 8px;font-size:11.5px">View Progress</button>` : ""}
          </div>
        `;
      })
      .join("");
    el.querySelectorAll("[data-open-creating]").forEach((btn) => {
      btn.onclick = () => {
        state.view = "creating";
        renderSidebar();
        renderJobsStrip();
        renderView();
      };
    });
  }

  function renderDaemonOfflineBanner() {
    const banner = document.getElementById("daemonOfflineBanner");
    const textEl = document.getElementById("daemonOfflineText");
    if (!banner) return;
    if (!state.daemonOffline) {
      banner.hidden = true;
      return;
    }
    banner.hidden = false;
    if (textEl) {
      textEl.textContent =
        (state.daemonError && state.daemonError.message) ||
        "SleekLocal Press's background service is offline. Start it to manage your local sites.";
    }
  }

  // --- Data Refresh ---
  async function refreshCore() {
    const [dRes, sRes] = await Promise.all([api().GetDaemonStatus(), api().ListSites()]);
    if (dRes.ok) {
      state.daemon = dRes.data;
      state.daemonOffline = false;
      state.daemonError = null;
    } else {
      // Clear stale daemon status on offline errors (never show fake green "Running" dot).
      const code = dRes.error && dRes.error.code;
      if (code !== "TIMEOUT") {
        state.daemon = null;
        state.daemonOffline = true;
        state.daemonError = dRes.error || { message: "Background service is offline." };
      }
    }
    if (sRes.ok) state.sites = sRes.data || [];
    renderDaemonOfflineBanner();

    // If viewing a site that no longer exists (and daemon is online), recover cleanly
    if (!state.daemonOffline && state.view === "detail" && state.selectedSlug && !state.sites.some((s) => s.slug === state.selectedSlug)) {
      if (state.sites.length > 0) {
        state.selectedSlug = state.sites[0].slug;
        renderSidebar();
        await openSiteDetail(state.selectedSlug, "overview");
        return;
      } else {
        state.selectedSlug = null;
        state.siteDetail = null;
        state.view = "sites";
      }
    }

    // If on empty state and sites now exist, auto-select the first site
    if (!state.daemonOffline && state.view === "sites" && state.sites.length > 0) {
      renderSidebar();
      await openSiteDetail(state.sites[0].slug, "overview");
      return;
    }

    renderSidebar();
    if (state.view === "sites") renderView();
  }

  async function refreshUpdateBanner() {
    const res = await api().GetUpdateStatus();
    if (res.ok) {
      state.updateStatus = res.data;
      const banner = document.getElementById("updateBanner");
      if (state.updateStatus.staged && !state.updateBannerDismissed) {
        document.getElementById("updateBannerText").textContent =
          state.updateStatus.message || "Verified update staged and ready to apply.";
        banner.hidden = false;
      } else {
        banner.hidden = true;
      }
    }
  }

  function persistLastViewedSite(slug, tab) {
    try {
      if (slug) localStorage.setItem("sleek_last_site", slug);
      if (tab) localStorage.setItem("sleek_last_tab", tab);
    } catch {}
  }

  function buildInstantSiteDetailFromSummary(slug) {
    const summary = state.sites.find((s) => s.slug === slug);
    if (!summary) return null;
    const home = (state.daemon && state.daemon.home) || (state.appInfo && state.appInfo.home) || "";
    const publicDir = home ? `${home}\\sites\\${slug}\\public` : "";
    return {
      ...summary,
      public_dir: publicDir,
      mounts: [],
      _hydrating: true,
    };
  }

  async function hydrateTabCounts(slug, seq) {
    const [snRes, mRes] = await Promise.all([api().ListSnapshots(slug), api().ListMail(slug, 50)]);
    if (seq !== detailLoadSeq || state.selectedSlug !== slug) return;
    let changed = false;
    if (snRes.ok && snRes.data) {
      const cnt = (snRes.data.snapshots || []).length;
      if (state.tabCounts.snapshots !== cnt) {
        state.tabCounts.snapshots = cnt;
        changed = true;
      }
      if (!state.snapshots) state.snapshots = snRes.data;
    }
    if (mRes.ok && mRes.data) {
      const cnt = (mRes.data.messages || []).length;
      if (state.tabCounts.mail !== cnt) {
        state.tabCounts.mail = cnt;
        changed = true;
      }
      if (!state.mail) {
        state.mail = mRes.data;
        const msgs = state.mail.messages || [];
        if (msgs.length > 0 && !msgs.some((m) => m.id === state.selectedMailId)) {
          state.selectedMailId = msgs[0].id;
        }
      }
    }
    if (changed && state.view === "detail" && state.selectedSlug === slug) {
      updateSiteTabBadges();
    }
  }

  function updateSiteTabBadges() {
    const s = state.siteDetail;
    if (!s) return;
    const map = {
      snapshots: state.tabCounts.snapshots,
      mail: state.tabCounts.mail,
      mounts: Array.isArray(s.mounts) ? s.mounts.length : null,
    };
    document.querySelectorAll(".tabs-bar .tab-btn").forEach((btn) => {
      const id = btn.dataset.tab;
      if (!(id in map)) return;
      const val = map[id];
      const existing = btn.querySelector(".tab-badge");
      if (typeof val === "number" && val > 0) {
        if (existing) {
          existing.textContent = String(val);
        } else {
          const sp = document.createElement("span");
          sp.className = `tab-badge tabular${id === "mail" ? " tab-badge-accent" : ""}`;
          sp.textContent = String(val);
          btn.appendChild(sp);
        }
      } else if (existing) {
        existing.remove();
      }
    });
  }

  async function openSiteDetail(slug, tab = "overview") {
    stopLogAutoRefresh();
    const switchingSite = state.selectedSlug !== slug;
    // Clear stale failed creation state when user explicitly opens a site.
    if (state.creatingSite && state.creatingSite.status === "failed") {
      state.creatingSite = null;
    }
    state.selectedSlug = slug;
    state.detailTab = tab || "overview";
    state.view = "detail";
    persistLastViewedSite(slug, state.detailTab);

    if (switchingSite) {
      state.siteDetail = buildInstantSiteDetailFromSummary(slug);
      state.siteConfig = null;
      state.devDirty = false;
      state.dbCreds = null;
      state.dbPasswordRevealed = false;
      state.snapshots = null;
      state.logs = null;
      state.logFilter = "";
      state.mail = null;
      state.selectedMailId = null;
      state.shareState = null;
      state.lastShareCreds = null;
      state.lastLaunchJSON = "";
      state.lastSanitizeSummary = null;
      state.tabCounts = { snapshots: null, mail: null };
    }
    // Instant <50ms paint from state.sites summary before network/health probe resolves!
    renderSidebar();
    renderView();
    await loadDetailData({ isInitialSwitch: switchingSite });
  }

  async function loadDetailData(opts = {}) {
    if (!state.selectedSlug) return;
    const slug = state.selectedSlug;
    const tab = state.detailTab;
    const seq = ++detailLoadSeq;

    const needsTabFetch =
      (tab === "snapshots" && !state.snapshots) ||
      (tab === "logs" && !state.logs) ||
      (tab === "mail" && !state.mail) ||
      (tab === "dev" && !state.siteConfig) ||
      (tab === "share" && !state.shareState);

    if (needsTabFetch && !opts.silent) {
      state.tabLoading = tab;
      renderView();
    }

    const detailPromise = api().GetSiteDetail(slug);
    let tabPromise = Promise.resolve(null);
    if (tab === "snapshots") {
      tabPromise = api().ListSnapshots(slug);
    } else if (tab === "logs") {
      tabPromise = api().GetLogs(slug, state.logSource, state.logSeverity, state.logTail);
    } else if (tab === "mail") {
      tabPromise = api().ListMail(slug, 50);
    } else if (tab === "dev") {
      tabPromise = api().GetSiteConfig(slug);
    } else if (tab === "share") {
      tabPromise = api().SiteShare({ slug, action: "status" });
    } else if (tab === "overview") {
      const needRT = !state.runtimes ? api().GetRuntimes() : Promise.resolve(null);
      const cachedSum = state.siteDetail || state.sites.find((x) => x.slug === slug);
      const needDB = cachedSum && cachedSum.db_mode === "mariadb"
        ? api().GetSiteDBCredentials(slug, false)
        : Promise.resolve(null);
      tabPromise = Promise.all([needRT, needDB]);
    }

    const [dRes, tabRes] = await Promise.all([detailPromise, tabPromise]);
    if (seq !== detailLoadSeq || state.selectedSlug !== slug) return;

    state.tabLoading = null;
    if (!dRes.ok) {
      if (!opts.silent) showApiError(dRes, "Could not load site details");
      if (dRes.error && dRes.error.code === "SITE_NOT_FOUND") {
        state.view = "sites";
        state.selectedSlug = null;
        state.siteDetail = null;
        renderSidebar();
        renderView();
      }
      return;
    }

    state.siteDetail = dRes.data;
    if (tab === "snapshots" && tabRes && tabRes.ok) {
      state.snapshots = tabRes.data;
      state.tabCounts.snapshots = (tabRes.data.snapshots || []).length;
    } else if (tab === "logs" && tabRes && tabRes.ok) {
      state.logs = tabRes.data;
    } else if (tab === "mail" && tabRes && tabRes.ok) {
      state.mail = tabRes.data;
      const msgs = state.mail.messages || [];
      state.tabCounts.mail = msgs.length;
      if (msgs.length > 0 && !msgs.some((m) => m.id === state.selectedMailId)) {
        state.selectedMailId = msgs[0].id;
      }
    } else if (tab === "dev" && tabRes && tabRes.ok) {
      state.siteConfig = tabRes.data;
      state.devDirty = false;
    } else if (tab === "share" && tabRes && tabRes.ok) {
      state.shareState = tabRes.data;
    } else if (tab === "overview" && Array.isArray(tabRes)) {
      const [rr, cr] = tabRes;
      if (rr && rr.ok) state.runtimes = rr.data;
      if (state.siteDetail.db_mode === "mariadb") {
        if (cr && cr.ok) {
          state.dbCreds = cr.data;
          state.dbPasswordRevealed = false;
        } else if (!state.dbCreds) {
          const cr2 = await api().GetSiteDBCredentials(slug, false);
          if (seq === detailLoadSeq && cr2.ok) {
            state.dbCreds = cr2.data;
            state.dbPasswordRevealed = false;
          }
        }
      } else {
        state.dbCreds = null;
        state.dbPasswordRevealed = false;
      }
    }

    renderSidebar();
    renderView();

    // Hydrate tab counts asynchronously so Backups & Mail badges appear without blocking Overview.
    if (opts.isInitialSwitch || state.tabCounts.mail === null || state.tabCounts.snapshots === null) {
      hydrateTabCounts(slug, seq);
    }
  }

  async function loadToolsData(showLoader = false) {
    if (showLoader && !state.runtimes) {
      state.toolsLoading = true;
      renderView();
    }
    const [rtRes, bpRes, upRes, cliRes, wpRes] = await Promise.all([
      api().GetRuntimes(),
      api().ListBlueprints(),
      api().GetUpdateStatus(),
      api().GetCLIStatus(),
      api().GetWorkspacePrefs(),
    ]);
    state.toolsLoading = false;
    if (rtRes.ok) state.runtimes = rtRes.data;
    if (bpRes.ok) state.blueprints = bpRes.data.blueprints || [];
    if (upRes.ok) state.updateStatus = upRes.data;
    if (cliRes.ok) state.cliStatus = cliRes.data;
    if (wpRes.ok) state.workspacePrefs = wpRes.data;
    if (state.view === "tools") renderView();
  }

  async function loadMCPData() {
    if (!state.mcpInfo) {
      const res = await api().GetMCPConnectInfo();
      if (res.ok) state.mcpInfo = res.data;
    }
    renderView();
  }

  function isJobKindRunning(kind, slug = null) {
    for (const j of state.activeJobs.values()) {
      if (j.status !== "running") continue;
      if (j.kind === kind && (slug === null || j.site_slug === slug)) return true;
    }
    return false;
  }

  // --- Sidebar Rendering (Master Rail + Workspace Nav + Minimal Footer) ---
  function renderSidebar() {
    const sitesCountEl = document.getElementById("navSitesCount");
    if (sitesCountEl) sitesCountEl.textContent = String(state.sites.length);

    // Outdated WP batch button sits in its own slim strip under LOCAL SITES so the header never overflows.
    const outdatedCount = state.sites.filter((s) => s.wp_update_available).length;
    const updStrip = document.getElementById("sidebarUpdateStrip");
    const updBtn = document.getElementById("btnSidebarUpdateAllWP");
    const wpBatchRunning = isJobKindRunning("site_core_update");
    if (updStrip && updBtn) {
      if (outdatedCount > 0 || wpBatchRunning) {
        updStrip.hidden = false;
        updBtn.disabled = wpBatchRunning || state.busyActions.has("update-all-wp");
        updBtn.innerHTML =
          wpBatchRunning || state.busyActions.has("update-all-wp")
            ? `<span class="mini-spinner"></span><span>Updating WordPress…</span>`
            : `Update ${outdatedCount} outdated WP site${outdatedCount === 1 ? "" : "s"}`;
      } else {
        updStrip.hidden = true;
      }
    }

    // Show search input if toggled, has a query, or sites.length >= 5
    const searchWrap = document.getElementById("sidebarSearchWrap");
    const searchToggleBtn = document.getElementById("btnSidebarSearchToggle");
    if (searchWrap) {
      const showSearch = state.searchVisible || state.searchQuery.trim().length > 0 || state.sites.length >= 5;
      searchWrap.hidden = !showSearch;
      if (searchToggleBtn) {
        searchToggleBtn.classList.toggle("active", showSearch);
        searchToggleBtn.hidden = state.sites.length === 0;
      }
    }

    // Filter sites by name, URL, group, or tag — preserve scrollTop across 6s background polls!
    const rail = document.getElementById("sidebarSiteList");
    if (rail) {
      const prevScrollTop = rail.scrollTop;
      const q = state.searchQuery.trim().toLowerCase();
      const filtered = state.sites.filter((s) => {
        if (!q) return true;
        if (s.slug.toLowerCase().includes(q)) return true;
        if ((s.url || "").toLowerCase().includes(q)) return true;
        if ((s.group || "").toLowerCase().includes(q)) return true;
        if (Array.isArray(s.tags) && s.tags.some((t) => String(t.name || "").toLowerCase().includes(q))) return true;
        return false;
      });

      const renderSiteRow = (s) => {
        const running = s.status === "running";
        const busy = state.busyActions.has(`toggle:${s.slug}`);
        const isActive = state.view === "detail" && state.selectedSlug === s.slug;
        const tags = Array.isArray(s.tags) ? s.tags : [];
        const tagDots = tags.length > 0
          ? `<span class="site-rail-dots" title="${esc(tags.map((t) => t.name).join(", "))}">${tags.slice(0, 3).map((t) => `<span class="tag-mini-dot tag-dot-${safeTagColor(t.color)}"></span>`).join("")}</span>`
          : "";
        return `
          <div class="site-rail-row ${isActive ? "active" : ""}" role="listitem" data-rail-slug="${esc(s.slug)}">
            <button type="button" class="site-rail-main" data-rail-select="${esc(s.slug)}" title="${esc(s.url || s.slug)}">
              <span class="dot ${running ? "dot-running" : "dot-stopped"}" aria-label="${running ? "Running" : "Stopped"}"></span>
              <span class="site-rail-name">${esc(s.slug)}</span>
              ${tagDots}
              ${
                s.protected
                  ? `<span class="site-rail-lock" title="AI Locked — protected from accidental AI/CLI edits">${ICONS.lock}</span>`
                  : ""
              }
            </button>
            <button type="button"
              class="site-rail-quick ${busy ? "is-busy" : ""}"
              data-rail-toggle="${esc(s.slug)}"
              data-running="${running}"
              ${busy ? "disabled" : ""}
              title="${busy ? (running ? "Stopping…" : "Starting…") : running ? `Stop ${s.slug}` : `Start ${s.slug}`}"
              aria-label="${running ? `Stop ${s.slug}` : `Start ${s.slug}`}">
              ${busy ? `<span class="mini-spinner"></span>` : running ? ICONS.stop : ICONS.play}
            </button>
          </div>
        `;
      };

      const creatingRowHTML =
        state.creatingSite && state.creatingSite.status === "running"
          ? `
            <div class="site-rail-row site-rail-creating ${state.view === "creating" ? "active" : ""}" role="listitem" id="railCreatingItem">
              <button type="button" class="site-rail-main" id="btnRailCreatingSelect" title="Creating ${esc(state.creatingSite.slug)} (${Math.round(Number(state.creatingSite.progress || 5))}%)">
                <span class="dot dot-creating" aria-label="Creating"></span>
                <span class="site-rail-name">${esc(state.creatingSite.slug)}</span>
                <span class="site-rail-creating-tag">Creating…</span>
              </button>
            </div>
          `
          : state.creatingSite && state.creatingSite.status === "failed"
            ? `
              <div class="site-rail-row site-rail-failed ${state.view === "creating" ? "active" : ""}" role="listitem" id="railCreatingFailedItem">
                <button type="button" class="site-rail-main" id="btnRailCreatingSelect" title="Site creation failed — click to view details">
                  <span class="dot dot-error" aria-label="Failed"></span>
                  <span class="site-rail-name">${esc(state.creatingSite.slug)}</span>
                  <span class="site-rail-failed-tag">Failed</span>
                </button>
                <button type="button" class="site-rail-dismiss" id="btnDismissFailedCreate" title="Dismiss failed creation" aria-label="Dismiss">${ICONS.close}</button>
              </div>
            `
            : "";

      if (state.sites.length === 0 && !creatingRowHTML) {
        rail.innerHTML = `<button type="button" class="site-rail-empty-btn" id="btnRailGetStarted">No sites yet · Get Started →</button>`;
        const gsBtn = document.getElementById("btnRailGetStarted");
        if (gsBtn) gsBtn.onclick = () => switchTopView("sites");
      } else if (filtered.length === 0 && !creatingRowHTML) {
        rail.innerHTML = `
          <div class="site-rail-empty">
            <div>No sites match "${esc(state.searchQuery.trim())}"</div>
            <button type="button" class="btn btn-subtle btn-sm" id="btnClearSidebarFilter" style="margin-top:8px">Clear filter</button>
          </div>`;
        const clrBtn = document.getElementById("btnClearSidebarFilter");
        if (clrBtn) {
          clrBtn.onclick = () => {
            state.searchQuery = "";
            const inp = document.getElementById("sidebarSearchInput");
            if (inp) inp.value = "";
            renderSidebar();
          };
        }
      } else {
        const anyGrouped = state.sites.some((s) => (s.group || "").trim() !== "");
        if (!anyGrouped) {
          rail.innerHTML = creatingRowHTML + filtered.map(renderSiteRow).join("");
        } else {
          const groupMap = new Map();
          for (const s of filtered) {
            const g = (s.group || "").trim() || "Ungrouped";
            if (!groupMap.has(g)) groupMap.set(g, []);
            groupMap.get(g).push(s);
          }
          const groupNames = Array.from(groupMap.keys()).sort((a, b) => {
            if (a === "Ungrouped") return 1;
            if (b === "Ungrouped") return -1;
            return a.localeCompare(b, undefined, { sensitivity: "base" });
          });
          rail.innerHTML =
            creatingRowHTML +
            groupNames
              .map((gName) => {
                const list = groupMap.get(gName);
                const collapsed = !q && state.collapsedGroups.has(gName);
                return `
                  <button type="button" class="site-group-header ${collapsed ? "is-collapsed" : ""}" data-group-toggle="${esc(gName)}">
                    <span class="site-group-header-left">
                      ${ICONS.chevronDown}
                      <span>${esc(gName)}</span>
                    </span>
                    <span class="tabular">${list.length}</span>
                  </button>
                  ${collapsed ? "" : list.map(renderSiteRow).join("")}
                `;
              })
              .join("");
        }

        const creatingSelectBtn = document.getElementById("btnRailCreatingSelect");
        if (creatingSelectBtn) {
          creatingSelectBtn.onclick = () => {
            state.view = "creating";
            renderSidebar();
            renderJobsStrip();
            renderView();
          };
        }
        const dismissFailBtn = document.getElementById("btnDismissFailedCreate");
        if (dismissFailBtn) {
          dismissFailBtn.onclick = (e) => {
            e.stopPropagation();
            state.creatingSite = null;
            if (state.view === "creating") switchTopView("sites");
            else renderSidebar();
          };
        }

        rail.querySelectorAll("[data-group-toggle]").forEach((btn) => {
          btn.onclick = () => {
            const gName = btn.dataset.groupToggle;
            if (state.collapsedGroups.has(gName)) state.collapsedGroups.delete(gName);
            else state.collapsedGroups.add(gName);
            persistCollapsedGroups();
            renderSidebar();
          };
        });

        rail.querySelectorAll("[data-rail-select]").forEach((btn) => {
          btn.onclick = () => {
            const slug = btn.dataset.railSelect;
            if (state.view === "detail" && state.selectedSlug === slug) return;
            openSiteDetail(slug, state.view === "detail" ? state.detailTab : "overview");
          };
        });

        rail.querySelectorAll("[data-rail-toggle]").forEach((btn) => {
          btn.onclick = (e) => {
            e.stopPropagation();
            const slug = btn.dataset.railToggle;
            const isRunning = btn.dataset.running === "true";
            handleToggleSite(slug, !isRunning);
          };
        });

        rail.querySelectorAll(".site-rail-row[data-rail-slug]").forEach((row) => {
          row.oncontextmenu = (e) => {
            e.preventDefault();
            const slug = row.dataset.railSlug;
            const site = state.sites.find((x) => x.slug === slug);
            if (site) openSiteContextMenu(e.clientX, e.clientY, site);
          };
        });
      }
      rail.scrollTop = prevScrollTop;
    }
    syncTitlebarContext();

    // Highlight Workspace Nav items
    document.querySelectorAll(".nav-item").forEach((b) => {
      const target = b.dataset.view;
      b.classList.toggle("active", target === state.view);
    });

    // Minimal Hairline Sidebar Footer
    const d = state.daemon;
    const dot = document.getElementById("daemonDot");
    const stText = document.getElementById("daemonStateText");
    const ramSep = document.getElementById("daemonRamSep");
    const ramEl = document.getElementById("daemonTotalRam");
    const svcEl = document.getElementById("daemonServicesText");
    const stopAllBtn = document.getElementById("btnStopAllSidebar");
    const foot = document.getElementById("homePathFoot");

    const trayTooltip = "System tray active near the Windows clock. Closing this window keeps sites running.";

    if (d && d.running && !state.daemonOffline) {
      dot.className = "dot dot-running";
      stText.textContent = "Running";
      ramSep.hidden = false;
      ramEl.textContent = fmtMB(d.total_rss_mb);
      const dbText = d.mariadb && d.mariadb.running ? "DB active" : "DB idle";
      const mailText = d.smtp && d.smtp.running ? "Mail ready" : "Mail off";
      svcEl.textContent = `${dbText} · ${mailText}`;
      svcEl.title = `MariaDB (${d.mariadb && d.mariadb.running ? "running" : "idle"}) & Local SMTP on port ${(d.smtp && d.smtp.port) || 1025}`;
      const runningSites = Number(d.running_sites || 0);
      const stoppingAll = state.busyActions.has("stop-all");
      stopAllBtn.hidden = runningSites <= 0 && !stoppingAll;
      stopAllBtn.disabled = stoppingAll;
      stopAllBtn.innerHTML = stoppingAll
        ? `<span class="mini-spinner" style="width:10px;height:10px;border-width:1.5px;margin-right:4px;vertical-align:-1px"></span>Stopping…`
        : "Stop All";
      foot.textContent = d.home || "";
      foot.title = trayTooltip;
    } else {
      dot.className = "dot dot-error";
      stText.textContent = "Offline";
      ramSep.hidden = true;
      ramEl.textContent = "";
      svcEl.textContent = "Background service offline";
      svcEl.title = "Click Start Service in the banner above to reconnect.";
      stopAllBtn.hidden = true;
      foot.textContent = (state.appInfo && state.appInfo.home) || "";
      foot.title = trayTooltip;
    }
  }

  // --- Main View Router ---
  function renderView() {
    closeOpenCustomSelect(false);
    const container = document.getElementById("viewContainer");
    if (state.view === "setup") {
      container.innerHTML = renderSetupView();
      bindSetupViewEvents();
    } else if (state.view === "sites") {
      container.innerHTML = renderEmptyWelcomeView();
      bindEmptyWelcomeEvents();
    } else if (state.view === "create") {
      container.innerHTML = renderCreateSiteView();
      bindCreateSiteViewEvents();
    } else if (state.view === "creating") {
      container.innerHTML = renderCreatingSiteView();
      bindCreatingSiteViewEvents();
    } else if (state.view === "detail") {
      container.innerHTML = renderDetailView();
      bindDetailViewEvents();
    } else if (state.view === "mcp") {
      container.innerHTML = renderMCPView();
      bindMCPViewEvents();
    } else if (state.view === "tools") {
      container.innerHTML = renderToolsView();
      bindToolsViewEvents();
    }
    enhanceCustomSelects(container);
    renderJobsStrip();
    syncElapsedTicker();
  }

  // --- VIEW 0: Welcoming First-Time Engine Setup Screen ---
  async function startFirstTimeSetup() {
    state.view = "setup";
    state.setupState.error = null;
    state.setupState.completed = false;
    if (!state.setupState.startedAt) {
      state.setupState.startedAt = Date.now();
    }
    renderSidebar();
    renderView();

    if (state.setupState.jobId && state.activeJobs.has(state.setupState.jobId)) {
      ensureJobPolling();
      return;
    }

    const res = await api().InitDefaultRuntimes();
    if (!res.ok) {
      state.setupState.error = res.error || {
        code: "INIT_FAILED",
        message: "Failed to start first-time engine setup.",
        hint: "Check your internet connection and click Retry Setup.",
      };
      renderView();
      return;
    }
    state.setupState.jobId = res.data.job_id;
    state.setupState.startedAt = Date.now();
    state.setupState.progress = Math.max(5, Number(res.data.progress || 5));
    trackJob(res.data, "First-time engine setup");
    renderView();
  }

  function renderSetupView() {
    const rtItems = (state.runtimes && Array.isArray(state.runtimes.runtimes) ? state.runtimes.runtimes : []);
    const byId = new Map(rtItems.map((r) => [r.id, r]));
    const runtimesDir =
      (state.runtimes && state.runtimes.runtimes_dir) ||
      (state.appInfo && state.appInfo.runtimes_dir) ||
      ((state.appInfo && state.appInfo.home) ? `${state.appInfo.home}\\runtimes` : "");

    const rows = DEFAULT_RUNTIME_CHECKLIST.map((item) => {
      const info = byId.get(item.id);
      const installed = !!(info && info.installed);
      const liveState = (info && info.install_state) || (installed ? "installed" : "pending");
      let statusKind = "pending";
      let statusLabel = "Waiting";
      if (installed || liveState === "installed" || liveState === "cached") {
        statusKind = "done";
        statusLabel = liveState === "cached" ? "Cached" : "Ready";
      } else if (liveState === "extracting") {
        statusKind = "active";
        statusLabel = "Extracting…";
      } else if (liveState === "downloading") {
        statusKind = "active";
        statusLabel = fmtDownloadProgress(info && info.downloaded_bytes, info && info.total_bytes, info && info.bytes_per_sec);
      } else if (liveState === "failed") {
        statusKind = "failed";
        statusLabel = "Failed";
      }
      return {
        ...item,
        version: info ? info.version : "",
        statusKind,
        statusLabel,
      };
    });

    const readyCount = rows.filter((r) => r.statusKind === "done").length;
    const computedPct = Math.round((readyCount / rows.length) * 100);
    const pct = state.setupState.completed
      ? 100
      : Math.max(5, Math.min(99, Math.max(Number(state.setupState.progress || 5), computedPct)));
    const elapsed = state.setupState.startedAt ? formatElapsed(Date.now() - state.setupState.startedAt) : "0:00";
    const err = state.setupState.error;
    const friendlyErr = err ? friendlyApiError(err, "Setup could not finish.") : null;

    return `
      <div class="setup-shell">
        <div class="setup-card">
          <div class="setup-card-head">
            <div class="setup-badge-icon">${ICONS.server}</div>
            <div class="setup-head-text">
              <h1>Setting up SleekLocal Press</h1>
              <p>One-time setup — takes about a minute. Downloading and verifying your core WordPress tools in parallel.</p>
            </div>
            <span class="elapsed-pill tabular" id="liveElapsedTimer">${esc(elapsed)}</span>
          </div>

          <div class="setup-progress-block">
            <div class="setup-progress-meta">
              <span class="setup-progress-label">${
                err
                  ? "Setup paused — action required"
                  : state.setupState.completed
                    ? "All default tools installed and verified!"
                    : `Installing core tools (${readyCount} of ${rows.length} ready)…`
              }</span>
              <span class="setup-progress-pct tabular">${pct}%</span>
            </div>
            <div class="progress-track-lg">
              <div class="progress-fill-lg ${err ? "is-error" : ""}" style="width:${pct}%"></div>
            </div>
          </div>

          <div class="setup-checklist">
            ${rows
              .map(
                (r) => `
              <div class="setup-check-row is-${r.statusKind}">
                <span class="step-marker step-marker-${r.statusKind}">
                  ${
                    r.statusKind === "done"
                      ? ICONS.check
                      : r.statusKind === "active"
                        ? `<span class="mini-spinner"></span>`
                        : r.statusKind === "failed"
                          ? ICONS.close
                          : `<span class="step-dot-idle"></span>`
                  }
                </span>
                <div class="setup-check-main">
                  <div class="setup-check-title">
                    <span>${esc(r.name)}</span>
                    ${r.version ? `<span class="setup-ver tabular">v${esc(r.version)}</span>` : ""}
                  </div>
                  <div class="setup-check-desc">${esc(r.desc)}</div>
                </div>
                <span class="pill tabular ${
                  r.statusKind === "done"
                    ? "pill-success"
                    : r.statusKind === "active"
                      ? "pill-accent"
                      : r.statusKind === "failed"
                        ? "pill-danger"
                        : "pill-subtle"
                }">${esc(r.statusLabel)}</span>
              </div>
            `
              )
              .join("")}
          </div>

          ${
            runtimesDir
              ? `<div class="runtime-path-bar">
                   <span style="color:var(--text-muted);flex-shrink:0">Storage folder:</span>
                   <span class="runtime-path-code selectable" title="${esc(runtimesDir)}">${esc(runtimesDir)}</span>
                   <button type="button" class="btn btn-subtle btn-sm" id="btnSetupOpenRuntimesDir">${ICONS.folder}<span>Open Folder</span></button>
                 </div>`
              : ""
          }

          ${
            friendlyErr
              ? `<div class="alert-danger">
                   <strong>${esc(friendlyErr.title)}</strong>
                   ${friendlyErr.hint ? `<div style="margin-top:4px;opacity:0.9">${esc(friendlyErr.hint)}</div>` : ""}
                 </div>
                 <div class="setup-footer-actions">
                   <button type="button" class="btn btn-primary" id="btnRetrySetup">Retry Setup</button>
                   <button type="button" class="btn btn-subtle" id="btnSkipSetup">Continue to App</button>
                 </div>`
              : `<div class="setup-footnote">Downloaded from official sources and verified for authenticity before extracting.</div>`
          }
        </div>
      </div>
    `;
  }

  function bindSetupViewEvents() {
    const openDirBtn = document.getElementById("btnSetupOpenRuntimesDir");
    if (openDirBtn) {
      const runtimesDir =
        (state.runtimes && state.runtimes.runtimes_dir) ||
        (state.appInfo && state.appInfo.runtimes_dir) ||
        ((state.appInfo && state.appInfo.home) ? `${state.appInfo.home}\\runtimes` : "");
      openDirBtn.onclick = () => withButtonBusy(openDirBtn, "Opening…", () => openLocalFolder(runtimesDir));
    }
    const retryBtn = document.getElementById("btnRetrySetup");
    if (retryBtn) {
      retryBtn.onclick = () =>
        withButtonBusy(retryBtn, "Retrying…", async () => {
          state.setupState.startedAt = Date.now();
          state.setupState.progress = 5;
          state.setupState.error = null;
          await startFirstTimeSetup();
        });
    }
    const skipBtn = document.getElementById("btnSkipSetup");
    if (skipBtn) {
      skipBtn.onclick = () => switchTopView("sites");
    }
  }

  // --- VIEW 1: Calm Spacious Welcome Empty State (0 Sites) or Offline Recovery ---
  function renderEmptyWelcomeView() {
    if (state.daemonOffline && state.sites.length === 0) {
      return `
        <div class="welcome-empty">
          <div class="welcome-empty-icon" style="background:var(--danger-soft);color:var(--danger)">${ICONS.alertTriangle}</div>
          <h1>Background service is offline</h1>
          <p>SleekLocal Press's lightweight background service needs to be running to list and manage your WordPress sites. Click below to start it.</p>
          <div class="header-actions" style="margin-top:8px">
            <button type="button" class="btn btn-primary" id="btnOfflineStartService">${ICONS.play}<span>Start Background Service</span></button>
            <button type="button" class="btn btn-subtle" id="btnOfflineRetry">${ICONS.refresh}<span>Retry Connection</span></button>
          </div>
        </div>
      `;
    }
    return `
      <div class="welcome-empty">
        <div class="welcome-empty-icon">${ICONS.server}</div>
        <h1>Create your first WordPress site</h1>
        <p>Spin up a local MariaDB 11.4 LTS site or a zero-overhead SQLite Quick Sandbox with trusted HTTPS in seconds, or import an existing LocalWP folder.</p>
        <div class="header-actions" style="margin-top:8px">
          <button type="button" class="btn btn-primary" id="btnEmptyCreate">${ICONS.plus}<span>Create Your First Site</span></button>
          <button type="button" class="btn btn-subtle" id="btnEmptyImport">Import from LocalWP</button>
        </div>
      </div>
    `;
  }

  function bindEmptyWelcomeEvents() {
    const startSvc = document.getElementById("btnOfflineStartService");
    if (startSvc) {
      startSvc.onclick = () => withButtonBusy(startSvc, "Starting service…", handleStartBackgroundService);
    }
    const retrySvc = document.getElementById("btnOfflineRetry");
    if (retrySvc) {
      retrySvc.onclick = () => withButtonBusy(retrySvc, "Connecting…", refreshCore);
    }
    const emptyCreate = document.getElementById("btnEmptyCreate");
    if (emptyCreate) emptyCreate.onclick = () => openCreateSiteView();
    const emptyImport = document.getElementById("btnEmptyImport");
    if (emptyImport) {
      emptyImport.onclick = () => {
        state.toolsTab = "import";
        switchTopView("tools");
      };
    }
  }

  async function handleStartBackgroundService() {
    const r = await api().StartDaemon();
    if (!r.ok) {
      showApiError(r, "Could not start the SleekLocal Press background service");
      return;
    }
    state.daemon = r.data;
    state.daemonOffline = false;
    state.daemonError = null;
    renderDaemonOfflineBanner();
    toast("SleekLocal Press background service is running", "success");
    await refreshCore();
  }

  async function handleToggleSite(slug, start) {
    const key = `toggle:${slug}`;
    if (state.busyActions.has(key)) return;
    state.busyActions.add(key);
    renderSidebar();
    if (state.view === "detail" && state.selectedSlug === slug) renderView();
    try {
      const r = start ? await api().StartSite(slug) : await api().StopSite(slug);
      if (!r.ok) {
        showApiError(r);
      } else {
        const dur = fmtDuration(r.data && r.data.duration_ms);
        toast(start ? `${slug} is running${dur ? ` (${dur})` : ""}` : `${slug} stopped`, "success");
      }
      await refreshCore();
      if (state.view === "detail" && state.selectedSlug === slug) {
        await loadDetailData({ silent: true });
      }
    } finally {
      state.busyActions.delete(key);
      renderSidebar();
      if (state.view === "detail" && state.selectedSlug === slug) renderView();
    }
  }

  async function handleProtectOn(slug, triggerBtn = null) {
    await withButtonBusy(triggerBtn, "Locking…", async () => {
      const r = await api().ProtectSiteOn(slug);
      if (!r.ok) return showApiError(r);
      toast(`AI Lock turned on for ${slug} — AI assistants and CLI edits are now blocked`, "success");
      await refreshCore();
      if (state.view === "detail" && state.selectedSlug === slug) await loadDetailData({ silent: true });
    });
  }

  async function openUnlockProtectModal(slug, triggerBtn = null) {
    let chRes;
    await withButtonBusy(triggerBtn, "Requesting code…", async () => {
      chRes = await api().RequestProtectChallenge(slug);
    });
    if (!chRes || !chRes.ok) return showApiError(chRes);

    openModal(`
      <div class="modal-header">
        <h2>Unlock AI-Locked Site: ${esc(slug)}</h2>
        <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
      </div>
      <p style="margin:0;color:var(--text-muted);font-size:13px">
        AI Locked sites prevent AI coding assistants and CLI commands from modifying or deleting your site by mistake. To confirm you are unlocking it yourself, SleekLocal Press opened a separate Windows popup with a one-time 6-character code.
      </p>
      <div class="callout-subtle">
        <span>Look for the <strong>SleekLocal Press — Protected Site Unlock Code</strong> popup window, then type the 6-character code below (expires in 60s).</span>
      </div>
      <div class="field">
        <label for="unlockCodeInput">Type the 6-character code from the Windows popup</label>
        <input class="input" id="unlockCodeInput" type="text" maxlength="6" autocomplete="off" placeholder="6-character code" style="text-transform:uppercase;font-family:var(--font-mono);letter-spacing:0.15em" />
      </div>
      <div class="modal-footer">
        <button type="button" class="btn btn-subtle" id="btnReissueChallenge">Show Code Again</button>
        <button type="button" class="btn btn-subtle" id="modalCancelBtn">Cancel</button>
        <button type="button" class="btn btn-danger" id="btnConfirmUnlock">Unlock Site</button>
      </div>
    `);

    const closeBtn = document.getElementById("modalCloseBtn");
    const cancelBtn = document.getElementById("modalCancelBtn");
    const reissueBtn = document.getElementById("btnReissueChallenge");
    const unlockBtn = document.getElementById("btnConfirmUnlock");
    const input = document.getElementById("unlockCodeInput");

    closeBtn.onclick = () => closeModal();
    cancelBtn.onclick = () => closeModal();
    reissueBtn.onclick = () =>
      withButtonBusy(reissueBtn, "Sending code…", async () => {
        const r2 = await api().RequestProtectChallenge(slug);
        if (!r2.ok) return showApiError(r2);
        toast("A fresh 6-character code was displayed in the Windows confirmation dialog.", "info");
        input.focus();
      });
    input.focus();

    const submitUnlock = async () => {
      if (unlockBtn.dataset.busy === "1") return;
      const typed = input.value.trim();
      if (typed.length < 6) {
        toast("Enter the 6-character unlock code shown in the Windows popup.", "warning");
        input.focus();
        return;
      }
      modalLocked = true;
      closeBtn.disabled = true;
      cancelBtn.disabled = true;
      reissueBtn.disabled = true;
      try {
        await withButtonBusy(unlockBtn, "Unlocking…", async () => {
          const res = await api().ProtectSiteOff(slug, typed);
          if (!res.ok) {
            showApiError(res);
            return;
          }
          closeModal(true);
          toast(`AI Lock turned off for ${slug} — edits and deletions are now allowed.`, "success");
          await refreshCore();
          if (state.view === "detail" && state.selectedSlug === slug) await loadDetailData({ silent: true });
        });
      } finally {
        modalLocked = false;
        if (document.body.contains(closeBtn)) closeBtn.disabled = false;
        if (document.body.contains(cancelBtn)) cancelBtn.disabled = false;
        if (document.body.contains(reissueBtn)) reissueBtn.disabled = false;
      }
    };
    unlockBtn.onclick = submitUnlock;
    input.onkeydown = (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        submitUnlock();
      }
    };
  }

  function resetCreateForm() {
    state.createForm = {
      slug: "",
      dbMode: "mariadb",
      phpVersion: "8.4",
      blueprint: "",
      group: "",
      adminUser: "admin",
      adminPass: "",
      adminEmail: "",
      https: true,
      advancedOpen: false,
    };
  }

  async function openCreateSiteView(preserveDraft = false) {
    if (state.view === "setup" && state.setupState.jobId && !state.setupState.completed) {
      toast("One-time setup is still finishing — you can create a site as soon as it completes.", "info");
      return;
    }
    if (state.creatingSite && state.creatingSite.status === "running") {
      toast(`Still creating ${state.creatingSite.slug} — wait for it to finish before starting another.`, "info");
      state.view = "creating";
      renderSidebar();
      renderView();
      return;
    }
    if (state.view !== "create" && state.view !== "creating") {
      state.previousView = state.view;
    }
    if (!preserveDraft) {
      resetCreateForm();
    }
    // Switch immediately using cached blueprints (zero dead-click latency), then refresh in background.
    state.view = "create";
    renderSidebar();
    renderView();
    const slugInput = document.getElementById("createSlug");
    if (slugInput) slugInput.focus();

    api().ListBlueprints().then((bpRes) => {
      if (bpRes && bpRes.ok) {
        const nextBps = bpRes.data.blueprints || [];
        const changed = JSON.stringify(nextBps.map((b) => b.name)) !== JSON.stringify((state.blueprints || []).map((b) => b.name));
        state.blueprints = nextBps;
        if (changed && state.view === "create") {
          const sel = document.getElementById("createBlueprint");
          if (sel) {
            const cur = sel.value;
            sel.innerHTML =
              `<option value="">Fresh WordPress Core</option>` +
              nextBps
                .map((b) => `<option value="${esc(b.name)}" ${cur === b.name ? "selected" : ""}>${esc(b.name)} (${fmtBytes(b.size_bytes)})</option>`)
                .join("");
            sel.dispatchEvent(new Event("change"));
          }
        }
      }
    }).catch(() => {});
  }

  // Preserve alias for existing shortcuts/hooks.
  const openCreateSiteModal = openCreateSiteView;

  function cancelCreateSiteView() {
    if (state.previousView === "tools" || state.previousView === "mcp") {
      switchTopView(state.previousView);
      return;
    }
    if (state.sites.length > 0) {
      const target =
        state.selectedSlug && state.sites.some((s) => s.slug === state.selectedSlug)
          ? state.selectedSlug
          : state.sites[0].slug;
      openSiteDetail(target, state.detailTab || "overview");
      return;
    }
    switchTopView("sites");
  }

  function validateSiteName(raw) {
    const val = String(raw || "").trim().toLowerCase();
    if (!val) return { valid: false, empty: true, msg: "" };
    if (val.length < 2 || val.length > 31) {
      return { valid: false, msg: "Use 2 to 31 characters." };
    }
    if (!/^[a-z][a-z0-9-]*[a-z0-9]$/.test(val)) {
      return { valid: false, msg: "Use lowercase letters, numbers, and hyphens (start with a letter, no trailing hyphen)." };
    }
    if (val.includes("--")) {
      return { valid: false, msg: "Avoid consecutive hyphens (--)." };
    }
    if (state.sites.some((s) => s.slug.toLowerCase() === val)) {
      return { valid: false, msg: `A site named "${val}" already exists.` };
    }
    return { valid: true, msg: "" };
  }

  function formatCreatePreviewURL(slug, useHTTPS) {
    const clean = String(slug || "").trim().toLowerCase().replace(/\s+/g, "-") || "my-site";
    return useHTTPS ? `https://${clean}.test` : `http://127.0.0.1:18000`;
  }

  function formatCreateAdvancedSummary(f) {
    const user = (f.adminUser || "admin").trim() || "admin";
    const passText = f.adminPass ? "Custom password" : "Auto password";
    const urlText = formatCreatePreviewURL(f.slug, f.https);
    return `Admin: ${user} · ${passText} · ${urlText}`;
  }

  function renderCreateSiteView() {
    const f = state.createForm;
    const bps = state.blueprints || [];
    const existingGroups = Array.from(
      new Set(state.sites.map((x) => (x.group || "").trim()).filter(Boolean))
    ).sort();
    const previewSlug = f.slug.trim().toLowerCase().replace(/\s+/g, "-") || "my-site";
    const previewURL = formatCreatePreviewURL(f.slug, f.https);
    const valCheck = validateSiteName(f.slug);

    return `
      <header class="workspace-header workspace-header-bordered">
        <div class="workspace-header-left">
          <h1 class="workspace-title">Create New Site</h1>
          <p class="workspace-subtitle">Spin up a clean local WordPress site with an isolated database, fast local PHP engine, and automatic local HTTPS.</p>
        </div>
        <div class="header-actions">
          <button type="button" class="btn btn-ghost" id="btnCancelCreateHeader">${ICONS.arrowLeft}<span>Back</span></button>
        </div>
      </header>

      <div class="workspace-body">
        <div class="create-shell">
          <!-- Site Name + Live URL Preview -->
          <section class="create-card">
            <div class="field">
              <label for="createSlug" class="create-label-lg">Site Name</label>
              <input class="input input-lg ${!valCheck.empty && !valCheck.valid ? "input-error" : ""}" id="createSlug" value="${esc(f.slug)}" placeholder="e.g. my-shop or agency-demo" autocomplete="off" />
              <div class="create-url-row">
                <span class="create-url-preview" id="createUrlPreview">
                  ${f.https ? ICONS.padlock : ICONS.globe}
                  <span id="createUrlPreviewText">${esc(previewURL)}</span>
                </span>
                <span class="${!valCheck.empty && !valCheck.valid ? "field-error-text" : "field-hint"}" id="createSlugHint">
                  ${!valCheck.empty && !valCheck.valid ? esc(valCheck.msg) : "Lowercase letters, numbers, and hyphens (spaces auto-format to hyphens)."}
                </span>
              </div>
            </div>

            <!-- 2-Card Database Engine Picker -->
            <div class="field">
              <label>Database Engine</label>
              <div class="engine-grid">
                <button type="button" class="engine-card ${f.dbMode === "mariadb" ? "selected" : ""}" data-db="mariadb" id="engMaria">
                  <div class="engine-card-title"><span>MariaDB 11.4 LTS</span><span class="pill pill-accent">Default</span></div>
                  <div class="engine-card-desc">Full MySQL compatibility for WooCommerce, major page builders, and client sites (shared low-memory server).</div>
                </button>
                <button type="button" class="engine-card ${f.dbMode === "sqlite" ? "selected" : ""}" data-db="sqlite" id="engSqlite">
                  <div class="engine-card-title"><span>SQLite Quick Sandbox</span></div>
                  <div class="engine-card-desc">Lightweight (no separate database server) — ideal for fast WordPress &amp; plugin experiments.</div>
                </button>
              </div>
            </div>

            <!-- Compact PHP / Blueprint / Group Row -->
            <div class="create-compact-row">
              <div class="field">
                <label for="createPHP">PHP Version</label>
                <select class="select" id="createPHP">
                  <option value="8.4" ${f.phpVersion === "8.4" ? "selected" : ""}>PHP 8.4 (Default)</option>
                  <option value="8.5" ${f.phpVersion === "8.5" ? "selected" : ""}>PHP 8.5</option>
                  <option value="8.6" ${f.phpVersion === "8.6" ? "selected" : ""}>PHP 8.6 (Testing)</option>
                  <option value="8.3" ${f.phpVersion === "8.3" ? "selected" : ""}>PHP 8.3</option>
                  <option value="8.2" ${f.phpVersion === "8.2" ? "selected" : ""}>PHP 8.2 (Legacy)</option>
                  <option value="8.1" ${f.phpVersion === "8.1" ? "selected" : ""}>PHP 8.1 (Legacy)</option>
                </select>
              </div>
              <div class="field">
                <label for="createBlueprint">Starter Blueprint</label>
                <select class="select" id="createBlueprint">
                  <option value="" ${!f.blueprint ? "selected" : ""}>Fresh WordPress Core</option>
                  ${bps
                    .map(
                      (b) =>
                        `<option value="${esc(b.name)}" ${f.blueprint === b.name ? "selected" : ""}>${esc(b.name)} (${fmtBytes(b.size_bytes)})</option>`
                    )
                    .join("")}
                </select>
              </div>
              <div class="field">
                <label for="createGroup">Group (Optional)</label>
                <input class="input" id="createGroup" maxlength="32" value="${esc(f.group)}" placeholder="e.g. Client Sites" autocomplete="off" />
                ${
                  existingGroups.length > 0
                    ? `<div class="quick-chips-row">${existingGroups
                        .slice(0, 5)
                        .map((g) => `<button type="button" class="quick-chip" data-pick-create-group="${esc(g)}">${esc(g)}</button>`)
                        .join("")}</div>`
                    : ""
                }
              </div>
            </div>

            <!-- Collapsible Admin Login & HTTPS Options -->
            <div class="disclosure-card ${f.advancedOpen ? "is-open" : ""}" id="createAdvancedCard">
              <button type="button" class="disclosure-trigger" id="btnToggleAdvanced" aria-expanded="${f.advancedOpen ? "true" : "false"}">
                <span class="disclosure-left">
                  ${ICONS.chevronDown}
                  <span class="disclosure-title">Admin Login &amp; HTTPS Options</span>
                </span>
                <span class="disclosure-summary" id="createAdvancedSummary">${esc(formatCreateAdvancedSummary(f))}</span>
              </button>
              <div class="disclosure-body" id="createAdvancedBody" ${f.advancedOpen ? "" : "hidden"}>
                <div class="admin-cred-grid">
                  <div class="field">
                    <label for="createAdminUser">Admin Username</label>
                    <input class="input" id="createAdminUser" value="${esc(f.adminUser)}" placeholder="admin" autocomplete="off" />
                  </div>
                  <div class="field">
                    <label for="createAdminPass">Admin Password</label>
                    <input class="input" id="createAdminPass" type="text" value="${esc(f.adminPass)}" placeholder="Auto-generate" autocomplete="off" />
                  </div>
                  <div class="field">
                    <label for="createAdminEmail">Admin Email</label>
                    <input class="input" id="createAdminEmail" type="email" value="${esc(f.adminEmail)}" placeholder="admin@${esc(previewSlug)}.test" autocomplete="off" />
                  </div>
                </div>
                <span class="field-hint">Leave Password blank to auto-generate a secure password (displayed once after creation).</span>
                <label class="check-inline" style="margin-top:4px">
                  <input type="checkbox" id="createHTTPS" ${f.https ? "checked" : ""} />
                  <span>Enable local HTTPS (<code id="createHttpsCode">https://${esc(previewSlug)}.test</code>) — falls back cleanly to localhost port if Windows permission is skipped</span>
                </label>
              </div>
            </div>

            <div class="create-actions">
              <button type="button" class="btn btn-subtle" id="btnCancelCreateFooter">Cancel</button>
              <button type="button" class="btn btn-primary btn-create-submit" id="btnSubmitCreate" ${!valCheck.valid ? "disabled" : ""}>
                ${ICONS.plus}<span>Create Site</span>
              </button>
            </div>
          </section>
        </div>
      </div>
    `;
  }

  function bindCreateSiteViewEvents() {
    const f = state.createForm;
    const slugInput = document.getElementById("createSlug");
    const groupInput = document.getElementById("createGroup");
    const phpSel = document.getElementById("createPHP");
    const bpSel = document.getElementById("createBlueprint");
    const adminUserInp = document.getElementById("createAdminUser");
    const adminPassInp = document.getElementById("createAdminPass");
    const adminEmailInp = document.getElementById("createAdminEmail");
    const httpsChk = document.getElementById("createHTTPS");
    const previewWrap = document.getElementById("createUrlPreview");
    const summaryEl = document.getElementById("createAdvancedSummary");
    const hintEl = document.getElementById("createSlugHint");
    const httpsCodeEl = document.getElementById("createHttpsCode");
    const submitBtn = document.getElementById("btnSubmitCreate");
    const cancelHdr = document.getElementById("btnCancelCreateHeader");
    const cancelFtr = document.getElementById("btnCancelCreateFooter");

    const syncLivePreview = (autoFormatSlug = false) => {
      if (autoFormatSlug) {
        const cleaned = slugInput.value.toLowerCase().replace(/\s+/g, "-");
        if (cleaned !== slugInput.value) {
          const pos = slugInput.selectionStart;
          slugInput.value = cleaned;
          try { slugInput.setSelectionRange(pos, pos); } catch {}
        }
      }
      f.slug = slugInput.value;
      f.adminUser = adminUserInp.value;
      f.adminPass = adminPassInp.value;
      f.adminEmail = adminEmailInp.value;
      f.https = httpsChk.checked;
      f.group = groupInput.value;
      f.phpVersion = phpSel.value;
      f.blueprint = bpSel.value;

      const s = f.slug.trim().toLowerCase().replace(/\s+/g, "-") || "my-site";
      adminEmailInp.placeholder = `admin@${s}.test`;
      if (httpsCodeEl) httpsCodeEl.textContent = `https://${s}.test`;
      const urlText = formatCreatePreviewURL(f.slug, f.https);
      if (previewWrap) {
        previewWrap.innerHTML = `${f.https ? ICONS.padlock : ICONS.globe}<span id="createUrlPreviewText">${esc(urlText)}</span>`;
      }
      if (summaryEl) {
        summaryEl.textContent = formatCreateAdvancedSummary(f);
      }
      const check = validateSiteName(f.slug);
      slugInput.classList.toggle("input-error", !check.empty && !check.valid);
      if (hintEl) {
        hintEl.className = !check.empty && !check.valid ? "field-error-text" : "field-hint";
        hintEl.textContent =
          !check.empty && !check.valid
            ? check.msg
            : "Lowercase letters, numbers, and hyphens (spaces auto-format to hyphens).";
      }
      if (submitBtn && !state.busyActions.has("create-site")) {
        submitBtn.disabled = !check.valid;
      }
    };

    cancelHdr.onclick = cancelCreateSiteView;
    cancelFtr.onclick = cancelCreateSiteView;

    document.querySelectorAll("[data-pick-create-group]").forEach((btn) => {
      btn.onclick = () => {
        groupInput.value = btn.dataset.pickCreateGroup || "";
        syncLivePreview(false);
      };
    });

    document.querySelectorAll(".engine-card").forEach((card) => {
      card.onclick = () => {
        f.dbMode = card.dataset.db;
        document.querySelectorAll(".engine-card").forEach((c) => c.classList.toggle("selected", c.dataset.db === f.dbMode));
      };
    });

    const toggleAdvBtn = document.getElementById("btnToggleAdvanced");
    const advCard = document.getElementById("createAdvancedCard");
    const advBody = document.getElementById("createAdvancedBody");
    if (toggleAdvBtn && advCard && advBody) {
      toggleAdvBtn.onclick = () => {
        f.advancedOpen = !f.advancedOpen;
        advCard.classList.toggle("is-open", f.advancedOpen);
        advBody.hidden = !f.advancedOpen;
        toggleAdvBtn.setAttribute("aria-expanded", f.advancedOpen ? "true" : "false");
      };
    }

    slugInput.oninput = () => syncLivePreview(true);
    groupInput.oninput = () => syncLivePreview(false);
    phpSel.onchange = () => syncLivePreview(false);
    bpSel.onchange = () => syncLivePreview(false);
    adminUserInp.oninput = () => syncLivePreview(false);
    adminPassInp.oninput = () => syncLivePreview(false);
    adminEmailInp.oninput = () => syncLivePreview(false);
    httpsChk.onchange = () => syncLivePreview(false);

    const submitCreate = async () => {
      if (state.busyActions.has("create-site")) return;
      syncLivePreview(true);
      const slug = f.slug.trim().toLowerCase();
      const check = validateSiteName(slug);
      if (!check.valid) {
        toast(check.msg || "Please enter a valid site name.", "warning");
        slugInput.focus();
        return;
      }
      state.busyActions.add("create-site");
      cancelHdr.disabled = true;
      cancelFtr.disabled = true;
      try {
        await withButtonBusy(submitBtn, "Starting…", async () => {
          const params = {
            slug,
            db_mode: f.dbMode,
            php_version: f.phpVersion,
            blueprint: f.blueprint,
            group: f.group.trim(),
            https: f.https,
            port_only: !f.https,
            admin_user: f.adminUser.trim() || "admin",
            admin_pass: f.adminPass,
            admin_email: f.adminEmail.trim(),
          };
          const res = await api().CreateSite(params);
          if (!res.ok) {
            showApiError(res);
            return;
          }

          const job = res.data;
          state.creatingSite = {
            jobId: job.job_id,
            slug,
            dbMode: f.dbMode,
            phpVersion: f.phpVersion,
            blueprint: f.blueprint,
            group: f.group.trim(),
            https: f.https,
            startedAt: Date.now(),
            stage: job.stage || (f.https ? "waiting_for_uac_hosts" : "preparing_database"),
            progress: Number(job.progress || 10),
            status: "running",
            error: null,
            result: null,
          };
          state.view = "creating";
          trackJob(job, `Creating site ${slug}`);
          renderSidebar();
          renderView();
        });
      } finally {
        state.busyActions.delete("create-site");
        if (document.body.contains(cancelHdr)) cancelHdr.disabled = false;
        if (document.body.contains(cancelFtr)) cancelFtr.disabled = false;
      }
    };

    submitBtn.onclick = submitCreate;
    ["createSlug", "createGroup", "createAdminUser", "createAdminPass", "createAdminEmail"].forEach((id) => {
      const inp = document.getElementById(id);
      if (inp) {
        inp.addEventListener("keydown", (ev) => {
          if (ev.key === "Enter") {
            ev.preventDefault();
            submitCreate();
          }
        });
      }
    });
  }

  function resolveCreateStepIndex(stage, progress) {
    const st = String(stage || "").toLowerCase();
    const pct = Number(progress || 0);
    if (st === "completed" || pct >= 100) return 5;
    if (st === "starting_site" || st === "trusting_local_ssl" || pct >= 86) return 4;
    if (st === "installing_wordpress" || st === "importing_database" || st === "rewriting_urls" || pct >= 74) return 3;
    if (
      st === "extracting_wordpress" ||
      st === "configuring_wordpress" ||
      st === "extracting_archive" ||
      st === "importing_archive" ||
      st === "provisioning_site" ||
      pct >= 32
    ) {
      return 2;
    }
    if (st === "preparing_database" || pct >= 20) return 1;
    return 0;
  }

  function renderCreatingSiteView() {
    const cs = state.creatingSite;
    if (!cs) {
      return `<div class="loading-state">Preparing workspace…</div>`;
    }
    const pct = Math.max(5, Math.min(100, Math.round(Number(cs.progress || 10))));
    const elapsed = formatElapsed(Date.now() - (cs.startedAt || Date.now()));
    const isFailed = cs.status === "failed";
    const isDone = cs.status === "completed";
    const activeIdx = isDone ? 5 : resolveCreateStepIndex(cs.stage, pct);
    const waitingUAC =
      !isFailed &&
      !isDone &&
      (cs.stage === "waiting_for_uac_hosts" || cs.stage === "trusting_local_ssl");

    const steps = [
      {
        title: cs.https ? "Configure local domain & hosts routing" : "Allocate local port routing",
        activeDetail: cs.https
          ? "Waiting for Windows permission to register local domain in hosts…"
          : "Reserving dedicated localhost port…",
        doneDetail: cs.https ? `https://${cs.slug}.test configured` : "Localhost port mode selected",
      },
      {
        title: cs.dbMode === "sqlite" ? "Prepare SQLite sandbox & runtimes" : "Start MariaDB & create isolated database",
        activeDetail:
          cs.dbMode === "sqlite"
            ? "Verifying PHP & SQLite drop-in…"
            : "Starting MariaDB 11.4 LTS and provisioning database & credentials…",
        doneDetail: cs.dbMode === "sqlite" ? "SQLite sandbox ready" : "Database & credentials created",
      },
      {
        title: cs.blueprint ? `Extract blueprint "${cs.blueprint}" & configure` : "Extract WordPress core & write config",
        activeDetail:
          cs.stage === "configuring_wordpress"
            ? "Writing wp-config.php, fresh security keys & local helpers…"
            : `Extracting WordPress files (${pct}%)…`,
        doneDetail: "WordPress files, wp-config.php & php.ini ready",
      },
      {
        title: cs.blueprint ? "Import database & rewrite local URLs" : "Install WordPress & admin account",
        activeDetail: cs.blueprint
          ? "Importing database & updating site URLs…"
          : "Running WordPress installer & setting up admin account…",
        doneDetail: "WordPress installed and configured",
      },
      {
        title: cs.https ? "Start PHP/Caddy & trust local SSL" : "Start PHP & local web server",
        activeDetail:
          cs.stage === "trusting_local_ssl"
            ? "Checking Windows HTTPS certificate trust…"
            : "Starting PHP and local web server…",
        doneDetail: "Site live and ready",
      },
    ];

    const stackSummary = [
      `PHP ${cs.phpVersion || "8.4"}`,
      cs.dbMode === "sqlite" ? "SQLite Sandbox" : "MariaDB 11.4 LTS",
      cs.https ? `https://${cs.slug}.test` : "Localhost Port",
    ].join(" · ");

    return `
      <div class="creating-shell">
        <div class="creating-card">
          <div class="creating-head">
            <div class="creating-head-left">
              <div class="creating-title-row">
                <span class="dot ${isFailed ? "dot-error" : isDone ? "dot-running" : "dot-creating"}"></span>
                <h1>${isFailed ? `Could not create ${esc(cs.slug)}` : isDone ? `${esc(cs.slug)} is ready!` : `Creating ${esc(cs.slug)}`}</h1>
              </div>
              <div class="creating-sub tabular">${esc(stackSummary)}</div>
            </div>
            <span class="elapsed-pill tabular" id="liveElapsedTimer">${esc(elapsed)}</span>
          </div>

          <div class="setup-progress-block">
            <div class="setup-progress-meta">
              <span class="setup-progress-label">${
                isFailed
                  ? "Provisioning stopped"
                  : isDone
                    ? "Opening your new WordPress site…"
                    : esc(formatJobStage(cs.stage))
              }</span>
              <span class="setup-progress-pct tabular">${pct}%</span>
            </div>
            <div class="progress-track-lg">
              <div class="progress-fill-lg ${isFailed ? "is-error" : ""}" style="width:${pct}%"></div>
            </div>
          </div>

          ${
            waitingUAC
              ? `<div class="uac-hint-banner">
                   <span class="uac-hint-icon">${ICONS.shield}</span>
                   <div>
                     <strong>Windows permission prompt waiting</strong> — look at your Windows taskbar for the pulsing UAC shield icon to allow local HTTPS. Declining safely falls back to localhost port mode.
                   </div>
                 </div>`
              : ""
          }

          <ol class="stepper-list">
            ${steps
              .map((st, idx) => {
                let kind = "pending";
                if (idx < activeIdx) kind = "done";
                else if (idx === activeIdx) kind = isFailed ? "failed" : "active";
                const detail =
                  kind === "done"
                    ? st.doneDetail
                    : kind === "active"
                      ? st.activeDetail
                      : kind === "failed"
                        ? "Failed during this step"
                        : "";
                return `
                  <li class="stepper-item is-${kind}">
                    <span class="step-marker step-marker-${kind}">
                      ${
                        kind === "done"
                          ? ICONS.check
                          : kind === "active"
                            ? `<span class="mini-spinner"></span>`
                            : kind === "failed"
                              ? ICONS.close
                              : `<span class="step-dot-idle"></span>`
                      }
                    </span>
                    <div class="stepper-body">
                      <div class="stepper-title">${esc(st.title)}</div>
                      ${detail ? `<div class="stepper-detail">${esc(detail)}</div>` : ""}
                    </div>
                  </li>
                `;
              })
              .join("")}
          </ol>

          ${
            isFailed && cs.error
              ? (() => {
                  const fe = friendlyApiError(cs.error, "Site creation failed.");
                  return `<div class="alert-danger">
                    <strong>${esc(fe.title)}</strong>
                    ${fe.hint ? `<div style="margin-top:4px;opacity:0.9">${esc(fe.hint)}</div>` : ""}
                  </div>
                  <div class="setup-footer-actions">
                    <button type="button" class="btn btn-primary" id="btnRetryCreateSite">Edit &amp; Try Again</button>
                    <button type="button" class="btn btn-subtle" id="btnBackAfterCreateFail">Back to Sites</button>
                  </div>`;
                })()
              : ""
          }
        </div>
      </div>
    `;
  }

  function bindCreatingSiteViewEvents() {
    const retryBtn = document.getElementById("btnRetryCreateSite");
    if (retryBtn) {
      retryBtn.onclick = () => {
        state.creatingSite = null;
        openCreateSiteView(true);
      };
    }
    const backBtn = document.getElementById("btnBackAfterCreateFail");
    if (backBtn) {
      backBtn.onclick = () => {
        state.creatingSite = null;
        switchTopView("sites");
      };
    }
  }

  function openSiteContextMenu(x, y, site) {
    closeOpenCustomSelect(false);
    const menu = document.getElementById("siteCtxMenu");
    if (!menu) return;
    const running = site.status === "running";
    const edName = activeEditorLabel();
    menu.innerHTML = `
      <button type="button" class="ctx-menu-item" data-ctx="open-url">${ICONS.globe}<span>Open Site</span></button>
      <button type="button" class="ctx-menu-item" data-ctx="wp-admin" ${!running ? "disabled" : ""}>${ICONS.wpAdmin}<span>WP Admin</span></button>
      <button type="button" class="ctx-menu-item" data-ctx="shell">${ICONS.terminal}<span>Site Shell</span></button>
      <button type="button" class="ctx-menu-item" data-ctx="editor">${ICONS.codeEditor}<span>Open in ${esc(edName)}</span></button>
      <button type="button" class="ctx-menu-item" data-ctx="folder">${ICONS.folder}<span>Open Folder</span></button>
      <div class="ctx-menu-sep"></div>
      <button type="button" class="ctx-menu-item" data-ctx="toggle">${running ? ICONS.stop : ICONS.play}<span>${running ? "Stop Site" : "Start Site"}</span></button>
      <button type="button" class="ctx-menu-item" data-ctx="meta">${ICONS.tag}<span>Edit Group &amp; Tags</span></button>
    `;
    menu.hidden = false;
    const rect = menu.getBoundingClientRect();
    const left = Math.min(x, window.innerWidth - rect.width - 10);
    const top = Math.min(y, window.innerHeight - rect.height - 10);
    menu.style.left = `${Math.max(8, left)}px`;
    menu.style.top = `${Math.max(38, top)}px`;

    menu.querySelectorAll("[data-ctx]").forEach((btn) => {
      btn.onclick = async () => {
        const act = btn.dataset.ctx;
        closeSiteContextMenu();
        if (act === "open-url") {
          await openExternalURL(site.url);
        } else if (act === "wp-admin") {
          toast(`Opening WP Admin for ${site.slug}…`, "info");
          const r = await api().OpenWPAdmin(site.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened WP Admin for ${site.slug}`, "success");
        } else if (act === "shell") {
          toast(`Opening Site Shell for ${site.slug}…`, "info");
          const r = await api().OpenSiteShell(site.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened Site Shell for ${site.slug}`, "success");
        } else if (act === "editor") {
          const r = await api().OpenSiteInEditor(site.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened ${site.slug} in ${r.data.editor}`, "success");
        } else if (act === "folder") {
          const d = await api().GetSiteDetail(site.slug);
          if (!d.ok) return showApiError(d);
          if (d.data && d.data.public_dir) await openLocalFolder(d.data.public_dir);
        } else if (act === "toggle") {
          handleToggleSite(site.slug, !running);
        } else if (act === "meta") {
          openEditMetadataModal(site);
        }
      };
    });
  }

  function openEditMetadataModal(site) {
    const existingGroups = Array.from(
      new Set(state.sites.map((x) => (x.group || "").trim()).filter(Boolean))
    ).sort();
    let draftTags = (Array.isArray(site.tags) ? site.tags : []).map((t) => ({
      name: String(t.name || ""),
      color: safeTagColor(t.color),
    }));
    let selectedColor = "mint";

    openModal(`
      <div class="modal-header">
        <h2>Group &amp; Tags: ${esc(site.slug)}</h2>
        <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
      </div>
      <div class="field">
        <label for="metaGroupInput">Site Group (optional)</label>
        <input class="input" id="metaGroupInput" maxlength="32" value="${esc(site.group || "")}" placeholder="e.g. Client Sites, WooCommerce, Experiments" autocomplete="off" />
        ${
          existingGroups.length > 0
            ? `<div class="quick-chips-row">${existingGroups
                .map((g) => `<button type="button" class="quick-chip" data-pick-meta-group="${esc(g)}">${esc(g)}</button>`)
                .join("")}</div>`
            : ""
        }
        <span class="field-hint">Sidebar stays flat until at least one site has a group. Leave blank for Ungrouped.</span>
      </div>
      <div class="field">
        <label>Colorful Tags (up to 8)</label>
        <div class="tag-bar" id="metaTagChips"></div>
        <div class="form-row" style="margin-top:6px">
          <input class="input" id="metaNewTagInput" maxlength="24" placeholder="Add tag (e.g. client, staging, woo)…" style="flex:1" autocomplete="off" />
          <div class="color-swatch-row" id="metaColorSwatches" role="radiogroup" aria-label="Tag color">
            ${TAG_PALETTE.map(
              (c) => `<button type="button" class="color-swatch tag-dot-${c} ${c === selectedColor ? "active" : ""}" data-swatch="${c}" title="${c}" aria-label="${c}"></button>`
            ).join("")}
          </div>
          <button type="button" class="btn btn-subtle" id="btnAddMetaTag">Add</button>
        </div>
      </div>
      <div class="modal-footer">
        <button type="button" class="btn btn-subtle" id="modalCancelBtn">Cancel</button>
        <button type="button" class="btn btn-primary" id="btnSaveMetadata">Save Changes</button>
      </div>
    `);

    const renderChips = () => {
      const box = document.getElementById("metaTagChips");
      if (!box) return;
      if (draftTags.length === 0) {
        box.innerHTML = `<span class="field-hint">No tags yet.</span>`;
        return;
      }
      box.innerHTML = draftTags
        .map(
          (t, i) => `
          <span class="tag-pill tag-pill-${safeTagColor(t.color)}">
            <span>${esc(t.name)}</span>
            <button type="button" class="tag-remove-x" data-rm-tag="${i}" aria-label="Remove ${esc(t.name)}">×</button>
          </span>`
        )
        .join("");
      box.querySelectorAll("[data-rm-tag]").forEach((btn) => {
        btn.onclick = () => {
          draftTags.splice(Number(btn.dataset.rmTag), 1);
          renderChips();
        };
      });
    };
    renderChips();

    const closeBtn = document.getElementById("modalCloseBtn");
    const cancelBtn = document.getElementById("modalCancelBtn");
    const saveBtn = document.getElementById("btnSaveMetadata");
    closeBtn.onclick = () => closeModal();
    cancelBtn.onclick = () => closeModal();

    document.querySelectorAll("[data-pick-meta-group]").forEach((btn) => {
      btn.onclick = () => {
        document.getElementById("metaGroupInput").value = btn.dataset.pickMetaGroup || "";
      };
    });

    document.querySelectorAll("#metaColorSwatches .color-swatch").forEach((sw) => {
      sw.onclick = () => {
        selectedColor = sw.dataset.swatch;
        document.querySelectorAll("#metaColorSwatches .color-swatch").forEach((b) => b.classList.toggle("active", b.dataset.swatch === selectedColor));
      };
    });

    const addTag = () => {
      const inp = document.getElementById("metaNewTagInput");
      const name = inp.value.trim();
      if (!name) return;
      if (draftTags.length >= 8) {
        toast("Maximum 8 tags per site.", "warning");
        return;
      }
      if (draftTags.some((t) => t.name.toLowerCase() === name.toLowerCase())) {
        inp.value = "";
        return;
      }
      draftTags.push({ name, color: selectedColor });
      inp.value = "";
      renderChips();
    };
    document.getElementById("btnAddMetaTag").onclick = addTag;
    document.getElementById("metaNewTagInput").onkeydown = (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        addTag();
      }
    };

    saveBtn.onclick = async () => {
      // Auto-add any typed but unclicked tag so user input is never silently discarded!
      addTag();
      const group = document.getElementById("metaGroupInput").value.trim();
      modalLocked = true;
      closeBtn.disabled = true;
      cancelBtn.disabled = true;
      try {
        await withButtonBusy(saveBtn, "Saving…", async () => {
          const r = await api().SetSiteMetadata(site.slug, group, draftTags);
          if (!r.ok) {
            showApiError(r);
            return;
          }
          closeModal(true);
          toast(`Updated group & tags for ${site.slug}`, "success");
          await refreshCore();
          if (state.view === "detail" && state.selectedSlug === site.slug) await loadDetailData({ silent: true });
        });
      } finally {
        modalLocked = false;
        if (document.body.contains(closeBtn)) closeBtn.disabled = false;
        if (document.body.contains(cancelBtn)) cancelBtn.disabled = false;
      }
    };
  }

  // --- VIEW 2: Site Detail (Compact 2-Row Header + Underlined Tabs with Live Badges) ---
  function renderDetailView() {
    const s = state.siteDetail;
    if (!s) return `<div class="loading-state"><span class="mini-spinner" style="margin-right:8px;vertical-align:-2px"></span>Loading site…</div>`;
    const running = s.status === "running";
    const busy = state.busyActions.has(`toggle:${s.slug}`);
    const wpUpdating = isJobKindRunning("site_core_update", s.slug) || isJobKindRunning("site_core_update", "");
    const isHTTPS = String(s.url || "").startsWith("https://");

    const mountCount = Array.isArray(s.mounts) ? s.mounts.length : 0;
    const tabs = [
      ["overview", "Overview", null, false],
      ["snapshots", "Backups", state.tabCounts.snapshots, false],
      ["logs", "Live Logs", null, false],
      ["mail", "Mail Inbox", state.tabCounts.mail, true],
      ["mounts", "Linked Folders", mountCount > 0 ? mountCount : null, false],
      ["dev", "PHP & Settings", null, false],
      ["share", "Share & Clone", null, false],
    ];

    let tabBody = "";
    if (state.detailTab === "overview") tabBody = renderTabOverview(s);
    else if (state.detailTab === "snapshots") tabBody = renderTabSnapshots(s);
    else if (state.detailTab === "logs") tabBody = renderTabLogs(s);
    else if (state.detailTab === "mail") tabBody = renderTabMail(s);
    else if (state.detailTab === "mounts") tabBody = renderTabMounts(s);
    else if (state.detailTab === "dev") tabBody = renderTabDev(s);
    else if (state.detailTab === "share") tabBody = renderTabShare(s);

    const isMailSplit = state.detailTab === "mail" && state.mail && (state.mail.messages || []).length > 0;

    return `
      <header class="workspace-header workspace-header-site">
        <!-- Row 1: Identity + URL + AI Lock + Group/Tags (left) | WP Admin + Start/Stop (right) -->
        <div class="site-header-row1">
          <div class="site-header-identity">
            <h1 class="workspace-title" title="${esc(s.slug)}">${esc(s.slug)}</h1>
            <span class="url-pill-group">
              <button type="button" class="url-pill" id="btnDetailOpenURL" title="Open ${esc(s.url)} in browser">
                ${isHTTPS ? ICONS.padlock : ICONS.globe}
                <span>${esc(s.url)}</span>
                <span class="url-pill-arrow" aria-hidden="true">↗</span>
              </button>
              <button type="button" class="url-pill-copy" id="btnDetailCopyURL" title="Copy site URL" aria-label="Copy site URL">${ICONS.copy}</button>
            </span>
            <button type="button" class="pill ${s.protected ? "pill-warning" : "pill-subtle"} pill-btn" id="btnDetailProtect" title="${s.protected ? "AI Locked — protected against accidental AI assistant or CLI edits. Click to unlock." : "Lock site to protect it from accidental AI assistant or CLI edits"}">
              ${s.protected ? ICONS.lock : ICONS.unlock}
              <span>${s.protected ? "AI Locked" : "Unlocked"}</span>
            </button>
            ${
              s.wp_update_available
                ? `<button type="button" class="pill pill-warning pill-btn" id="btnDetailWPUpdate" ${wpUpdating ? "disabled" : ""} title="Update WordPress core to ${esc(s.wp_latest_version)}">${wpUpdating ? `<span class="mini-spinner"></span><span>Updating…</span>` : `WP Update → ${esc(s.wp_latest_version)}`}</button>`
                : ""
            }
            ${s.group ? `<span class="pill pill-subtle">${esc(s.group)}</span>` : ""}
            ${(Array.isArray(s.tags) ? s.tags : [])
              .map((t) => `<span class="tag-pill tag-pill-${safeTagColor(t.color)}">${esc(t.name)}</span>`)
              .join("")}
            <button type="button" class="tag-edit-btn" id="btnEditSiteMeta" title="Assign site group and colorful tag badges">+ Group / Tags</button>
          </div>

          <div class="site-header-primary">
            <button type="button" class="btn btn-primary" id="btnDetailWPAdmin" ${!running ? "disabled" : ""} title="${running ? "1-click auto-login to WP Admin" : "Start this site first to open WP Admin"}">
              ${ICONS.wpAdmin}
              <span>WP Admin</span>
            </button>
            <button type="button" class="btn ${running ? "btn-subtle" : "btn-status-start"}" id="btnDetailToggleRun" ${busy ? "disabled" : ""}>
              ${busy ? `<span class="mini-spinner"></span>` : running ? ICONS.stop : ICONS.play}
              <span>${busy ? (running ? "Stopping…" : "Starting…") : running ? "Stop" : "Start"}</span>
            </button>
          </div>
        </div>

        <!-- Row 2: Compact Quick Tools (left) | Single-Line Clickable Site Path (right) -->
        <div class="site-header-row2">
          <div class="site-header-toolbar">
            <button type="button" class="btn btn-subtle btn-sm" id="btnDetailSiteShell" title="Open terminal inside this site with wp, php, mariadb, and sleek ready">
              ${ICONS.terminal}
              <span>Site Shell</span>
            </button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnDetailOpenEditor" title="Open site folder in ${esc(activeEditorLabel())}">
              ${ICONS.codeEditor}
              <span>${esc(activeEditorLabel())}</span>
            </button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnDetailAdminer" title="Open Database in Adminer — 1-click login">
              ${ICONS.database}
              <span>Database</span>
            </button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnDetailOpenFolder" title="Open site folder in File Explorer">
              ${ICONS.folder}
              <span>Folder</span>
            </button>
          </div>
          ${
            s.public_dir
              ? `<button type="button" class="workspace-path-btn" id="btnDetailCopyPath" title="Click to copy path: ${esc(s.public_dir)}">${esc(s.public_dir)}</button>`
              : ""
          }
        </div>
      </header>

      <nav class="tabs-bar" aria-label="Site sections">
        ${tabs
          .map(
            ([id, label, count, accentBadge]) =>
              `<button type="button" class="tab-btn ${state.detailTab === id ? "active" : ""}" data-tab="${id}">
                <span>${label}</span>
                ${typeof count === "number" && count > 0 ? `<span class="tab-badge tabular${accentBadge ? " tab-badge-accent" : ""}">${count}</span>` : ""}
              </button>`
          )
          .join("")}
      </nav>

      <div class="workspace-body ${isMailSplit ? "workspace-body-mail" : ""}">
        ${tabBody}
      </div>
    `;
  }

  function renderTabOverview(s) {
    const running = s.status === "running";
    const dbCurrent = s.db_mode === "sqlite" ? "sqlite" : s.db_version || "11.4";
    const healthTitle =
      running && s.http_reachable
        ? `HTTP ${s.http_status_code} · ${s.http_latency_ms} ms`
        : running
          ? "Probing local site response…"
          : "Site is stopped";
    const healthSub = running
      ? s.http_reachable
        ? "Online · Ready"
        : s._hydrating
          ? "Checking status…"
          : "Starting up…"
      : "0 active workers";
    const wpOptions = Array.from(
      new Set(
        [
          s.wp_latest_version || "",
          s.wp_version || "",
          "6.8.1",
          "6.7.2",
          "6.6.2",
          "6.5.5",
        ].filter(Boolean)
      )
    );
    const lockHint = s.protected ? "Unlock AI Lock in the site header to change this setting" : "";

    return `
      <div class="flat-stat-strip">
        <div class="flat-stat-cell">
          <div class="stat-label">Status</div>
          <div class="stat-value" style="display:flex;align-items:center;gap:7px">
            <span class="dot ${running ? "dot-running" : "dot-stopped"}"></span>
            <span>${running ? "Running" : "Stopped"}</span>
          </div>
          <div class="stat-sub" title="${esc(healthTitle)}">${esc(healthSub)}</div>
        </div>
        <div class="flat-stat-cell">
          <div class="stat-label">Site Memory</div>
          <div class="stat-value tabular">${running ? fmtMBDetailed(s.ram_mb) : "0 MB"}</div>
          <div class="stat-sub tabular">${running ? `${s.workers_running} PHP worker${s.workers_running === 1 ? "" : "s"} active${Number(s.respawns || 0) > 0 ? ` · ${s.respawns} auto-restart${s.respawns === 1 ? "" : "s"}` : ""}` : "Idle"}</div>
        </div>
        <div class="flat-stat-cell">
          <div class="stat-label">Stack</div>
          <div class="stat-value tabular">PHP ${esc(s.php_version)} · WP ${esc(s.wp_version || "—")}</div>
          <div class="stat-sub">${s.db_mode === "sqlite" ? "SQLite Quick Sandbox" : `MariaDB ${esc(s.db_version)}`}</div>
        </div>
        <div class="flat-stat-cell">
          <div class="stat-label">Backups</div>
          <div class="stat-value tabular">${fmtMBDetailed(s.snapshots_mb)}</div>
          <div class="stat-sub tabular">${(s.mounts || []).length} linked folder${(s.mounts || []).length === 1 ? "" : "s"}</div>
        </div>
      </div>

      <div class="split-2">
        <section class="section-block split-col-left">
          <div>
            <h3 class="section-title">Runtime Versions</h3>
            <p class="section-desc">Switch PHP, WordPress, or database version. A safety backup is saved automatically before switching.</p>
          </div>
          <div class="stack-14">
            <div class="form-row">
              <div class="field">
                <label for="selPHP">PHP Version</label>
                <select class="select" id="selPHP">
                  ${["8.4", "8.5", "8.6", "8.3", "8.2", "8.1"]
                    .map((v) => `<option value="${v}" ${s.php_version === v ? "selected" : ""}>PHP ${v}${v === "8.4" ? " (Default)" : v === "8.6" ? " (Testing)" : ""}</option>`)
                    .join("")}
                </select>
              </div>
              <button type="button" class="btn btn-subtle" id="btnSwitchPHP" disabled title="Choose a different PHP version first">Switch PHP</button>
            </div>

            <div class="form-row">
              <div class="field">
                <label for="selDB">Database Engine / Version</label>
                <select class="select" id="selDB">
                  ${[
                    ["11.4", "MariaDB 11.4 LTS (Recommended)"],
                    ["11.8", "MariaDB 11.8"],
                    ["12.3", "MariaDB 12.3"],
                    ["10.11", "MariaDB 10.11 LTS"],
                    ["sqlite", "SQLite Quick Sandbox (no separate DB server)"],
                  ]
                    .map(([v, lbl]) => `<option value="${v}" ${dbCurrent === v ? "selected" : ""}>${lbl}</option>`)
                    .join("")}
                </select>
              </div>
              <button type="button" class="btn btn-subtle" id="btnSwitchDB" disabled title="Choose a different database version first">Migrate DB</button>
            </div>

            <div class="form-row">
              <div class="field">
                <label for="selWPPreset">WordPress Core Version</label>
                <select class="select" id="selWPPreset">
                  ${wpOptions
                    .map((v, i) => `<option value="${esc(v)}" ${s.wp_version === v ? "selected" : ""}>WordPress ${esc(v)}${i === 0 && s.wp_latest_version && v === s.wp_latest_version ? " (Latest Stable)" : ""}${s.wp_version === v ? " · Current" : ""}</option>`)
                    .join("")}
                  <option value="__custom__">Custom version…</option>
                </select>
              </div>
              <button type="button" class="btn btn-subtle" id="btnSwitchWP">Switch WP</button>
            </div>
            <div class="field" id="wpCustomVerRow" hidden>
              <label for="inpWPVer">Custom WordPress Version</label>
              <input class="input tabular" id="inpWPVer" value="" placeholder="e.g. 6.7.2 or 6.6.2" />
            </div>
          </div>
        </section>

        <section class="section-block split-col-right">
          <div>
            <h3 class="section-title">Site Address &amp; Auto-Sleep</h3>
            <p class="section-desc">Updates site URLs automatically (safe for major page builders &amp; Gutenberg) and clears page-builder CSS caches.</p>
          </div>
          <div class="stack-14">
            <div class="form-row">
              <div class="field">
                <label>Current URL ${
                  s.https_enabled && state.daemon
                    ? state.daemon.local_ca_trusted
                      ? `<span class="pill pill-success" style="margin-left:6px">Trusted SSL</span>`
                      : `<span class="pill pill-warning" style="margin-left:6px">SSL Not Trusted</span>`
                    : ""
                }</label>
                <div class="input-recessed selectable">${esc(s.url)}</div>
              </div>
              <button type="button" class="btn btn-subtle" id="btnToggleHTTPS">
                ${s.https_enabled ? "Use 127.0.0.1 Port" : `Enable https://${esc(s.slug)}.test`}
              </button>
            </div>
            ${
              state.domainSwitching
                ? `<div class="uac-hint-banner">
                     <span class="uac-hint-icon">${ICONS.shield}</span>
                     <div><strong>Updating site address…</strong> If Windows shows a pulsing UAC shield on your taskbar, approve it to update local domain routing.</div>
                   </div>`
                : ""
            }
            ${
              s.https_enabled && state.daemon && !state.daemon.local_ca_trusted
                ? `<div class="callout-subtle">
                     <span>Local SSL certificate is not trusted in Windows yet. Approve it (watch for a Windows UAC shield on the taskbar) so browsers open <code>${esc(s.url)}</code> without a warning.</span>
                     <button type="button" class="btn btn-primary btn-sm" id="btnTrustLocalCA">Trust Local SSL</button>
                   </div>`
                : ""
            }

            ${
              s.https_enabled
                ? `<details class="advanced-inline">
                     <summary><span>Advanced Networking (Fixed Local Port: ${esc(s.port)})</span><span>▾</span></summary>
                     <div class="form-row">
                       <div class="field">
                         <label for="inpPort">Fixed Local Port (18000–18999)</label>
                         <input class="input tabular" id="inpPort" value="${esc(s.port)}" placeholder="auto or 18005" />
                       </div>
                       <button type="button" class="btn btn-subtle" id="btnSavePort">Move Port</button>
                     </div>
                   </details>`
                : `<div class="form-row">
                     <div class="field">
                       <label for="inpPort">Fixed Local Port (18000–18999)</label>
                       <input class="input tabular" id="inpPort" value="${esc(s.port)}" placeholder="auto or 18005" />
                     </div>
                     <button type="button" class="btn btn-subtle" id="btnSavePort">Move Port</button>
                   </div>`
            }

            <div class="form-row">
              <div class="field">
                <label for="selIdleStop">Auto-Sleep (Save Memory)</label>
                <select class="select" id="selIdleStop">
                  ${[
                    [0, "Off (Keep running until manually stopped)"],
                    [15, "Sleep site after 15 minutes of inactivity"],
                    [30, "Sleep site after 30 minutes of inactivity"],
                    [60, "Sleep site after 60 minutes of inactivity"],
                  ]
                    .map(([m, lbl]) => `<option value="${m}" ${Number(s.idle_stop_minutes || 0) === m ? "selected" : ""}>${lbl}</option>`)
                    .join("")}
                </select>
              </div>
              <button type="button" class="btn btn-subtle" id="btnSaveIdleStop">Save</button>
            </div>

            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;padding-top:4px">
              <button type="button" class="btn btn-subtle" id="btnFlushCaches" ${s.protected ? "disabled" : ""} title="${lockHint || "Clears WordPress object cache, permalinks, and page-builder CSS caches"}">
                ${ICONS.sparkles}
                <span>Flush Caches</span>
              </button>
              <span class="field-hint">Object cache, permalinks &amp; page-builder CSS</span>
            </div>
          </div>
        </section>
      </div>

      ${
        s.db_mode === "mariadb" && state.dbCreds
          ? `
        <hr class="section-divider" />
        <section class="surface-card">
          <div class="section-head">
            <div>
              <h3 class="section-title">External DB Connection (TablePlus / HeidiSQL / DBeaver)</h3>
              <p class="section-desc">Connect any desktop SQL client using this site's isolated MariaDB credentials (password hidden by default).</p>
            </div>
            <div class="header-actions">
              <button type="button" class="btn btn-subtle btn-sm" id="btnCopyDBConnURL" title="Copy mysql:// connection URL for TablePlus or DBeaver">${ICONS.copy}<span>Copy Connection URL</span></button>
              <span class="pill pill-subtle tabular">MariaDB ${esc(s.db_version)}</span>
            </div>
          </div>
          <div class="db-conn-grid">
            <div class="db-conn-item">
              <span class="db-conn-label">Host</span>
              <span class="db-conn-val selectable">${esc(state.dbCreds.host || "127.0.0.1")}</span>
              <button type="button" class="btn btn-ghost btn-sm" data-copy-db="${esc(state.dbCreds.host || "127.0.0.1")}" data-copy-lbl="DB Host">Copy</button>
            </div>
            <div class="db-conn-item">
              <span class="db-conn-label">Port</span>
              <span class="db-conn-val tabular selectable">${esc(state.dbCreds.port || 3307)}</span>
              <button type="button" class="btn btn-ghost btn-sm" data-copy-db="${esc(state.dbCreds.port || 3307)}" data-copy-lbl="DB Port">Copy</button>
            </div>
            <div class="db-conn-item">
              <span class="db-conn-label">Database</span>
              <span class="db-conn-val selectable">${esc(state.dbCreds.database || "")}</span>
              <button type="button" class="btn btn-ghost btn-sm" data-copy-db="${esc(state.dbCreds.database || "")}" data-copy-lbl="Database name">Copy</button>
            </div>
            <div class="db-conn-item">
              <span class="db-conn-label">Username</span>
              <span class="db-conn-val selectable">${esc(state.dbCreds.username || "")}</span>
              <button type="button" class="btn btn-ghost btn-sm" data-copy-db="${esc(state.dbCreds.username || "")}" data-copy-lbl="DB Username">Copy</button>
            </div>
            <div class="db-conn-item db-conn-item-full">
              <span class="db-conn-label">Password</span>
              <span class="db-conn-val selectable">${state.dbPasswordRevealed && state.dbCreds.password ? esc(state.dbCreds.password) : esc(state.dbCreds.password_masked || "••••••••••••••••")}</span>
              <div class="header-actions">
                <button type="button" class="btn btn-subtle btn-sm" id="btnToggleDBPass">${state.dbPasswordRevealed ? "Hide" : "Reveal"}</button>
                <button type="button" class="btn btn-subtle btn-sm" id="btnCopyDBPass">Copy</button>
              </div>
            </div>
          </div>
        </section>`
          : ""
      }

      <section class="danger-row">
        <div>
          <h3 class="section-title" style="color:var(--danger)">Delete Site</h3>
          <p class="section-desc">Permanently deletes this site's files, local database, and backups. External linked plugin or theme folders are unlinked safely and never deleted.</p>
        </div>
        <button type="button" class="btn btn-danger" id="btnDeleteSite" ${s.protected ? "disabled" : ""} title="${lockHint}">
          ${s.protected ? "Locked (Unlock to Delete)" : "Delete Site"}
        </button>
      </section>
    `;
  }

  function renderTabSnapshots(s) {
    if (state.tabLoading === "snapshots" && !state.snapshots) {
      return `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Loading backups…</span></div>`;
    }
    const snaps = (state.snapshots && state.snapshots.snapshots) || [];
    const lockHint = s.protected ? "Unlock AI Lock in the site header to restore or delete backups" : "";
    return `
      <div class="stack-20">
        <section class="section-block">
          <div>
            <h3 class="section-title">Save Backup</h3>
            <p class="section-desc">Create a quick restore point before updating plugins or themes. Restore rolls your site back in one click (optionally includes themes &amp; plugins, excluding uploads and linked folders).</p>
          </div>
          <div class="form-row">
            <div class="field" style="max-width:340px">
              <label for="snapLabel">Backup Label</label>
              <input class="input" id="snapLabel" placeholder="e.g. before-woocommerce-update" />
            </div>
            <label class="check-inline" style="height:34px">
              <input type="checkbox" id="snapIncludeFiles" />
              <span>Include themes &amp; plugins</span>
            </label>
            <button type="button" class="btn btn-primary" id="btnSaveSnap">Save Backup</button>
          </div>
        </section>

        <hr class="section-divider" style="margin:4px 0" />

        <section class="section-block">
          <div class="section-head">
            <div>
              <h3 class="section-title">Saved Backups (${snaps.length})</h3>
              <p class="section-desc tabular">Total disk used: <strong>${fmtBytes(state.snapshots ? state.snapshots.total_bytes : 0)}</strong> · Automatic backups keep the newest 5; manual backups stay until deleted.</p>
            </div>
            <div class="header-actions">
              <button type="button" class="btn btn-subtle btn-sm" id="btnOpenBackupsFolder">${ICONS.folder}<span>Open Folder</span></button>
              <button type="button" class="btn btn-subtle btn-sm" id="btnRefreshSnaps">${ICONS.refresh}<span>Refresh</span></button>
            </div>
          </div>
          ${
            snaps.length === 0
              ? `<div class="empty-inline">No backups saved for ${esc(s.slug)} yet. Give it a label above and click <strong>Save Backup</strong> before making big plugin or theme changes.</div>`
              : `<div class="flat-list">
                  ${snaps
                    .map(
                      (sn) => `
                    <div class="flat-row">
                      <div class="flat-row-main">
                        <div class="flat-row-title">
                          <span>${esc(sn.label || sn.id)}</span>
                          <span class="pill ${sn.kind === "manual" ? "pill-accent" : "pill-subtle"}">${sn.kind === "manual" ? "Manual" : "Automatic"}</span>
                          <span class="pill pill-subtle">${sn.includes_files ? "DB + Files" : "DB Only"}</span>
                          <span class="pill pill-subtle tabular">${fmtBytes(sn.size_bytes)}</span>
                        </div>
                        <div class="flat-row-sub tabular" title="${esc(sn.created_at)}">${esc(fmtDateTime(sn.created_at))} · ${esc(sn.id)}</div>
                      </div>
                      <div class="flat-row-actions">
                        <button type="button" class="btn btn-subtle btn-sm" data-snap-restore="${esc(sn.id)}" data-snap-label="${esc(sn.label || sn.id)}" ${s.protected ? "disabled" : ""} title="${lockHint}">Restore</button>
                        <button type="button" class="btn btn-danger btn-sm" data-snap-delete="${esc(sn.id)}" data-snap-label="${esc(sn.label || sn.id)}" ${s.protected ? "disabled" : ""} title="${lockHint}">Delete</button>
                      </div>
                    </div>`
                    )
                    .join("")}
                </div>`
          }
        </section>
      </div>
    `;
  }

  function buildHighlightedLogHTML(entries, filterQuery) {
    const q = String(filterQuery || "").trim().toLowerCase();
    const lines = [];
    let hasActualContent = false;
    for (const e of entries || []) {
      if (!e.exists || !String(e.content || "").trim()) continue;
      hasActualContent = true;
      if ((entries || []).length > 1) {
        lines.push({ text: `=== ${e.source} (${e.path}) ===`, cls: "log-line-header" });
      }
      for (const rawLine of String(e.content).split(/\r?\n/)) {
        if (!rawLine) continue;
        if (q && !rawLine.toLowerCase().includes(q)) continue;
        const low = rawLine.toLowerCase();
        let cls = "";
        if (low.includes("fatal") || low.includes("parse error") || low.includes("php error") || low.includes("uncaught") || low.includes(" error:")) {
          cls = "log-line-error";
        } else if (low.includes("warning") || low.includes("deprecated")) {
          cls = "log-line-warn";
        } else if (low.includes("notice") || low.includes("info")) {
          cls = "log-line-notice";
        }
        lines.push({ text: rawLine, cls });
      }
    }
    return { hasActualContent, lines };
  }

  function renderTabLogs(s) {
    if (state.tabLoading === "logs" && !state.logs) {
      return `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Loading logs…</span></div>`;
    }
    const entries = (state.logs && state.logs.entries) || [];
    const { hasActualContent, lines } = buildHighlightedLogHTML(entries, state.logFilter);

    return `
      <div class="stack-14">
        <div class="form-row">
          <div class="field" style="max-width:215px">
            <label for="selLogSource">Log Source</label>
            <select class="select" id="selLogSource">
              ${[
                ["debug", "WordPress debug.log"],
                ["php", "PHP error log"],
                ["caddy", "Web server log"],
                ["all", "All logs"],
              ]
                .map(([v, lbl]) => `<option value="${v}" ${state.logSource === v ? "selected" : ""}>${lbl}</option>`)
                .join("")}
            </select>
          </div>
          <div class="field" style="max-width:130px">
            <label for="selLogSeverity">Severity</label>
            <select class="select" id="selLogSeverity">
              ${[
                ["all", "All Levels"],
                ["fatal", "Fatal"],
                ["error", "Errors"],
                ["warning", "Warnings"],
                ["notice", "Notices"],
              ]
                .map(([v, lbl]) => `<option value="${v}" ${state.logSeverity === v ? "selected" : ""}>${lbl}</option>`)
                .join("")}
            </select>
          </div>
          <div class="field" style="max-width:98px">
            <label for="selLogTail">Lines</label>
            <select class="select" id="selLogTail">
              ${[50, 100, 250, 500]
                .map((n) => `<option value="${n}" ${state.logTail === n ? "selected" : ""}>${n}</option>`)
                .join("")}
            </select>
          </div>
          <div class="field" style="min-width:150px;max-width:220px">
            <label for="inpLogFilter">Keyword Filter</label>
            <input class="input" id="inpLogFilter" type="search" value="${esc(state.logFilter)}" placeholder="Filter log lines…" autocomplete="off" />
          </div>
          <label class="check-inline" style="height:34px">
            <input type="checkbox" id="chkLogAuto" ${state.logAutoRefresh ? "checked" : ""} />
            <span>Auto-refresh (5s)</span>
          </label>
          <label class="check-inline" style="height:34px">
            <input type="checkbox" id="chkLogFollow" ${state.logFollowLatest ? "checked" : ""} />
            <span>Follow latest</span>
          </label>
          <div class="header-actions" style="margin-left:auto">
            <button type="button" class="btn btn-subtle btn-sm" id="btnRefreshLogs">${ICONS.refresh}<span>Refresh</span></button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnCopyLogs" ${!hasActualContent ? "disabled" : ""}>${ICONS.copy}<span>Copy</span></button>
          </div>
        </div>

        ${
          state.logs && state.logs.redacted
            ? `<div class="alert-warn">Sensitive tokens/keys were automatically redacted as <code>«redacted»</code>.</div>`
            : ""
        }

        <div id="logViewerHost">
          ${
            !hasActualContent
              ? `<div class="log-empty-card">
                   <div class="welcome-empty-icon" style="width:36px;height:36px;margin-bottom:2px">${ICONS.checkCircle}</div>
                   <h4>No errors logged yet</h4>
                   <p>Your site is running cleanly. Enable <code>WP_DEBUG_LOG</code> in <strong>PHP &amp; Settings</strong> whenever you want WordPress notices recorded here.</p>
                 </div>`
              : lines.length === 0
                ? `<div class="log-empty-card">
                     <h4>No lines match "${esc(state.logFilter)}"</h4>
                     <p>Clear or adjust your keyword filter to view all recent log lines.</p>
                   </div>`
                : `<pre class="code-box log-viewer-box selectable" id="logViewerPre">${lines
                    .map((l) => `<span class="log-line ${l.cls}">${esc(l.text)}</span>`)
                    .join("\n")}</pre>`
          }
        </div>
      </div>
    `;
  }

  function renderMailPreviewInner(selected) {
    if (!selected) return "";
    return `
      <div class="mail-preview-head">
        <div style="min-width:0">
          <div class="mail-preview-subject">${esc(selected.subject || "(No subject)")}</div>
          <div class="mail-preview-meta">
            <strong>From:</strong> ${esc(selected.sender)} · <strong>To:</strong> ${esc(selected.recipients)} · <span title="${esc(selected.received_at)}">${esc(fmtDateTime(selected.received_at))}</span>
          </div>
        </div>
        <div class="segmented-toggle" role="group" aria-label="Email body format">
          <button type="button" class="${state.mailBodyMode === "html" ? "active" : ""}" id="btnMailModeHtml">HTML</button>
          <button type="button" class="${state.mailBodyMode === "text" ? "active" : ""}" id="btnMailModeText">Plain Text</button>
        </div>
      </div>
      ${
        state.mailBodyMode === "html" && selected.body_html
          ? `<iframe class="mail-iframe" sandbox="" srcdoc="${esc(buildMailSrcdoc(selected.body_html))}"></iframe>`
          : `<pre class="mail-text-body selectable">${esc(selected.body_text || selected.body_html || "(Empty body)")}</pre>`
      }
    `;
  }

  function bindMailPreviewModeButtons() {
    const hBtn = document.getElementById("btnMailModeHtml");
    const tBtn = document.getElementById("btnMailModeText");
    if (hBtn) {
      hBtn.onclick = () => {
        state.mailBodyMode = "html";
        updateMailPreviewInPlace();
      };
    }
    if (tBtn) {
      tBtn.onclick = () => {
        state.mailBodyMode = "text";
        updateMailPreviewInPlace();
      };
    }
  }

  function updateMailPreviewInPlace() {
    const msgs = (state.mail && state.mail.messages) || [];
    const selected = msgs.find((m) => m.id === state.selectedMailId) || msgs[0] || null;
    document.querySelectorAll(".mail-list [data-mail-id]").forEach((el) => {
      el.classList.toggle("active", selected && Number(el.dataset.mailId) === selected.id);
    });
    const preview = document.getElementById("mailPreviewPane");
    if (preview) {
      preview.innerHTML = renderMailPreviewInner(selected);
      bindMailPreviewModeButtons();
    }
  }

  function renderTabMail(s) {
    if (state.tabLoading === "mail" && !state.mail) {
      return `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Loading local inbox…</span></div>`;
    }
    const msgs = (state.mail && state.mail.messages) || [];
    const selected = msgs.find((m) => m.id === state.selectedMailId) || msgs[0] || null;
    const running = s.status === "running";
    const lockHint = s.protected ? "Unlock AI Lock in the site header to clear this inbox" : "";

    return `
      <div class="mail-topbar">
        <div>
          <h3 class="section-title">Captured Local Mail (${msgs.length})</h3>
          <p class="section-desc">Every email sent by WordPress (order receipts, password resets, contact forms) is caught safely locally without sending outside your PC.</p>
        </div>
        <div class="header-actions">
          <button type="button" class="btn btn-subtle btn-sm" id="btnRefreshMail">${ICONS.refresh}<span>Refresh</span></button>
          <button type="button" class="btn btn-danger btn-sm" id="btnClearMail" ${s.protected || msgs.length === 0 ? "disabled" : ""} title="${lockHint}">Clear Inbox</button>
        </div>
      </div>

      ${
        msgs.length === 0
          ? `<div class="empty-inline">No captured emails yet. ${running ? "Trigger a password reset or WooCommerce test email in WordPress to see it appear here immediately." : "Start this site, then trigger a password reset or test email in WordPress to see it captured here."}</div>`
          : `<div class="mail-split">
              <div class="mail-list">
                ${msgs
                  .map(
                    (m) => `
                  <button type="button" class="mail-item ${selected && selected.id === m.id ? "active" : ""}" data-mail-id="${m.id}">
                    <div class="mail-item-subject">${esc(m.subject || "(No subject)")}</div>
                    <div class="mail-item-to">To: ${esc(m.recipients)}</div>
                    <div class="mail-item-meta tabular" title="${esc(m.received_at)}">${esc(fmtDateTime(m.received_at))} · ${fmtBytes(m.raw_size)}</div>
                  </button>`
                  )
                  .join("")}
              </div>
              <div class="mail-preview" id="mailPreviewPane">
                ${renderMailPreviewInner(selected)}
              </div>
            </div>`
      }
    `;
  }

  function renderTabMounts(s) {
    const mounts = s.mounts || [];
    const lockHint = s.protected ? "Unlock AI Lock in the site header to link or unlink folders" : "";
    return `
      <div class="stack-20">
        <section class="section-block">
          <div>
            <h3 class="section-title">Link a Local Plugin or Theme Folder</h3>
            <p class="section-desc">Working on a custom plugin or theme in your editor? Link your project folder directly into this site — edits appear live with zero copying. Unlinking or deleting this site never deletes your original source files.</p>
          </div>
          <div class="form-row">
            <div class="field" style="flex:2">
              <label for="mountDirInput">Local Folder Path</label>
              <div style="display:flex;gap:8px">
                <input class="input" id="mountDirInput" placeholder="D:\\projects\\my-wp-plugin" />
                <button type="button" class="btn btn-subtle" id="btnPickMountDir">Browse…</button>
              </div>
            </div>
            <div class="field" style="max-width:130px">
              <label for="mountTypeSelect">Type</label>
              <select class="select" id="mountTypeSelect">
                <option value="plugin">Plugin</option>
                <option value="theme">Theme</option>
              </select>
            </div>
            <div class="field" style="max-width:170px">
              <label for="mountAsInput">Folder Name (optional)</label>
              <input class="input" id="mountAsInput" placeholder="folder name" />
            </div>
            <button type="button" class="btn btn-primary" id="btnMountAdd" ${s.protected ? "disabled" : ""} title="${lockHint}">Link Folder</button>
          </div>
        </section>

        <hr class="section-divider" style="margin:4px 0" />

        <section class="section-block">
          <h3 class="section-title">Linked Folders (${mounts.length})</h3>
          ${
            mounts.length === 0
              ? `<div class="empty-inline">No linked local folders on ${esc(s.slug)} yet. Link a local plugin or theme folder above to edit code in place without copying files.</div>`
              : `<div class="flat-list">
                  ${mounts
                    .map(
                      (m) => `
                    <div class="flat-row">
                      <div class="flat-row-main">
                        <div class="flat-row-title">
                          <span>${esc(m.name)}</span>
                          <span class="pill pill-accent">${esc(titleCase(m.type))}</span>
                        </div>
                        <div class="flat-row-sub selectable">${esc(m.source_dir)} → ${esc(m.target_path)}</div>
                      </div>
                      <div class="flat-row-actions">
                        <button type="button" class="btn btn-danger btn-sm" data-unmount="${esc(m.name)}" ${s.protected ? "disabled" : ""} title="${lockHint}">Unlink</button>
                      </div>
                    </div>`
                    )
                    .join("")}
                </div>`
          }
        </section>
      </div>
    `;
  }

  function renderTabDev(s) {
    if (state.tabLoading === "dev" && !state.siteConfig) {
      return `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Loading PHP &amp; WordPress settings…</span></div>`;
    }
    const cfg = state.siteConfig || {};
    const isOn = (v) => String(v || "").toLowerCase() === "true" || v === true;
    const lockHint = s.protected ? "Unlock AI Lock in the site header to edit PHP or WordPress settings" : "";

    return `
      <div class="split-2-weighted">
        <section class="section-block split-col-left">
          <div>
            <h3 class="section-title">WordPress &amp; PHP Settings</h3>
            <p class="section-desc">Updates <code>wp-config.php</code> and this site's <code>php.ini</code> cleanly without restarting other sites.</p>
          </div>

          <div class="toggle-list">
            <div class="toggle-row">
              <div>
                <div class="toggle-title">WP_DEBUG</div>
                <div class="field-hint">Enable WordPress debug mode</div>
              </div>
              <label class="switch"><input type="checkbox" id="togWPDebug" data-dev-field="1" ${isOn(cfg.wp_debug) ? "checked" : ""} ${s.protected ? "disabled" : ""} /><span class="slider"></span></label>
            </div>
            <div class="toggle-row">
              <div>
                <div class="toggle-title">WP_DEBUG_LOG</div>
                <div class="field-hint">Write PHP errors to <code>wp-content/debug.log</code> (public web access blocked)</div>
              </div>
              <label class="switch"><input type="checkbox" id="togWPDebugLog" data-dev-field="1" ${isOn(cfg.wp_debug_log) ? "checked" : ""} ${s.protected ? "disabled" : ""} /><span class="slider"></span></label>
            </div>
            <div class="toggle-row">
              <div>
                <div class="toggle-title">WP_DEBUG_DISPLAY</div>
                <div class="field-hint">Display errors directly on HTML pages</div>
              </div>
              <label class="switch"><input type="checkbox" id="togWPDebugDisplay" data-dev-field="1" ${isOn(cfg.wp_debug_display) ? "checked" : ""} ${s.protected ? "disabled" : ""} /><span class="slider"></span></label>
            </div>
            <div class="toggle-row">
              <div>
                <div class="toggle-title">SCRIPT_DEBUG</div>
                <div class="field-hint">Serve unminified WordPress core JS/CSS assets</div>
              </div>
              <label class="switch"><input type="checkbox" id="togScriptDebug" data-dev-field="1" ${isOn(cfg.script_debug) ? "checked" : ""} ${s.protected ? "disabled" : ""} /><span class="slider"></span></label>
            </div>
          </div>

          <div class="php-limits-grid" style="margin-top:4px">
            <div class="field">
              <label for="selEnvType">WP_ENVIRONMENT_TYPE</label>
              <select class="select" id="selEnvType" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${["local", "development", "staging"]
                  .map((v) => `<option value="${v}" ${(cfg.wp_environment_type || "local") === v ? "selected" : ""}>${v}</option>`)
                  .join("")}
              </select>
            </div>
            <div class="field">
              <label for="selMemLimit">memory_limit</label>
              <select class="select" id="selMemLimit" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${["128M", "256M", "512M", "1024M"]
                  .map((v) => `<option value="${v}" ${(cfg.memory_limit || "256M") === v ? "selected" : ""}>${v}</option>`)
                  .join("")}
              </select>
            </div>
            <div class="field">
              <label for="selMaxExec">max_execution_time</label>
              <select class="select" id="selMaxExec" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${[60, 120, 300]
                  .map((v) => `<option value="${v}" ${Number(cfg.max_execution_time || 120) === v ? "selected" : ""}>${v}s</option>`)
                  .join("")}
              </select>
            </div>
            <div class="field">
              <label for="selUploadMax">upload_max_filesize</label>
              <select class="select" id="selUploadMax" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${["64M", "128M", "256M", "512M"]
                  .map((v) => `<option value="${v}" ${(cfg.upload_max_filesize || "128M") === v ? "selected" : ""}>${v}</option>`)
                  .join("")}
              </select>
            </div>
            <div class="field">
              <label for="selPostMax">post_max_size</label>
              <select class="select" id="selPostMax" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${["64M", "128M", "256M", "512M", "1024M"]
                  .map((v) => `<option value="${v}" ${(cfg.post_max_size || "128M") === v ? "selected" : ""}>${v}</option>`)
                  .join("")}
              </select>
            </div>
            <div class="field">
              <label for="selMaxInputVars">max_input_vars</label>
              <select class="select" id="selMaxInputVars" data-dev-field="1" ${s.protected ? "disabled" : ""}>
                ${[1000, 3000, 5000, 10000]
                  .map((v) => `<option value="${v}" ${Number(cfg.max_input_vars || 3000) === v ? "selected" : ""}>${v}</option>`)
                  .join("")}
              </select>
              <span class="field-hint">3000+ for major page builders &amp; WooCommerce</span>
            </div>
          </div>

          <div class="header-actions" style="margin-top:6px;gap:6px">
            <button type="button" class="btn btn-primary btn-sm" id="btnSaveDevConfig" ${s.protected ? "disabled" : ""} title="${lockHint}">Apply Settings</button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnOpenPHPIni" title="Open this site's php.ini file in your default editor">${ICONS.fileCode}<span>Open php.ini</span></button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnOpenWPConfig" title="Open this site's wp-config.php in your default editor">${ICONS.fileCode}<span>Open wp-config.php</span></button>
            <button type="button" class="btn btn-subtle btn-sm" id="btnReloadPHP" title="Restart only this site's PHP engine (< 1s) to load php.ini edits">${ICONS.refresh}<span>Reload PHP</span></button>
          </div>
        </section>

        <section class="section-block split-col-right">
          <div class="stack-14">
            <div>
              <h3 class="section-title">On-Demand ImageMagick (Imagick)</h3>
              <p class="section-desc">ImageMagick (Imagick) — Higher-quality image &amp; PDF thumbnails. Downloaded on demand (~30 MB on disk), OFF by default.</p>
            </div>
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
              <span class="pill ${s.imagick_enabled ? "pill-success" : "pill-subtle"}">${s.imagick_enabled ? `Imagick Active (PHP ${esc(s.php_version)})` : "Imagick OFF (GD Active)"}</span>
            </div>
            <div class="header-actions">
              <button type="button" class="btn ${s.imagick_enabled ? "btn-subtle" : "btn-primary"} btn-sm" id="btnToggleImagick" ${s.protected || state.imagickBusy ? "disabled" : ""} title="${lockHint}">
                ${s.imagick_enabled ? "Disable Imagick" : "Enable Imagick"}
              </button>
            </div>
            <div class="inline-progress-note" id="imagickProgressNote" ${state.imagickBusy ? "" : "hidden"}>
              <span class="mini-spinner"></span>
              <span>Downloading &amp; configuring ImageMagick (~30 MB on disk on first use) — usually takes 15–30 seconds…</span>
            </div>
          </div>

          <hr class="section-divider" style="margin:8px 0" />

          <div class="stack-14">
            <div>
              <h3 class="section-title">On-Demand Xdebug</h3>
              <p class="section-desc">Kept strictly OFF by default so local browsing stays instant. Enabling downloads Xdebug for PHP ${esc(s.php_version)} on demand.</p>
            </div>

            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
              <span class="pill ${s.xdebug_enabled ? "pill-warning" : "pill-subtle"}">${s.xdebug_enabled ? "Xdebug Active (Port 9003)" : "Xdebug OFF (Full Speed)"}</span>
            </div>

            <div class="header-actions">
              <button type="button" class="btn ${s.xdebug_enabled ? "btn-subtle" : "btn-primary"} btn-sm" id="btnToggleXdebug" ${s.protected || state.xdebugBusy ? "disabled" : ""} title="${lockHint}">
                ${s.xdebug_enabled ? "Disable Xdebug" : "Enable Xdebug"}
              </button>
              <button type="button" class="btn btn-subtle btn-sm" id="btnGenVSCode">Generate VS Code launch.json</button>
            </div>
            <div class="inline-progress-note" id="xdebugProgressNote" ${state.xdebugBusy ? "" : "hidden"}>
              <span class="mini-spinner"></span>
              <span>Downloading &amp; configuring Xdebug for PHP ${esc(s.php_version)}…</span>
            </div>

            ${
              state.lastLaunchJSON
                ? `<div class="stack-14" style="margin-top:6px">
                     <div style="display:flex;align-items:center;justify-content:space-between">
                       <span class="section-title" style="font-size:12.5px">VS Code launch.json</span>
                       <button type="button" class="btn btn-subtle btn-sm" id="btnCopyLaunchJSON">${ICONS.copy}<span>Copy JSON</span></button>
                     </div>
                     <pre class="code-box selectable" style="max-height:260px">${esc(state.lastLaunchJSON)}</pre>
                   </div>`
                : ""
            }
          </div>
        </section>
      </div>

      <!-- Sticky Bottom Unsaved-Changes Bar -->
      <div class="unsaved-bar" id="devUnsavedBar" ${state.devDirty ? "" : "hidden"}>
        <div class="unsaved-bar-left">
          <span class="dot dot-creating"></span>
          <span>You have unsaved WordPress &amp; PHP settings</span>
        </div>
        <div class="unsaved-bar-actions">
          <button type="button" class="btn btn-subtle btn-sm" id="btnDiscardDevSticky">Discard</button>
          <button type="button" class="btn btn-primary btn-sm" id="btnApplyDevSticky" ${s.protected ? "disabled" : ""}>Apply Settings</button>
        </div>
      </div>
    `;
  }

  function renderTabShare(s) {
    if (state.tabLoading === "share" && !state.shareState) {
      return `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Checking live preview status…</span></div>`;
    }
    const sh = state.shareState || {};
    const creds = state.lastShareCreds;
    const lockHint = s.protected ? "Unlock AI Lock in the site header to share a live preview link" : "";

    return `
      <div class="split-2">
        <section class="section-block split-col-left">
          <div class="stack-14">
            <div>
              <h3 class="section-title">Clone Site</h3>
              <p class="section-desc">Duplicates files (preserving linked folders safely), creates a fresh database &amp; security keys, and updates all site URLs automatically.</p>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="cloneDestSlug">New Site Name</label>
                <input class="input" id="cloneDestSlug" placeholder="${esc(s.slug)}-staging" />
              </div>
              <button type="button" class="btn btn-primary" id="btnCloneSite">Clone Site</button>
            </div>
          </div>

          <hr class="section-divider" style="margin:10px 0" />

          <div class="stack-14">
            <div>
              <h3 class="section-title">Portable Export &amp; Reusable Blueprint</h3>
              <p class="section-desc">Always excludes local helper plugins (<code>sleek-*.php</code>) and linked folders.</p>
            </div>
            <div>
              <button type="button" class="btn btn-subtle" id="btnExportZip">Export Portable .zip…</button>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="bpNameInput">Blueprint Name</label>
                <input class="input" id="bpNameInput" placeholder="e.g. agency-starter" />
              </div>
              <button type="button" class="btn btn-subtle" id="btnSaveBP">Save Blueprint</button>
            </div>
            <label class="check-inline">
              <input type="checkbox" id="bpSanitizeChk" checked />
              <span>Remove customer data &amp; WooCommerce orders</span>
            </label>
            ${
              state.lastSanitizeSummary && state.lastSanitizeSummary.sanitize_summary
                ? `<div class="alert-warn">
                     Blueprint <strong>${esc(state.lastSanitizeSummary.name)}</strong> sanitized:
                     removed ${state.lastSanitizeSummary.sanitize_summary.removed_non_admin_users} non-admin users,
                     ${state.lastSanitizeSummary.sanitize_summary.stripped_wc_orders} orders.
                     Dev admin password: <code>${esc(state.lastSanitizeSummary.dev_admin_password || "")}</code>
                   </div>`
                : ""
            }
          </div>
        </section>

        <section class="section-block split-col-right">
          <div class="section-head">
            <div>
              <h3 class="section-title">Live Preview Link</h3>
              <p class="section-desc">Temporary password-protected client preview link (auto-expires; blocks admin login shortcuts &amp; remote API access).</p>
            </div>
            <span class="pill ${sh.active ? "pill-success" : "pill-subtle"}">${sh.active ? "Preview Live" : "Off"}</span>
          </div>

          ${
            sh.active
              ? `
                <div class="field">
                  <label>Live Public Preview URL</label>
                  <div style="display:flex;gap:8px">
                    <input class="input" readonly value="${esc(sh.public_url || "")}" />
                    <button type="button" class="btn btn-subtle btn-sm" id="btnCopyShareURL">Copy</button>
                    <button type="button" class="btn btn-subtle btn-sm" id="btnOpenShareURL">Open ↗</button>
                  </div>
                  <span class="field-hint" title="${esc(sh.expires_at || "")}">${esc(fmtRelativeExpiry(sh.expires_at))} · ${sh.auth_enabled ? "Password protection: On" : "Password protection: Off (anyone with link)"}</span>
                </div>
                ${
                  creds && creds.auth_enabled && creds.auth_password
                    ? `
                      <div class="cred-box">
                        <strong style="font-size:12.5px;color:var(--warning-text)">One-Time Preview Credentials (shown once on start)</strong>
                        <div class="cred-row">
                          <span>Username: <span class="cred-code selectable">${esc(creds.auth_username)}</span></span>
                          <button type="button" class="btn btn-subtle btn-sm" id="btnCopyShareUser">Copy</button>
                        </div>
                        <div class="cred-row">
                          <span>Password: <span class="cred-code selectable">${esc(creds.auth_password)}</span></span>
                          <button type="button" class="btn btn-subtle btn-sm" id="btnCopySharePass">Copy</button>
                        </div>
                      </div>`
                    : ""
                }
                <div>
                  <button type="button" class="btn btn-danger" id="btnStopShare">Stop Preview Link</button>
                </div>
              `
              : `
                <div class="form-row">
                  <div class="field" style="max-width:240px">
                    <label for="selShareTTL">Link Expires After</label>
                    <select class="select" id="selShareTTL" ${state.shareStarting ? "disabled" : ""}>
                      <option value="30m">30 minutes</option>
                      <option value="2h" selected>2 hours (Default)</option>
                      <option value="4h">4 hours</option>
                    </select>
                  </div>
                </div>
                <label class="check-inline">
                  <input type="checkbox" id="chkShareAuth" checked ${state.shareStarting ? "disabled" : ""} />
                  <span>Protect preview link with a random password (Recommended)</span>
                </label>
                <div>
                  <button type="button" class="btn btn-primary" id="btnStartShare" ${s.protected || state.shareStarting ? "disabled" : ""} title="${lockHint}">
                    ${state.shareStarting ? `<span class="mini-spinner"></span><span>Creating preview link…</span>` : s.protected ? "Locked (Unlock to Share)" : "Start Live Preview Link"}
                  </button>
                </div>
                <div class="inline-progress-note" id="shareProgressNote" ${state.shareStarting ? "" : "hidden"}>
                  <span class="mini-spinner"></span>
                  <span>First-time setup downloads Cloudflare Tunnel (~25 MB) and creates a secure temporary URL — usually takes 5–20 seconds.</span>
                </div>
              `
          }
        </section>
      </div>
    `;
  }

  function bindDetailViewEvents() {
    const s = state.siteDetail;
    if (!s) return;

    const btnOpenURL = document.getElementById("btnDetailOpenURL");
    if (btnOpenURL) btnOpenURL.onclick = () => openExternalURL(s.url);
    const btnCopyURL = document.getElementById("btnDetailCopyURL");
    if (btnCopyURL) btnCopyURL.onclick = () => copyText(s.url || "", "Site URL copied", btnCopyURL);
    const btnCopyPath = document.getElementById("btnDetailCopyPath");
    if (btnCopyPath) btnCopyPath.onclick = () => copyText(s.public_dir || "", "Site folder path copied");

    const btnFolder = document.getElementById("btnDetailOpenFolder");
    if (btnFolder) btnFolder.onclick = () => withButtonBusy(btnFolder, "Opening…", () => openLocalFolder(s.public_dir));
    const btnEditMeta = document.getElementById("btnEditSiteMeta");
    if (btnEditMeta) btnEditMeta.onclick = () => openEditMetadataModal(s);
    const btnShell = document.getElementById("btnDetailSiteShell");
    if (btnShell) {
      btnShell.onclick = () =>
        withButtonBusy(btnShell, "Opening…", async () => {
          const r = await api().OpenSiteShell(s.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened Site Shell for ${s.slug}`, "success");
        });
    }
    const btnEditor = document.getElementById("btnDetailOpenEditor");
    if (btnEditor) {
      btnEditor.onclick = () =>
        withButtonBusy(btnEditor, "Opening…", async () => {
          const r = await api().OpenSiteInEditor(s.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened ${s.slug} in ${r.data.editor}`, "success");
        });
    }
    const btnWPAdmin = document.getElementById("btnDetailWPAdmin");
    if (btnWPAdmin) {
      btnWPAdmin.onclick = () =>
        withButtonBusy(btnWPAdmin, "Opening…", async () => {
          const r = await api().OpenWPAdmin(s.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened WP Admin for ${s.slug}`, "success");
        });
    }
    const btnAdminer = document.getElementById("btnDetailAdminer");
    if (btnAdminer) {
      btnAdminer.onclick = () =>
        withButtonBusy(btnAdminer, "Opening…", async () => {
          const r = await api().OpenAdminer(s.slug);
          if (!r.ok) showApiError(r);
          else toast(`Opened Database Manager for ${s.slug}`, "success");
        });
    }
    document.getElementById("btnDetailToggleRun").onclick = () => handleToggleSite(s.slug, s.status !== "running");
    const btnProtect = document.getElementById("btnDetailProtect");
    if (btnProtect) {
      btnProtect.onclick = () =>
        s.protected ? openUnlockProtectModal(s.slug, btnProtect) : handleProtectOn(s.slug, btnProtect);
    }

    const wpUpd = document.getElementById("btnDetailWPUpdate");
    if (wpUpd) {
      wpUpd.onclick = () =>
        withButtonBusy(wpUpd, "Starting update…", async () => {
          const r = await api().UpdateWPCore(s.slug, false);
          if (!r.ok) return showApiError(r);
          trackJob(r.data, `Updating WordPress (${s.slug})`);
          renderView();
        });
    }

    document.querySelectorAll(".tabs-bar .tab-btn").forEach((b) => {
      b.onclick = async () => {
        const nextTab = b.dataset.tab;
        if (nextTab === state.detailTab) return;
        stopLogAutoRefresh();
        state.detailTab = nextTab;
        persistLastViewedSite(s.slug, nextTab);
        await loadDetailData();
      };
    });

    // Overview Tab
    if (state.detailTab === "overview") {
      const selPHP = document.getElementById("selPHP");
      const btnSwitchPHP = document.getElementById("btnSwitchPHP");
      if (selPHP && btnSwitchPHP) {
        const syncPHPBtn = () => {
          const same = selPHP.value === s.php_version;
          btnSwitchPHP.disabled = same;
          btnSwitchPHP.title = same ? "Choose a different PHP version first" : `Switch ${s.slug} to PHP ${selPHP.value}`;
        };
        syncPHPBtn();
        selPHP.onchange = syncPHPBtn;
        btnSwitchPHP.onclick = () =>
          withButtonBusy(btnSwitchPHP, "Starting…", async () => {
            const ver = selPHP.value;
            const r = await api().SwitchRuntime({ slug: s.slug, php_version: ver });
            if (!r.ok) return showApiError(r);
            trackJob(r.data, `Switching ${s.slug} to PHP ${ver}`);
          }, { keepDisabled: () => selPHP.value === s.php_version });
      }

      const selDB = document.getElementById("selDB");
      const btnSwitchDB = document.getElementById("btnSwitchDB");
      const dbCurrent = s.db_mode === "sqlite" ? "sqlite" : s.db_version || "11.4";
      if (selDB && btnSwitchDB) {
        const syncDBBtn = () => {
          const same = selDB.value === dbCurrent;
          btnSwitchDB.disabled = same;
          btnSwitchDB.title = same ? "Choose a different database version first" : `Migrate ${s.slug} database`;
        };
        syncDBBtn();
        selDB.onchange = syncDBBtn;
        btnSwitchDB.onclick = () => {
          const dbv = selDB.value;
          const targetLabel = dbv === "sqlite" ? "SQLite Quick Sandbox" : `MariaDB ${dbv}`;
          const runSwitch = () =>
            withButtonBusy(btnSwitchDB, "Starting…", async () => {
              const r = await api().SwitchRuntime({ slug: s.slug, db_version: dbv });
              if (!r.ok) return showApiError(r);
              trackJob(r.data, `Migrating ${s.slug} database to ${targetLabel}`);
            }, { keepDisabled: () => selDB.value === dbCurrent });

          const changingEngine = (dbCurrent === "sqlite") !== (dbv === "sqlite");
          if (changingEngine) {
            confirmActionModal({
              title: `Migrate Database to ${targetLabel}?`,
              message: `SleekLocal Press will save an automatic safety backup first, export your WordPress tables, and switch ${s.slug} to ${targetLabel}.`,
              confirmLabel: "Migrate Database",
              confirmKind: "primary",
              busyLabel: "Starting…",
              onConfirm: runSwitch,
            });
          } else {
            runSwitch();
          }
        };
      }

      const selWP = document.getElementById("selWPPreset");
      const wpCustomRow = document.getElementById("wpCustomVerRow");
      const inpWPVer = document.getElementById("inpWPVer");
      const btnSwitchWP = document.getElementById("btnSwitchWP");
      if (selWP && btnSwitchWP) {
        selWP.onchange = () => {
          if (wpCustomRow) wpCustomRow.hidden = selWP.value !== "__custom__";
          if (selWP.value === "__custom__" && inpWPVer) inpWPVer.focus();
        };
        btnSwitchWP.onclick = () =>
          withButtonBusy(btnSwitchWP, "Starting…", async () => {
            const wpv = selWP.value === "__custom__" ? (inpWPVer ? inpWPVer.value.trim() : "") : selWP.value;
            if (!wpv) {
              toast("Enter a WordPress version (e.g. 6.7.2).", "warning");
              return;
            }
            const r = await api().SwitchRuntime({ slug: s.slug, wp_version: wpv });
            if (!r.ok) return showApiError(r);
            trackJob(r.data, `Switching ${s.slug} to WordPress ${wpv}`);
          });
      }

      const btnToggleHTTPS = document.getElementById("btnToggleHTTPS");
      if (btnToggleHTTPS) {
        btnToggleHTTPS.onclick = async () => {
          const mode = s.https_enabled ? "port" : "https";
          state.domainSwitching = true;
          await withButtonBusy(btnToggleHTTPS, "Switching URL…", async () => {
            const r = await api().SwitchDomain({ slug: s.slug, mode, tld: "test" });
            state.domainSwitching = false;
            if (!r.ok) {
              showApiError(r);
              return;
            }
            toast(`Site address updated to ${r.data.new_url}`, "success");
            if (r.data.ca_warning) toast(r.data.ca_warning, "warning");
            await refreshCore();
            await loadDetailData({ silent: true });
          });
          state.domainSwitching = false;
        };
      }

      const btnTrustCA = document.getElementById("btnTrustLocalCA");
      if (btnTrustCA) {
        btnTrustCA.onclick = () =>
          withButtonBusy(btnTrustCA, "Trusting…", async () => {
            toast("Look for the Windows permission (UAC) shield on your taskbar to trust local HTTPS.", "info");
            const r = await api().TrustLocalCA();
            if (!r.ok) return showApiError(r);
            if (r.data && r.data.trusted) {
              toast("Local HTTPS certificate is now trusted in Windows!", "success");
            } else {
              toast((r.data && r.data.warning) || "Local HTTPS certificate is not trusted yet.", "warning");
            }
            await refreshCore();
            await loadDetailData({ silent: true });
          });
      }

      const btnSavePort = document.getElementById("btnSavePort");
      if (btnSavePort) {
        btnSavePort.onclick = () =>
          withButtonBusy(btnSavePort, "Moving…", async () => {
            const inp = document.getElementById("inpPort");
            const np = (inp ? inp.value.trim() : "") || "auto";
            const r = await api().SetSitePort(s.slug, np);
            if (!r.ok) return showApiError(r);
            trackJob(r.data, `Moving ${s.slug} to port ${np}`);
          });
      }

      const btnSaveIdle = document.getElementById("btnSaveIdleStop");
      if (btnSaveIdle) {
        btnSaveIdle.onclick = () =>
          withButtonBusy(btnSaveIdle, "Saving…", async () => {
            const mins = Number(document.getElementById("selIdleStop").value || 0);
            const r = await api().SetIdleStop(s.slug, mins);
            if (!r.ok) return showApiError(r);
            toast(mins > 0 ? `Auto-Sleep set to ${mins} minutes` : "Auto-Sleep turned off", "success");
            await refreshCore();
            await loadDetailData({ silent: true });
          });
      }

      const btnFlush = document.getElementById("btnFlushCaches");
      if (btnFlush) {
        btnFlush.onclick = () =>
          withButtonBusy(btnFlush, "Flushing caches…", async () => {
            const r = await api().FlushSiteCaches(s.slug);
            if (!r.ok) return showApiError(r);
            const parts = [];
            if (r.data.object_cache_flushed) parts.push("object cache");
            if (r.data.rewrite_flushed) parts.push("permalinks");
            if (Array.isArray(r.data.builder_caches) && r.data.builder_caches.length) {
              parts.push(...r.data.builder_caches);
            }
            const dur = fmtDuration(r.data.duration_ms);
            toast(`Cleared ${parts.length ? parts.join(" and ") : "caches"} for ${s.slug}${dur ? ` (${dur})` : ""}`, "success");
          }, { keepDisabled: () => !!s.protected });
      }

      document.querySelectorAll("[data-copy-db]").forEach((btn) => {
        btn.onclick = () => copyText(btn.dataset.copyDb || "", `${btn.dataset.copyLbl || "Value"} copied`, btn);
      });

      const btnToggleDBPass = document.getElementById("btnToggleDBPass");
      if (btnToggleDBPass) {
        btnToggleDBPass.onclick = async () => {
          if (state.dbPasswordRevealed) {
            state.dbPasswordRevealed = false;
            if (state.dbCreds) state.dbCreds.password = "";
            renderView();
            return;
          }
          await withButtonBusy(btnToggleDBPass, "Revealing…", async () => {
            const r = await api().GetSiteDBCredentials(s.slug, true);
            if (!r.ok) return showApiError(r);
            state.dbCreds = r.data;
            state.dbPasswordRevealed = true;
            renderView();
          });
        };
      }

      const btnCopyDBPass = document.getElementById("btnCopyDBPass");
      if (btnCopyDBPass) {
        btnCopyDBPass.onclick = async () => {
          if (state.dbCreds && state.dbCreds.password) {
            await copyText(state.dbCreds.password, "Database password copied", btnCopyDBPass);
            return;
          }
          await withButtonBusy(btnCopyDBPass, "Copying…", async () => {
            const r = await api().GetSiteDBCredentials(s.slug, true);
            if (!r.ok) return showApiError(r);
            await copyText(r.data.password || "", "Database password copied");
          });
        };
      }

      const btnCopyConnURL = document.getElementById("btnCopyDBConnURL");
      if (btnCopyConnURL) {
        btnCopyConnURL.onclick = () =>
          withButtonBusy(btnCopyConnURL, "Copying…", async () => {
            let creds = state.dbCreds;
            if (!creds || !creds.password) {
              const r = await api().GetSiteDBCredentials(s.slug, true);
              if (!r.ok) return showApiError(r);
              creds = r.data;
            }
            const host = creds.host || "127.0.0.1";
            const port = creds.port || 3307;
            const user = encodeURIComponent(creds.username || "");
            const pass = encodeURIComponent(creds.password || "");
            const db = encodeURIComponent(creds.database || "");
            const uri = `mysql://${user}:${pass}@${host}:${port}/${db}`;
            await copyText(uri, "MySQL connection URL copied", btnCopyConnURL);
          });
      }

      document.getElementById("btnDeleteSite").onclick = () => confirmDeleteSite(s.slug);
    }

    // Backups Tab
    if (state.detailTab === "snapshots") {
      const btnOpenBkpDir = document.getElementById("btnOpenBackupsFolder");
      if (btnOpenBkpDir) {
        btnOpenBkpDir.onclick = () =>
          withButtonBusy(btnOpenBkpDir, "Opening…", async () => {
            const r = await api().OpenSiteBackupsFolder(s.slug);
            if (!r.ok) showApiError(r);
          });
      }
      const btnRefSnaps = document.getElementById("btnRefreshSnaps");
      if (btnRefSnaps) {
        btnRefSnaps.onclick = () => withButtonBusy(btnRefSnaps, "Refreshing…", () => loadDetailData());
      }
      const btnSaveSnap = document.getElementById("btnSaveSnap");
      if (btnSaveSnap) {
        btnSaveSnap.onclick = () =>
          withButtonBusy(btnSaveSnap, "Starting backup…", async () => {
            const inp = document.getElementById("snapLabel");
            const label = (inp ? inp.value.trim() : "") || "manual";
            const inc = document.getElementById("snapIncludeFiles").checked;
            const r = await api().SaveSnapshot(s.slug, label, inc);
            if (!r.ok) return showApiError(r);
            if (inp) inp.value = "";
            trackJob(r.data, `Saving backup (${label})`);
          });
      }
      document.querySelectorAll("[data-snap-restore]").forEach((b) => {
        b.onclick = () => {
          const id = b.dataset.snapRestore;
          const label = b.dataset.snapLabel || id;
          confirmActionModal({
            title: `Restore Backup "${label}"?`,
            message: `This will roll ${s.slug}'s database (and themes/plugins if included) back to this backup. Any changes made since then will be overwritten.`,
            confirmLabel: "Restore Backup",
            confirmKind: "primary",
            busyLabel: "Starting restore…",
            onConfirm: async () => {
              const r = await api().RestoreSnapshot(s.slug, id);
              if (!r.ok) return showApiError(r);
              trackJob(r.data, `Restoring backup (${label})`);
            },
          });
        };
      });
      document.querySelectorAll("[data-snap-delete]").forEach((b) => {
        b.onclick = () => {
          const id = b.dataset.snapDelete;
          const label = b.dataset.snapLabel || id;
          confirmActionModal({
            title: `Delete Backup "${label}"?`,
            message: `This permanently deletes backup "${label}" from disk. This action cannot be undone.`,
            confirmLabel: "Delete Backup",
            confirmKind: "danger",
            busyLabel: "Deleting…",
            onConfirm: async () => {
              const r = await api().DeleteSnapshot(s.slug, id);
              if (!r.ok) return showApiError(r);
              toast(`Deleted backup "${label}" (freed ${fmtBytes(r.data.freed_bytes)})`, "success");
              await loadDetailData({ silent: true });
              await refreshCore();
            },
          });
        };
      });
    }

    // Logs Tab (in-place patch on auto-refresh & keyword filter — never resets scroll!)
    if (state.detailTab === "logs" && !(state.tabLoading === "logs" && !state.logs)) {
      const patchLogsInPlace = () => {
        const host = document.getElementById("logViewerHost");
        const copyBtn = document.getElementById("btnCopyLogs");
        if (!host) return;
        const prevPre = document.getElementById("logViewerPre");
        const prevScroll = prevPre ? prevPre.scrollTop : 0;
        const wasAtBottom = prevPre ? prevPre.scrollHeight - prevPre.scrollTop - prevPre.clientHeight < 28 : true;

        const entries = (state.logs && state.logs.entries) || [];
        const { hasActualContent, lines } = buildHighlightedLogHTML(entries, state.logFilter);
        if (copyBtn) copyBtn.disabled = !hasActualContent;

        if (!hasActualContent) {
          host.innerHTML = `<div class="log-empty-card">
            <div class="welcome-empty-icon" style="width:36px;height:36px;margin-bottom:2px">${ICONS.checkCircle}</div>
            <h4>No errors logged yet</h4>
            <p>Your site is running cleanly. Enable <code>WP_DEBUG_LOG</code> in <strong>PHP &amp; Settings</strong> whenever you want WordPress notices recorded here.</p>
          </div>`;
        } else if (lines.length === 0) {
          host.innerHTML = `<div class="log-empty-card">
            <h4>No lines match "${esc(state.logFilter)}"</h4>
            <p>Clear or adjust your keyword filter to view all recent log lines.</p>
          </div>`;
        } else {
          host.innerHTML = `<pre class="code-box log-viewer-box selectable" id="logViewerPre">${lines
            .map((l) => `<span class="log-line ${l.cls}">${esc(l.text)}</span>`)
            .join("\n")}</pre>`;
          const newPre = document.getElementById("logViewerPre");
          if (newPre) {
            if (state.logFollowLatest && wasAtBottom) {
              newPre.scrollTop = newPre.scrollHeight;
            } else {
              newPre.scrollTop = prevScroll;
            }
          }
        }
      };

      const fetchLogsQuiet = async (btn = null) => {
        const srcEl = document.getElementById("selLogSource");
        const sevEl = document.getElementById("selLogSeverity");
        const tailEl = document.getElementById("selLogTail");
        if (srcEl) state.logSource = srcEl.value;
        if (sevEl) state.logSeverity = sevEl.value;
        if (tailEl) state.logTail = Number(tailEl.value || 100);
        const pre = document.getElementById("logViewerPre");
        if (pre) pre.classList.add("is-loading");
        const work = async () => {
          const r = await api().GetLogs(s.slug, state.logSource, state.logSeverity, state.logTail);
          if (r.ok) {
            state.logs = r.data;
            patchLogsInPlace();
          } else if (btn) {
            showApiError(r);
          }
        };
        try {
          if (btn) await withButtonBusy(btn, "Refreshing…", work);
          else await work();
        } finally {
          const pre2 = document.getElementById("logViewerPre");
          if (pre2) pre2.classList.remove("is-loading");
        }
      };

      const initPre = document.getElementById("logViewerPre");
      if (initPre && state.logFollowLatest) {
        initPre.scrollTop = initPre.scrollHeight;
      }

      const selLogSource = document.getElementById("selLogSource");
      if (selLogSource) selLogSource.onchange = () => fetchLogsQuiet();
      const selLogSeverity = document.getElementById("selLogSeverity");
      if (selLogSeverity) selLogSeverity.onchange = () => fetchLogsQuiet();
      const selLogTail = document.getElementById("selLogTail");
      if (selLogTail) selLogTail.onchange = () => fetchLogsQuiet();
      const inpFilter = document.getElementById("inpLogFilter");
      if (inpFilter) {
        inpFilter.oninput = () => {
          state.logFilter = inpFilter.value;
          patchLogsInPlace();
        };
      }
      const btnRefLogs = document.getElementById("btnRefreshLogs");
      if (btnRefLogs) btnRefLogs.onclick = () => fetchLogsQuiet(btnRefLogs);
      const btnCopyLogs = document.getElementById("btnCopyLogs");
      if (btnCopyLogs) {
        btnCopyLogs.onclick = () => {
          const pre = document.getElementById("logViewerPre");
          copyText(pre ? pre.textContent || "" : "", "Logs copied", btnCopyLogs);
        };
      }
      const chkFollow = document.getElementById("chkLogFollow");
      if (chkFollow) {
        chkFollow.onchange = () => {
          state.logFollowLatest = chkFollow.checked;
          const pre = document.getElementById("logViewerPre");
          if (pre && state.logFollowLatest) pre.scrollTop = pre.scrollHeight;
        };
      }
      const chkLogAuto = document.getElementById("chkLogAuto");
      if (chkLogAuto) {
        chkLogAuto.onchange = (e) => {
          state.logAutoRefresh = e.target.checked;
          if (state.logAutoRefresh) {
            stopLogAutoRefresh();
            logTimer = setInterval(() => {
              if (state.view === "detail" && state.detailTab === "logs" && !document.hidden) {
                fetchLogsQuiet();
              }
            }, 5000);
          } else {
            stopLogAutoRefresh();
          }
        };
      }
    }

    // Mail Tab (in-place preview switch preserves .mail-list scroll!)
    if (state.detailTab === "mail") {
      const btnRefMail = document.getElementById("btnRefreshMail");
      if (btnRefMail) {
        btnRefMail.onclick = () => withButtonBusy(btnRefMail, "Refreshing…", () => loadDetailData());
      }
      const btnClearMail = document.getElementById("btnClearMail");
      if (btnClearMail) {
        btnClearMail.onclick = () => {
          const count = ((state.mail && state.mail.messages) || []).length;
          confirmActionModal({
            title: "Clear Captured Mail Inbox?",
            message: `This will permanently delete all ${count} captured local email${count === 1 ? "" : "s"} for ${s.slug}.`,
            confirmLabel: "Clear Inbox",
            confirmKind: "danger",
            busyLabel: "Clearing…",
            onConfirm: async () => {
              const r = await api().ClearMail(s.slug);
              if (!r.ok) return showApiError(r);
              toast(`Cleared ${r.data.cleared} captured email${r.data.cleared === 1 ? "" : "s"}`, "success");
              state.selectedMailId = null;
              await loadDetailData({ silent: true });
            },
          });
        };
      }
      document.querySelectorAll("[data-mail-id]").forEach((b) => {
        b.onclick = () => {
          state.selectedMailId = Number(b.dataset.mailId);
          updateMailPreviewInPlace();
        };
      });
      bindMailPreviewModeButtons();
    }

    // Mounts Tab
    if (state.detailTab === "mounts") {
      const btnPickMount = document.getElementById("btnPickMountDir");
      if (btnPickMount) {
        btnPickMount.onclick = () =>
          withButtonBusy(btnPickMount, "Browsing…", async () => {
            const r = await api().PickDirectory("Select Local Plugin or Theme Folder");
            if (!r.ok) return showApiError(r);
            if (r.data && r.data.path) document.getElementById("mountDirInput").value = r.data.path;
          });
      }
      const btnMountAdd = document.getElementById("btnMountAdd");
      if (btnMountAdd) {
        btnMountAdd.onclick = () =>
          withButtonBusy(btnMountAdd, "Linking…", async () => {
            const dir = document.getElementById("mountDirInput").value.trim();
            if (!dir) return toast("Select a folder to link first.", "warning");
            const mType = document.getElementById("mountTypeSelect").value;
            const asName = document.getElementById("mountAsInput").value.trim();
            const r = await api().MountFolder(s.slug, dir, mType, asName);
            if (!r.ok) return showApiError(r);
            toast(`Linked ${r.data.mount.name} (${titleCase(r.data.mount.type)})`, "success");
            await loadDetailData({ silent: true });
          }, { keepDisabled: () => !!s.protected });
      }
      document.querySelectorAll("[data-unmount]").forEach((b) => {
        b.onclick = () =>
          withButtonBusy(b, "Unlinking…", async () => {
            const name = b.dataset.unmount;
            const r = await api().UnmountFolder(s.slug, name);
            if (!r.ok) return showApiError(r);
            toast(`Unlinked ${name} (original folder kept untouched)`, "success");
            await loadDetailData({ silent: true });
          }, { keepDisabled: () => !!s.protected });
      });
    }

    // PHP & Settings Tab
    if (state.detailTab === "dev") {
      const cfg = state.siteConfig || {};
      const isOn = (v) => String(v || "").toLowerCase() === "true" || v === true;

      const checkDevDirty = () => {
        const cur = {
          wp_debug: document.getElementById("togWPDebug").checked,
          wp_debug_log: document.getElementById("togWPDebugLog").checked,
          wp_debug_display: document.getElementById("togWPDebugDisplay").checked,
          script_debug: document.getElementById("togScriptDebug").checked,
          wp_environment_type: document.getElementById("selEnvType").value,
          memory_limit: document.getElementById("selMemLimit").value,
          max_execution_time: Number(document.getElementById("selMaxExec").value),
          upload_max_filesize: document.getElementById("selUploadMax").value,
          post_max_size: document.getElementById("selPostMax").value,
          max_input_vars: Number(document.getElementById("selMaxInputVars").value),
        };
        const dirty =
          cur.wp_debug !== isOn(cfg.wp_debug) ||
          cur.wp_debug_log !== isOn(cfg.wp_debug_log) ||
          cur.wp_debug_display !== isOn(cfg.wp_debug_display) ||
          cur.script_debug !== isOn(cfg.script_debug) ||
          cur.wp_environment_type !== (cfg.wp_environment_type || "local") ||
          cur.memory_limit !== (cfg.memory_limit || "256M") ||
          cur.max_execution_time !== Number(cfg.max_execution_time || 120) ||
          cur.upload_max_filesize !== (cfg.upload_max_filesize || "128M") ||
          cur.post_max_size !== (cfg.post_max_size || "128M") ||
          cur.max_input_vars !== Number(cfg.max_input_vars || 3000);
        state.devDirty = dirty;
        const bar = document.getElementById("devUnsavedBar");
        if (bar) bar.hidden = !dirty;
      };

      document.querySelectorAll("[data-dev-field]").forEach((el) => {
        el.addEventListener("change", checkDevDirty);
      });

      const applyDevSettings = (triggerBtn) =>
        withButtonBusy(triggerBtn, "Applying settings…", async () => {
          const payload = {
            slug: s.slug,
            wp_debug: document.getElementById("togWPDebug").checked,
            wp_debug_log: document.getElementById("togWPDebugLog").checked,
            wp_debug_display: document.getElementById("togWPDebugDisplay").checked,
            script_debug: document.getElementById("togScriptDebug").checked,
            wp_environment_type: document.getElementById("selEnvType").value,
            memory_limit: document.getElementById("selMemLimit").value,
            max_execution_time: Number(document.getElementById("selMaxExec").value),
            upload_max_filesize: document.getElementById("selUploadMax").value,
            post_max_size: document.getElementById("selPostMax").value,
            max_input_vars: Number(document.getElementById("selMaxInputVars").value),
          };
          const r = await api().UpdateSiteConfig(payload);
          if (!r.ok) return showApiError(r);
          state.siteConfig = r.data;
          state.devDirty = false;
          toast(r.data.php_restarted ? "Settings saved and PHP reloaded" : "Settings saved", "success");
          renderView();
        }, { keepDisabled: () => !!s.protected });

      const btnSaveDev = document.getElementById("btnSaveDevConfig");
      if (btnSaveDev) btnSaveDev.onclick = () => applyDevSettings(btnSaveDev);
      const btnApplySticky = document.getElementById("btnApplyDevSticky");
      if (btnApplySticky) btnApplySticky.onclick = () => applyDevSettings(btnApplySticky);
      const btnDiscardSticky = document.getElementById("btnDiscardDevSticky");
      if (btnDiscardSticky) {
        btnDiscardSticky.onclick = () => {
          state.devDirty = false;
          renderView();
        };
      }

      const btnOpenIni = document.getElementById("btnOpenPHPIni");
      if (btnOpenIni) {
        btnOpenIni.onclick = () =>
          withButtonBusy(btnOpenIni, "Opening…", async () => {
            const r = await api().OpenPHPIni(s.slug);
            if (!r.ok) return showApiError(r);
            toast("Opened php.ini — click Reload PHP after saving edits", "info");
          });
      }
      const btnOpenWPConfig = document.getElementById("btnOpenWPConfig");
      if (btnOpenWPConfig) {
        btnOpenWPConfig.onclick = () =>
          withButtonBusy(btnOpenWPConfig, "Opening…", async () => {
            const r = await api().OpenWPConfig(s.slug);
            if (!r.ok) return showApiError(r);
            toast("Opened wp-config.php in your editor", "info");
          });
      }
      const btnReloadPHP = document.getElementById("btnReloadPHP");
      if (btnReloadPHP) {
        btnReloadPHP.onclick = () =>
          withButtonBusy(btnReloadPHP, "Reloading PHP…", async () => {
            const r = await api().ReloadSitePHP(s.slug);
            if (!r.ok) return showApiError(r);
            state.siteConfig = r.data;
            toast(
              r.data.php_restarted
                ? `Reloaded PHP for ${s.slug}`
                : `${s.slug} is stopped — your php.ini edits will apply next time you start it`,
              r.data.php_restarted ? "success" : "info"
            );
          });
      }

      const btnToggleImagick = document.getElementById("btnToggleImagick");
      if (btnToggleImagick) {
        btnToggleImagick.onclick = async () => {
          const act = s.imagick_enabled ? "off" : "on";
          const note = document.getElementById("imagickProgressNote");
          state.imagickBusy = true;
          if (note && act === "on") note.hidden = false;
          try {
            await withButtonBusy(
              btnToggleImagick,
              act === "on" ? "Enabling Imagick…" : "Disabling Imagick…",
              async () => {
                const r = await api().SetImagick(s.slug, act);
                if (!r.ok) return showApiError(r);
                toast(`ImageMagick (Imagick) turned ${act === "on" ? "on" : "off"} for ${s.slug}`, "success");
                await refreshCore();
                await loadDetailData({ silent: true });
              },
              { keepDisabled: () => !!s.protected }
            );
          } finally {
            state.imagickBusy = false;
            const note2 = document.getElementById("imagickProgressNote");
            if (note2) note2.hidden = true;
          }
        };
      }

      const btnToggleXdebug = document.getElementById("btnToggleXdebug");
      if (btnToggleXdebug) {
        btnToggleXdebug.onclick = async () => {
          const act = s.xdebug_enabled ? "off" : "on";
          const note = document.getElementById("xdebugProgressNote");
          state.xdebugBusy = true;
          if (note && act === "on") note.hidden = false;
          try {
            await withButtonBusy(
              btnToggleXdebug,
              act === "on" ? "Enabling Xdebug…" : "Disabling Xdebug…",
              async () => {
                const r = await api().SetXdebug(s.slug, act);
                if (!r.ok) return showApiError(r);
                toast(`Xdebug turned ${act === "on" ? "on" : "off"} for ${s.slug}`, "success");
                await refreshCore();
                await loadDetailData({ silent: true });
              },
              { keepDisabled: () => !!s.protected }
            );
          } finally {
            state.xdebugBusy = false;
            const note2 = document.getElementById("xdebugProgressNote");
            if (note2) note2.hidden = true;
          }
        };
      }

      const btnGenVSCode = document.getElementById("btnGenVSCode");
      if (btnGenVSCode) {
        btnGenVSCode.onclick = () =>
          withButtonBusy(btnGenVSCode, "Generating…", async () => {
            const r = await api().SetXdebug(s.slug, "vscode");
            if (!r.ok) return showApiError(r);
            state.lastLaunchJSON = r.data.launch_json || "";
            toast(`Generated ${r.data.launch_json_path}`, "success");
            renderView();
          });
      }
      const cpLaunch = document.getElementById("btnCopyLaunchJSON");
      if (cpLaunch) cpLaunch.onclick = () => copyText(state.lastLaunchJSON, "launch.json copied", cpLaunch);
    }

    // Share & Clone Tab
    if (state.detailTab === "share") {
      const btnClone = document.getElementById("btnCloneSite");
      if (btnClone) {
        btnClone.onclick = () =>
          withButtonBusy(btnClone, "Starting clone…", async () => {
            const inp = document.getElementById("cloneDestSlug");
            const dst = (inp ? inp.value.trim().toLowerCase().replace(/\s+/g, "-") : "");
            if (!dst) return toast("Enter a name for the cloned site.", "warning");
            const r = await api().CloneSite({ source_slug: s.slug, dest_slug: dst });
            if (!r.ok) return showApiError(r);
            if (inp) inp.value = "";
            trackJob(r.data, `Cloning ${s.slug} → ${dst}`);
          });
      }
      const btnExport = document.getElementById("btnExportZip");
      if (btnExport) {
        btnExport.onclick = () =>
          withButtonBusy(btnExport, "Preparing export…", async () => {
            const pick = await api().PickSaveZip("Export Site ZIP", `${s.slug}-export.zip`);
            if (!pick.ok) return showApiError(pick);
            if (!pick.data || !pick.data.path) return;
            const r = await api().ExportSite(s.slug, pick.data.path);
            if (!r.ok) return showApiError(r);
            trackJob(r.data, `Exporting ${s.slug}`);
          });
      }
      const btnSaveBP = document.getElementById("btnSaveBP");
      if (btnSaveBP) {
        btnSaveBP.onclick = () =>
          withButtonBusy(btnSaveBP, "Saving blueprint…", async () => {
            const inp = document.getElementById("bpNameInput");
            const name = inp ? inp.value.trim() : "";
            if (!name) return toast("Enter a blueprint name.", "warning");
            const san = document.getElementById("bpSanitizeChk").checked;
            const r = await api().SaveBlueprint(s.slug, name, san);
            if (!r.ok) return showApiError(r);
            if (inp) inp.value = "";
            trackJob(r.data, `Saving blueprint ${name}`);
          });
      }

      const startShare = document.getElementById("btnStartShare");
      if (startShare) {
        startShare.onclick = () => doStartShare(s.slug, false);
      }
      const stopShare = document.getElementById("btnStopShare");
      if (stopShare) {
        stopShare.onclick = () =>
          withButtonBusy(stopShare, "Stopping preview…", async () => {
            const r = await api().SiteShare({ slug: s.slug, action: "stop" });
            if (!r.ok) return showApiError(r);
            state.lastShareCreds = null;
            toast("Live preview link stopped", "success");
            await loadDetailData({ silent: true });
          });
      }
      const cpUrl = document.getElementById("btnCopyShareURL");
      if (cpUrl) cpUrl.onclick = () => copyText(state.shareState.public_url || "", "Preview URL copied", cpUrl);
      const opUrl = document.getElementById("btnOpenShareURL");
      if (opUrl) opUrl.onclick = () => withButtonBusy(opUrl, "Opening…", () => openExternalURL(state.shareState.public_url || ""));
      const cpUser = document.getElementById("btnCopyShareUser");
      if (cpUser) cpUser.onclick = () => copyText(state.lastShareCreds.auth_username || "", "Username copied", cpUser);
      const cpPass = document.getElementById("btnCopySharePass");
      if (cpPass) cpPass.onclick = () => copyText(state.lastShareCreds.auth_password || "", "Password copied", cpPass);
    }
  }

  async function doStartShare(slug, confirmCustomerData, confirmNoAuth = false) {
    if (state.shareStarting) return;
    const ttlEl = document.getElementById("selShareTTL");
    const authEl = document.getElementById("chkShareAuth");
    const ttl = ttlEl ? ttlEl.value : "2h";
    const noAuth = authEl ? !authEl.checked : false;

    state.shareStarting = true;
    renderView();
    let r;
    try {
      r = await api().SiteShare({
        slug,
        action: "start",
        ttl,
        no_auth: noAuth,
        confirm_no_auth: confirmNoAuth,
        confirm_customer_data: confirmCustomerData,
      });
    } finally {
      state.shareStarting = false;
    }

    if (!r.ok) {
      renderView();
      if (r.error && r.error.code === "HUMAN_CONFIRM_REQUIRED") {
        const isNoAuthPrompt = noAuth && !confirmNoAuth && /--no-auth|no password/i.test(r.error.message || "");
        openModal(`
          <div class="modal-header">
            <h2>${isNoAuthPrompt ? "Share Preview Without a Password?" : "Confirm Sharing Customer Data"}</h2>
            <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
          </div>
          <p style="margin:0;color:var(--text-muted)">${esc(r.error.message)}</p>
          <div class="modal-footer">
            <button type="button" class="btn btn-subtle" id="modalCancelBtn">Cancel</button>
            <button type="button" class="btn btn-primary" id="btnConfirmShareData">Confirm &amp; Start Preview</button>
          </div>
        `);
        document.getElementById("modalCloseBtn").onclick = () => closeModal();
        document.getElementById("modalCancelBtn").onclick = () => closeModal();
        document.getElementById("btnConfirmShareData").onclick = () => {
          closeModal(true);
          doStartShare(slug, isNoAuthPrompt ? confirmCustomerData : true, isNoAuthPrompt ? true : confirmNoAuth);
        };
        return;
      }
      return showApiError(r);
    }
    state.shareState = r.data;
    state.lastShareCreds = r.data;
    toast("Live preview link is ready!", "success");
    renderView();
  }

  function confirmDeleteSite(slug) {
    openModal(`
      <div class="modal-header">
        <h2>Delete Site "${esc(slug)}"?</h2>
        <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn" aria-label="Close">${ICONS.close}</button>
      </div>
      <p style="margin:0;color:var(--text-muted);line-height:1.5">
        This permanently deletes this site's files, local database, and backups. Any external linked plugin or theme folders are safely unlinked and kept intact.
      </p>
      <div class="modal-footer">
        <button type="button" class="btn btn-subtle" id="modalCancelBtn">Cancel</button>
        <button type="button" class="btn btn-danger" id="btnDoDelete">Delete Site</button>
      </div>
    `);
    const closeBtn = document.getElementById("modalCloseBtn");
    const cancelBtn = document.getElementById("modalCancelBtn");
    const delBtn = document.getElementById("btnDoDelete");
    closeBtn.onclick = () => closeModal();
    cancelBtn.onclick = () => closeModal();

    const finishDelete = async (unlinkedCount) => {
      closeModal(true);
      const extra = Number(unlinkedCount || 0) > 0 ? ` — ${unlinkedCount} linked folder${unlinkedCount === 1 ? "" : "s"} kept untouched` : "";
      toast(`Deleted ${slug}${extra}`, "success");
      state.selectedSlug = null;
      state.siteDetail = null;
      state.view = "sites";
      await refreshCore();
      if (state.sites.length === 0) renderView();
    };

    delBtn.onclick = async () => {
      modalLocked = true;
      closeBtn.disabled = true;
      cancelBtn.disabled = true;
      let r;
      try {
        await withButtonBusy(delBtn, `Deleting ${slug}…`, async () => {
          r = await api().DeleteSite(slug, false);
        });
      } finally {
        modalLocked = false;
        if (document.body.contains(closeBtn)) closeBtn.disabled = false;
        if (document.body.contains(cancelBtn)) cancelBtn.disabled = false;
      }
      if (!r) return;
      if (!r.ok && r.error && r.error.code === "HUMAN_CONFIRM_REQUIRED") {
        openModal(`
          <div class="modal-header">
            <h2>Manual Backups Present</h2>
            <button type="button" class="btn btn-ghost btn-sm btn-icon-only" id="modalCloseBtn2" aria-label="Close">${ICONS.close}</button>
          </div>
          <p style="margin:0;color:var(--text-muted);line-height:1.5">${esc(r.error.message)}</p>
          <div class="modal-footer">
            <button type="button" class="btn btn-subtle" id="modalCancelBtn2">Cancel</button>
            <button type="button" class="btn btn-danger" id="btnDoDeleteForce">Yes, Delete Site &amp; Manual Backups</button>
          </div>
        `);
        const c2 = document.getElementById("modalCloseBtn2");
        const x2 = document.getElementById("modalCancelBtn2");
        const fBtn = document.getElementById("btnDoDeleteForce");
        c2.onclick = () => closeModal();
        x2.onclick = () => closeModal();
        fBtn.onclick = async () => {
          modalLocked = true;
          c2.disabled = true;
          x2.disabled = true;
          try {
            await withButtonBusy(fBtn, `Deleting ${slug} & backups…`, async () => {
              const r2 = await api().DeleteSite(slug, true);
              if (!r2.ok) {
                showApiError(r2);
                return;
              }
              await finishDelete(r2.data.unlinked_junctions);
            });
          } finally {
            modalLocked = false;
            if (document.body.contains(c2)) c2.disabled = false;
            if (document.body.contains(x2)) x2.disabled = false;
          }
        };
        return;
      }
      if (!r.ok) return showApiError(r);
      await finishDelete(r.data.unlinked_junctions);
    };
  }

  function stopLogAutoRefresh() {
    if (logTimer) {
      clearInterval(logTimer);
      logTimer = null;
    }
  }

  // --- VIEW 3: AI Assistants (MCP) ---
  function renderMCPView() {
    const info = state.mcpInfo;
    if (!info) return `<div class="loading-state"><span class="mini-spinner" style="margin-right:8px;vertical-align:-2px"></span>Loading AI Assistant configs…</div>`;
    const clients = info.clients || [];
    const active = clients.find((c) => c.id === state.mcpActiveClient) || clients[0];

    return `
      <header class="workspace-header workspace-header-bordered">
        <div class="workspace-header-left">
          <h1 class="workspace-title">AI Assistants (MCP)</h1>
          <p class="workspace-subtitle">Connect Antigravity, Claude Code, Codex, Cursor, VS Code, Windsurf, Kiro, or Claude Desktop locally — automatic secret redaction and human-confirmed AI site locking.</p>
        </div>
        <div class="header-actions">
          <span class="pill pill-accent">Local Stdio (Zero Open Ports)</span>
          <span class="pill pill-subtle tabular">32 MCP Tools Live</span>
        </div>
      </header>

      <div class="workspace-body">
        <div class="stack-20">
          <section class="section-block">
            <div class="section-head">
              <div>
                <h3 class="section-title">1-Click Client Config</h3>
                <p class="section-desc">CLI Path: <code class="selectable">${esc(info.sleek_command)}</code></p>
              </div>
              <div class="header-actions">
                ${active.cli ? `<button type="button" class="btn btn-subtle btn-sm" id="btnCopyMcpCli">${ICONS.copy}<span>Copy CLI Command</span></button>` : ""}
                <button type="button" class="btn btn-primary btn-sm" id="btnCopyMcpSnippet">${ICONS.copy}<span>Copy ${esc(active.name)} Config</span></button>
              </div>
            </div>

            <div class="tabs-inline">
              ${clients
                .map(
                  (c) =>
                    `<button type="button" class="tab-btn ${c.id === active.id ? "active" : ""}" data-mcp-client="${esc(c.id)}">
                      <span>${esc(c.name)}</span>
                      ${c.installed ? `<span class="tab-badge tab-badge-accent">Installed</span>` : ""}
                    </button>`
                )
                .join("")}
            </div>

            <div style="font-size:12.5px;color:var(--text-muted);margin-top:-6px">${esc(active.config_hint)}</div>
            <pre class="code-box selectable">${esc(active.snippet)}</pre>
          </section>

          <hr class="section-divider" style="margin:4px 0" />

          <section class="disclosure-card ${state.mcpGuideOpen ? "is-open" : ""}" id="mcpGuideCard">
            <button type="button" class="disclosure-trigger" id="btnToggleMcpGuide" aria-expanded="${state.mcpGuideOpen ? "true" : "false"}">
              <span class="disclosure-left">
                ${ICONS.chevronDown}
                <span class="disclosure-title">Live Agent Guide (<code>slpress agent-guide</code>)</span>
              </span>
              <span class="disclosure-summary">${state.mcpGuideOpen ? "Click to collapse" : "Sent automatically to connected AI assistants · Click to view"}</span>
            </button>
            <div class="disclosure-body" id="mcpGuideBody" ${state.mcpGuideOpen ? "" : "hidden"}>
              <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
                <span class="field-hint">Sent automatically in the MCP <code>initialize</code> instructions field and available to CLI-only agents.</span>
                <button type="button" class="btn btn-subtle btn-sm" id="btnCopyGuide">${ICONS.copy}<span>Copy Guide</span></button>
              </div>
              <pre class="code-box code-box-recessed selectable">${esc(info.agent_guide)}</pre>
            </div>
          </section>
        </div>
      </div>
    `;
  }

  function bindMCPViewEvents() {
    const info = state.mcpInfo;
    if (!info) return;
    const active = (info.clients || []).find((c) => c.id === state.mcpActiveClient) || info.clients[0];

    document.querySelectorAll("[data-mcp-client]").forEach((b) => {
      b.onclick = () => {
        state.mcpActiveClient = b.dataset.mcpClient;
        renderView();
      };
    });
    const btnSnippet = document.getElementById("btnCopyMcpSnippet");
    if (btnSnippet) btnSnippet.onclick = () => copyText(active.snippet, `${active.name} MCP config copied`, btnSnippet);
    const cliBtn = document.getElementById("btnCopyMcpCli");
    if (cliBtn && active.cli) cliBtn.onclick = () => copyText(active.cli, "Claude Code CLI command copied", cliBtn);
    const guideBtn = document.getElementById("btnCopyGuide");
    if (guideBtn) guideBtn.onclick = () => copyText(info.agent_guide, "Agent guide copied", guideBtn);

    const toggleGuide = document.getElementById("btnToggleMcpGuide");
    if (toggleGuide) {
      toggleGuide.onclick = () => {
        state.mcpGuideOpen = !state.mcpGuideOpen;
        renderView();
      };
    }
  }

  // --- VIEW 4: Tools & Maintenance (4 Focused Sub-Tabs) ---
  function isRuntimeJobActive(id) {
    for (const j of state.activeJobs.values()) {
      if (j.status === "running" && j.kind === "runtime_install" && j.site_slug === id) {
        return true;
      }
    }
    return false;
  }

  function renderToolsView() {
    const rt = state.runtimes;
    const upd = state.updateStatus;
    const gc = state.gcResult;
    const items = (rt && rt.runtimes) || [];
    const installedCount = items.filter((i) => i.installed).length;
    const runtimesDir =
      (rt && rt.runtimes_dir) ||
      (state.appInfo && state.appInfo.runtimes_dir) ||
      ((state.appInfo && state.appInfo.home) ? `${state.appInfo.home}\\runtimes` : "");

    const subTabs = [
      ["general", "General"],
      ["import", "Import & Blueprints"],
      ["runtimes", "Runtimes & Storage"],
      ["cli", "CLI & Diagnostics"],
    ];

    let tabContent = "";
    if (state.toolsLoading && !rt) {
      tabContent = `<div class="tab-loading-inline"><span class="mini-spinner"></span><span>Loading Tools &amp; Maintenance…</span></div>`;
    } else if (state.toolsTab === "general") {
      tabContent = `
        <div class="split-2">
          <section class="section-block split-col-left">
            <div>
              <h3 class="section-title">Workspace, Editor &amp; Startup</h3>
              <p class="section-desc">Preferences saved locally on this PC.</p>
            </div>

            <div class="toggle-list">
              <div class="toggle-row">
                <div>
                  <div class="toggle-title" style="font-family:var(--font-sans)">Start Background Service on Windows Sign-In</div>
                  <div class="field-hint">Starts SleekLocal Press's lightweight background service (~18 MB RAM) at Windows sign-in. Closing this window always exits Desktop to 0 MB.</div>
                </div>
                <div style="display:flex;align-items:center;gap:8px;flex-shrink:0">
                  <span class="field-hint" id="signInSavingNote" hidden>Saving…</span>
                  <label class="switch">
                    <input type="checkbox" id="togStartAtSignIn" ${state.daemon && state.daemon.start_at_sign_in ? "checked" : ""} />
                    <span class="slider"></span>
                  </label>
                </div>
              </div>
            </div>

            <div class="form-row">
              <div class="field">
                <label for="selPreferredEditor">Preferred Code Editor</label>
                <select class="select" id="selPreferredEditor">
                  <option value="auto" ${((state.workspacePrefs && state.workspacePrefs.preferred_editor) || "auto") === "auto" ? "selected" : ""}>Auto-Detect (${esc(activeEditorLabel())})</option>
                  ${((state.workspacePrefs && state.workspacePrefs.editors) || [])
                    .map(
                      (ed) =>
                        `<option value="${esc(ed.id)}" ${state.workspacePrefs && state.workspacePrefs.preferred_editor === ed.id ? "selected" : ""}>${esc(ed.name)}${ed.installed ? " (Installed)" : " (Not found)"}</option>`
                    )
                    .join("")}
                  <option value="custom" ${state.workspacePrefs && state.workspacePrefs.preferred_editor === "custom" ? "selected" : ""}>Custom Executable (.exe)</option>
                </select>
              </div>
              <button type="button" class="btn btn-subtle" id="btnSaveEditorPref">Save</button>
            </div>

            <div class="field" id="customEditorRow" ${state.workspacePrefs && state.workspacePrefs.preferred_editor === "custom" ? "" : "hidden"}>
              <label for="inpCustomEditorPath">Custom Editor Executable</label>
              <div class="row-wrap-responsive">
                <input class="input" id="inpCustomEditorPath" value="${esc((state.workspacePrefs && state.workspacePrefs.custom_editor_path) || "")}" placeholder="C:\\Path\\To\\Editor.exe" />
                <button type="button" class="btn btn-subtle" id="btnPickCustomEditor">Browse…</button>
              </div>
            </div>

            <div class="field">
              <label for="inpBackupExportDir">Default Export / Cloud-Sync Folder (Optional)</label>
              <div class="row-wrap-responsive">
                <input class="input" id="inpBackupExportDir" value="${esc((state.workspacePrefs && state.workspacePrefs.backup_export_dir) || "")}" placeholder="e.g. D:\\Dropbox\\SleekLocal-Backups" />
                <button type="button" class="btn btn-subtle" id="btnPickBackupDir">Browse…</button>
                <button type="button" class="btn btn-subtle" id="btnSaveBackupDir">Save</button>
              </div>
              <span class="field-hint">Choose your Google Drive, Dropbox, or OneDrive folder to sync exports directly. Leave blank for default.</span>
            </div>
          </section>

          <section class="section-block split-col-right">
            <div class="stack-14">
              <div>
                <h3 class="section-title">App Updates</h3>
                <p class="section-desc">Downloads verified SleekLocal Press updates safely in the background without interrupting running sites until you click Apply Now.</p>
              </div>
              <div style="font-size:12.5px;color:var(--text-secondary)" class="tabular">
                Current version: <strong>${esc(upd ? upd.current_version : "0.1.0")}</strong> ·
                Status: <strong>${esc(upd ? upd.message : "Ready to check")}</strong>
              </div>
              <div class="header-actions">
                <button type="button" class="btn btn-subtle" id="btnStageUpdate">Check for Updates</button>
                ${
                  upd && upd.staged
                    ? `<button type="button" class="btn btn-primary" id="btnApplyUpdateTools">Apply Staged Update Now</button>`
                    : ""
                }
              </div>
            </div>
          </section>
        </div>
      `;
    } else if (state.toolsTab === "import") {
      tabContent = `
        <div class="split-2">
          <!-- LocalWP Importer -->
          <section class="section-block split-col-left">
            <div>
              <h3 class="section-title">LocalWP Site Importer</h3>
              <p class="section-desc">Copies your LocalWP site safely without changing the original folder. Imports your latest database automatically and rolls back if anything fails.</p>
            </div>
            <div class="field">
              <label for="lwpFolderInput">LocalWP Site Folder</label>
              <div class="row-wrap-responsive">
                <input class="input" id="lwpFolderInput" placeholder="C:\\Users\\...\\Local Sites\\my-client-site" />
                <button type="button" class="btn btn-subtle" id="btnPickLWPFolder">Browse…</button>
              </div>
            </div>
            <div class="form-row">
              <div class="field">
                <label for="lwpSlugInput">Site Name (optional)</label>
                <input class="input" id="lwpSlugInput" placeholder="auto from folder" />
              </div>
              <div class="field" style="max-width:140px">
                <label for="lwpPHPSelect">PHP Version</label>
                <select class="select" id="lwpPHPSelect">
                  <option value="8.4" selected>PHP 8.4</option>
                  <option value="8.5">PHP 8.5</option>
                  <option value="8.3">PHP 8.3</option>
                  <option value="8.2">PHP 8.2</option>
                </select>
              </div>
            </div>
            <label class="check-inline">
              <input type="checkbox" id="lwpHTTPSChk" checked />
              <span>Enable local HTTPS (<code>https://your-site.test</code>) after import</span>
            </label>
            ${state.lastImportWarning ? `<div class="alert-warn">${esc(state.lastImportWarning)}</div>` : ""}
            <div>
              <button type="button" class="btn btn-primary" id="btnStartLWPImport">Import LocalWP Site</button>
            </div>
          </section>

          <!-- Starter Blueprints -->
          <section class="section-block split-col-right">
            <div>
              <h3 class="section-title">Starter Blueprints (${state.blueprints.length})</h3>
              <p class="section-desc">Reusable templates with your preferred theme, plugins, and settings. Save one from any site's <strong>Share &amp; Clone</strong> tab.</p>
            </div>
            ${
              state.blueprints.length === 0
                ? `<div class="empty-inline">${
                    state.sites.length === 0
                      ? "Create a site first, then save it as a starter blueprint from its <strong>Share &amp; Clone</strong> tab."
                      : "No starter blueprints saved yet. Open any site's <strong>Share &amp; Clone</strong> tab to save one."
                  }</div>`
                : `<div class="flat-list">
                    ${state.blueprints
                      .map(
                        (b) => `
                      <div class="flat-row">
                        <div class="flat-row-main">
                          <div class="flat-row-title">
                            <span>${esc(b.name)}</span>
                            ${b.sanitized ? `<span class="pill pill-success">Sanitized</span>` : `<span class="pill pill-subtle">Unsanitized</span>`}
                            <span class="pill pill-subtle tabular">${fmtBytes(b.size_bytes)}</span>
                          </div>
                          <div class="flat-row-sub tabular" title="${esc(b.created_at || "")}">Source: ${esc(b.source_slug || "—")} · PHP ${esc(b.php_version || "—")} · ${esc(fmtDateTime(b.created_at))}</div>
                        </div>
                        <div class="flat-row-actions">
                          <button type="button" class="btn btn-danger btn-sm" data-bp-delete="${esc(b.name)}">Delete</button>
                        </div>
                      </div>`
                      )
                      .join("")}
                  </div>`
            }
          </section>
        </div>
      `;
    } else if (state.toolsTab === "runtimes") {
      tabContent = `
        <div class="stack-20">
          <!-- Disk Cleanup -->
          <section class="section-block">
            <div class="section-head">
              <div>
                <h3 class="section-title">Disk Cleanup &amp; Storage</h3>
                <p class="section-desc">Cleans temporary files, trims large logs, keeps your 5 newest automatic backups per site, and keeps 14 days of captured emails. Your sites and manual backups are never deleted.</p>
              </div>
              <div class="header-actions">
                <button type="button" class="btn btn-subtle btn-sm" id="btnRunGC">Run Disk Cleanup</button>
                <button type="button" class="btn btn-subtle btn-sm" id="btnPruneRuntimes">Remove Unused Versions</button>
              </div>
            </div>
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
              <span class="pill pill-subtle tabular">Sites Folder: ${rt ? fmtBytes(rt.home_disk_bytes) : "—"}</span>
              <span class="pill pill-subtle tabular">Installed Tools: ${rt ? fmtBytes(rt.total_bytes) : "—"} (${installedCount})</span>
            </div>
            ${
              runtimesDir
                ? `<div class="runtime-path-bar">
                     <span style="color:var(--text-muted);flex-shrink:0">Runtimes folder:</span>
                     <span class="runtime-path-code selectable" title="${esc(runtimesDir)}">${esc(runtimesDir)}</span>
                     <button type="button" class="btn btn-subtle btn-sm" id="btnToolsOpenRuntimesDir">${ICONS.folder}<span>Open Folder</span></button>
                   </div>`
                : ""
            }
            ${
              gc
                ? `<div class="alert-success tabular">
                     Freed <strong>${fmtBytes(gc.freed_bytes)}</strong> · Old auto-backups removed: ${gc.auto_snapshots_removed} · Logs trimmed: ${gc.logs_rotated} · Old emails removed: ${gc.mail_pruned} · Temp files cleared: ${gc.tmp_files_removed}
                   </div>`
                : ""
            }
          </section>

          <hr class="section-divider" style="margin:4px 0" />

          <!-- Runtime Catalog -->
          <section class="section-block">
            <div>
              <h3 class="section-title">Installed PHP, MariaDB &amp; Tools (${installedCount} installed / ${items.length} available)</h3>
              <p class="section-desc">SleekLocal Press only installs your default stack at setup to stay lightweight. Extra PHP and MariaDB versions download automatically when switching a site — or download ahead of time below.</p>
            </div>
            <div class="flat-list">
              ${items
                .map((i) => {
                  const meta = describeRuntimeItem(i);
                  const activeJob = isRuntimeJobActive(i.id);
                  const liveState = i.install_state || "";
                  const isDownloading = liveState === "downloading" || activeJob;
                  const isExtracting = liveState === "extracting";
                  const isCore = i.kind === "caddy" || i.kind === "wp-cli";
                  const canRemove = i.installed && !isCore && !i.in_use;
                  const removeReason = isCore
                    ? "Core tool required by SleekLocal Press"
                    : i.in_use
                      ? "Currently used by one or more sites"
                      : "";
                  const progressBadge = isExtracting
                    ? `<span class="pill pill-accent"><span class="mini-spinner" style="width:10px;height:10px;border-width:1.5px"></span><span>Extracting…</span></span>`
                    : isDownloading
                      ? `<span class="pill pill-accent tabular"><span class="mini-spinner" style="width:10px;height:10px;border-width:1.5px"></span><span>${esc(fmtDownloadProgress(i.downloaded_bytes, i.total_bytes, i.bytes_per_sec))}</span></span>`
                      : `<span class="pill ${i.installed ? "pill-success" : "pill-subtle"} tabular">${i.installed ? fmtBytes(i.size_bytes) : "Not installed"}</span>`;
                  return `
                <div class="flat-row">
                  <div class="flat-row-main">
                    <div class="flat-row-title">
                      <span>${esc(meta.title)}</span>
                      ${progressBadge}
                      ${i.default ? `<span class="pill pill-accent">Default</span>` : ""}
                      ${i.in_use ? `<span class="pill pill-subtle">In Use</span>` : ""}
                    </div>
                    <div class="flat-row-sub tabular">${esc(meta.desc)} · Version ${esc(i.version)}</div>
                    ${
                      i.installed && i.install_path
                        ? `<div class="flat-row-sub selectable" style="font-family:var(--font-mono);font-size:11px;color:var(--text-faint)">${esc(i.install_path)}</div>`
                        : ""
                    }
                  </div>
                  <div class="flat-row-actions">
                    ${
                      i.installed && i.install_path
                        ? `<button type="button" class="btn btn-ghost btn-sm" data-rt-open="${esc(i.install_path)}" title="Open folder in File Explorer">${ICONS.folder}<span>Open</span></button>`
                        : ""
                    }
                    ${
                      !i.installed
                        ? `<button type="button" class="btn btn-subtle btn-sm" data-rt-install="${esc(i.id)}" data-rt-title="${esc(meta.title)}" ${isDownloading || isExtracting ? "disabled" : ""}>${
                            isDownloading || isExtracting ? `<span class="mini-spinner"></span><span>Downloading…</span>` : "Download"
                          }</button>`
                        : canRemove
                          ? `<button type="button" class="btn btn-danger btn-sm" data-rt-remove="${esc(i.id)}" data-rt-title="${esc(meta.title)}">Remove</button>`
                          : `<button type="button" class="btn btn-subtle btn-sm" disabled title="${esc(removeReason)}">In Use</button>`
                    }
                  </div>
                </div>`;
                })
                .join("")}
            </div>
          </section>
        </div>
      `;
    } else if (state.toolsTab === "cli") {
      const inPath = !!(state.cliStatus && state.cliStatus.in_path);
      tabContent = `
        <div class="split-2">
          <section class="section-block split-col-left">
            <div class="section-head">
              <div>
                <h3 class="section-title">SleekLocal Press CLI (<code>sleek</code>)</h3>
                <p class="section-desc">Fast native command-line tool with 40+ commands, WP-CLI passthrough, and structured <code>--json</code> output.</p>
              </div>
              <span class="pill ${inPath ? "pill-success" : "pill-subtle"}">
                ${inPath ? "In User PATH" : "Not in User PATH"}
              </span>
            </div>
            <div class="field">
              <label>CLI Executable Path</label>
              <div class="row-wrap-responsive">
                <div class="input-recessed selectable" title="${esc((state.cliStatus && state.cliStatus.sleek_exe) || "slpress.exe")}">${esc((state.cliStatus && state.cliStatus.sleek_exe) || "slpress.exe")}</div>
                <button type="button" class="btn btn-subtle btn-sm" id="btnCopyCLIPath">${ICONS.copy}<span>Copy</span></button>
              </div>
            </div>
            <div class="header-actions">
              ${
                inPath
                  ? `<span class="pill pill-success" style="padding:5px 10px">${ICONS.check}<span>Verified in User PATH</span></span>`
                  : `<button type="button" class="btn btn-primary btn-sm" id="btnAddCLIPath">Add sleek to User PATH</button>`
              }
              <button type="button" class="btn btn-subtle btn-sm" id="btnOpenCLIDocs">CLI Reference ↗</button>
            </div>
            <div class="cli-cheat-grid">
              ${[
                "slpress create my-shop",
                "slpress wp my-shop -- plugin list",
                "slpress php my-shop 8.4",
                "slpress imagick my-shop on",
                "slpress snapshot save my-shop v1",
                "slpress doctor --json",
              ]
                .map(
                  (cmd) => `
                <div class="cli-cheat-row">
                  <code class="selectable">${esc(cmd)}</code>
                  <button type="button" class="btn btn-ghost btn-sm" data-copy-cli="${esc(cmd)}" style="height:22px;padding:0 6px;font-size:11px">Copy</button>
                </div>`
                )
                .join("")}
            </div>
          </section>

          <section class="section-block split-col-right">
            <div class="stack-14">
              <div>
                <h3 class="section-title">Diagnostics, Feedback &amp; Support</h3>
                <p class="section-desc">Spotted a bug? Export a redacted diagnostic logs <code>.zip</code> (passwords, security keys, and API tokens are stripped automatically) to attach to a GitHub issue.</p>
              </div>
              <div class="header-actions">
                <button type="button" class="btn btn-primary btn-sm" id="btnExportDiagnostics">${ICONS.download}<span>Export Diagnostic Logs (.zip)</span></button>
              </div>
              <hr class="section-divider" style="margin:6px 0" />
              <div class="header-actions">
                <button type="button" class="btn btn-subtle btn-sm" id="btnFeedbackGitHub">Report Bug / Feature Request ↗</button>
                <button type="button" class="btn btn-subtle btn-sm" id="btnFeedbackEmail">Email Feedback (hello@sleeklocal.com)</button>
              </div>
            </div>
          </section>
        </div>
      `;
    }

    return `
      <header class="workspace-header">
        <div class="workspace-header-left">
          <h1 class="workspace-title">Tools &amp; Maintenance</h1>
          <p class="workspace-subtitle">Configure workspace preferences, import LocalWP sites, manage runtimes &amp; storage, and export diagnostics.</p>
        </div>
        <div class="header-actions">
          <button type="button" class="btn btn-subtle btn-sm" id="btnRefreshTools">${ICONS.refresh}<span>Refresh</span></button>
        </div>
      </header>

      <nav class="tabs-bar" aria-label="Tools sections">
        ${subTabs
          .map(
            ([id, label]) =>
              `<button type="button" class="tab-btn ${state.toolsTab === id ? "active" : ""}" data-tools-tab="${id}">${label}</button>`
          )
          .join("")}
      </nav>

      <div class="workspace-body">
        ${tabContent}
      </div>
    `;
  }

  function describeRuntimeItem(i) {
    const id = String(i.id || "");
    const ver = String(i.version || "");
    if (id.startsWith("php-")) {
      const branch = id.slice(4);
      return {
        title: `PHP ${branch}`,
        desc: i.default ? "Default PHP runtime for WordPress sites" : "Optional PHP version for switching or testing sites",
      };
    }
    if (id.startsWith("mariadb-")) {
      const branch = id.slice(8);
      return {
        title: `MariaDB ${branch}`,
        desc: i.default ? "Default shared MySQL-compatible database server" : "Optional MariaDB database version",
      };
    }
    if (id.startsWith("xdebug-")) {
      const branch = id.slice(7);
      return {
        title: `Xdebug for PHP ${branch}`,
        desc: "Step-debugging extension (only loaded when you enable Xdebug on a site)",
      };
    }
    if (id.startsWith("imagick-")) {
      const branch = id.slice(8);
      return {
        title: `ImageMagick (Imagick) for PHP ${branch}`,
        desc: "Higher-quality image & PDF thumbnails (downloaded on demand, OFF by default)",
      };
    }
    switch (id) {
      case "wp-core":
        return {
          title: `WordPress Core ${ver}`,
          desc: "Offline WordPress installer cache for fast local site creation",
        };
      case "adminer":
        return {
          title: "Database Manager (Adminer)",
          desc: "1-click browser tool to view and edit site databases",
        };
      case "caddy":
        return {
          title: "Local Web Server (Caddy)",
          desc: "Serves your WordPress sites and handles local HTTPS certificates",
        };
      case "wp-cli":
        return {
          title: "WP-CLI",
          desc: "Command-line helper used for WordPress setup, URL rewrites, and updates",
        };
      case "wp-sqlite-integration":
        return {
          title: "SQLite Sandbox Drop-in",
          desc: "Lets Quick Sandbox sites run cleanly without a separate database server",
        };
      case "cloudflared":
        return {
          title: "Preview Tunnels (cloudflared)",
          desc: "Powers temporary password-protected client preview links",
        };
      default:
        return {
          title: id,
          desc: i.status_note || "SleekLocal Press tool",
        };
    }
  }

  function bindToolsViewEvents() {
    document.querySelectorAll("[data-tools-tab]").forEach((btn) => {
      btn.onclick = () => {
        state.toolsTab = btn.dataset.toolsTab;
        renderView();
      };
    });

    const btnRefTools = document.getElementById("btnRefreshTools");
    if (btnRefTools) {
      btnRefTools.onclick = () => withButtonBusy(btnRefTools, "Refreshing…", () => loadToolsData());
    }

    const btnPickLWP = document.getElementById("btnPickLWPFolder");
    if (btnPickLWP) {
      btnPickLWP.onclick = () =>
        withButtonBusy(btnPickLWP, "Browsing…", async () => {
          const r = await api().PickDirectory("Select LocalWP Site Folder");
          if (!r.ok) return showApiError(r);
          if (r.data && r.data.path) document.getElementById("lwpFolderInput").value = r.data.path;
        });
    }

    const btnStartLWP = document.getElementById("btnStartLWPImport");
    if (btnStartLWP) {
      btnStartLWP.onclick = () =>
        withButtonBusy(btnStartLWP, "Starting import…", async () => {
          const folder = document.getElementById("lwpFolderInput").value.trim();
          if (!folder) return toast("Select a LocalWP site folder first.", "warning");
          state.lastImportWarning = "";
          const useHTTPS = document.getElementById("lwpHTTPSChk").checked;
          const r = await api().ImportLocalWP({
            folder,
            slug: document.getElementById("lwpSlugInput").value.trim().toLowerCase(),
            php_version: document.getElementById("lwpPHPSelect").value,
            https: useHTTPS,
            port_only: !useHTTPS,
          });
          if (!r.ok) return showApiError(r);
          trackJob(r.data, "Importing LocalWP site");
        });
    }

    const btnRunGC = document.getElementById("btnRunGC");
    if (btnRunGC) {
      btnRunGC.onclick = () =>
        withButtonBusy(btnRunGC, "Cleaning up…", async () => {
          const r = await api().RunGC();
          if (!r.ok) return showApiError(r);
          state.gcResult = r.data;
          toast(`Cleanup finished — freed ${fmtBytes(r.data.freed_bytes)}`, "success");
          await loadToolsData();
        });
    }

    const btnPrune = document.getElementById("btnPruneRuntimes");
    if (btnPrune) {
      btnPrune.onclick = () =>
        withButtonBusy(btnPrune, "Removing…", async () => {
          const r = await api().PruneRuntimes();
          if (!r.ok) return showApiError(r);
          const n = (r.data.removed || []).length;
          toast(
            n > 0
              ? `Removed ${n} unused tool version${n === 1 ? "" : "s"}, freed ${fmtBytes(r.data.total_freed_bytes)}`
              : "No unused tool versions to remove",
            "success"
          );
          await loadToolsData();
        });
    }

    const btnOpenRtDir = document.getElementById("btnToolsOpenRuntimesDir");
    if (btnOpenRtDir) {
      const rtDir =
        (state.runtimes && state.runtimes.runtimes_dir) ||
        (state.appInfo && state.appInfo.runtimes_dir) ||
        ((state.appInfo && state.appInfo.home) ? `${state.appInfo.home}\\runtimes` : "");
      btnOpenRtDir.onclick = () => withButtonBusy(btnOpenRtDir, "Opening…", () => openLocalFolder(rtDir));
    }

    const btnStage = document.getElementById("btnStageUpdate");
    if (btnStage) {
      btnStage.onclick = () =>
        withButtonBusy(btnStage, "Checking for updates…", async () => {
          toast("Checking for verified SleekLocal Press updates…", "info");
          const r = await api().StageUpdate("");
          if (!r.ok) return showApiError(r);
          state.updateStatus = r.data;
          state.updateBannerDismissed = false;
          toast(r.data.message || "Update staged!", "success");
          await refreshUpdateBanner();
          renderView();
        });
    }

    const appUpd = document.getElementById("btnApplyUpdateTools");
    if (appUpd) appUpd.onclick = () => handleApplyUpdate(appUpd);

    document.querySelectorAll("[data-bp-delete]").forEach((b) => {
      b.onclick = () => {
        const bpName = b.dataset.bpDelete;
        confirmActionModal({
          title: `Delete Starter Blueprint "${bpName}"?`,
          message: `This permanently deletes the "${bpName}" blueprint archive. Existing sites created from it will not be affected.`,
          confirmLabel: "Delete Blueprint",
          confirmKind: "danger",
          busyLabel: "Deleting…",
          onConfirm: async () => {
            const r = await api().DeleteBlueprint(bpName);
            if (!r.ok) return showApiError(r);
            toast(`Deleted blueprint "${bpName}"`, "success");
            await loadToolsData();
          },
        });
      };
    });

    document.querySelectorAll("[data-rt-open]").forEach((b) => {
      b.onclick = () => withButtonBusy(b, "Opening…", () => openLocalFolder(b.dataset.rtOpen));
    });

    document.querySelectorAll("[data-rt-install]").forEach((b) => {
      b.onclick = () =>
        withButtonBusy(b, "Downloading…", async () => {
          const id = b.dataset.rtInstall;
          const label = b.dataset.rtTitle || id;
          const r = await api().InstallRuntime(id);
          if (!r.ok) return showApiError(r);
          trackJob(r.data, `Downloading ${label}`);
          toast(`Downloading ${label} in the background…`, "info");
          renderView();
        }, { keepDisabled: () => isRuntimeJobActive(b.dataset.rtInstall) });
    });

    document.querySelectorAll("[data-rt-remove]").forEach((b) => {
      b.onclick = () => {
        const id = b.dataset.rtRemove;
        const label = b.dataset.rtTitle || id;
        confirmActionModal({
          title: `Remove ${label}?`,
          message: `This removes ${label} from your local runtimes folder to free disk space. You can download it again anytime.`,
          confirmLabel: "Remove Tool",
          confirmKind: "danger",
          busyLabel: "Removing…",
          onConfirm: async () => {
            const r = await api().RemoveRuntime(id);
            if (!r.ok) return showApiError(r);
            toast(`Removed ${label} (freed ${fmtBytes(r.data.freed_bytes)})`, "success");
            await loadToolsData();
          },
        });
      };
    });

    const ghBtn = document.getElementById("btnFeedbackGitHub");
    if (ghBtn) ghBtn.onclick = () => openExternalURL("https://github.com/SleekEngine/sleeklocal-press/issues/new/choose");
    const mailBtn = document.getElementById("btnFeedbackEmail");
    if (mailBtn) mailBtn.onclick = () => openExternalURL("mailto:hello@sleeklocal.com?subject=SleekLocal Press%20Feedback");

    const btnExportDiag = document.getElementById("btnExportDiagnostics");
    if (btnExportDiag) {
      btnExportDiag.onclick = () =>
        withButtonBusy(btnExportDiag, "Exporting logs…", async () => {
          const d = new Date();
          const stamp = `${d.getFullYear()}${String(d.getMonth() + 1).padStart(2, "0")}${String(d.getDate()).padStart(2, "0")}`;
          const pick = await api().PickSaveZip("Export Redacted Diagnostic Logs", `slpress-diagnostics-${stamp}.zip`);
          if (!pick.ok) return showApiError(pick);
          if (!pick.data || !pick.data.path) return;
          const r = await api().ExportDiagnosticLogs(pick.data.path);
          if (!r.ok) return showApiError(r);
          toast(`Saved diagnostic logs (${r.data.files_included} files, ${fmtBytes(r.data.size_bytes)})`, "success");
        });
    }

    const btnCopyCLI = document.getElementById("btnCopyCLIPath");
    if (btnCopyCLI) {
      btnCopyCLI.onclick = () => copyText((state.cliStatus && state.cliStatus.sleek_exe) || "slpress.exe", "CLI path copied", btnCopyCLI);
    }
    const btnAddCLI = document.getElementById("btnAddCLIPath");
    if (btnAddCLI) {
      btnAddCLI.onclick = () =>
        withButtonBusy(btnAddCLI, "Adding to PATH…", async () => {
          const r = await api().AddCLIToUserPath();
          if (!r.ok) return showApiError(r);
          toast(r.data.added ? "Added SleekLocal Press CLI to your User PATH (open a new terminal to use `sleek`)" : "SleekLocal Press CLI is already in your User PATH", "success");
          await loadToolsData();
        });
    }
    const btnCLIDocs = document.getElementById("btnOpenCLIDocs");
    if (btnCLIDocs) btnCLIDocs.onclick = () => openExternalURL("https://sleeklocal.com/press/cli");
    document.querySelectorAll("[data-copy-cli]").forEach((btn) => {
      btn.onclick = () => copyText(btn.dataset.copyCli || "", "Command copied", btn);
    });

    const togSignIn = document.getElementById("togStartAtSignIn");
    if (togSignIn) {
      togSignIn.onchange = async () => {
        const enabled = togSignIn.checked;
        const note = document.getElementById("signInSavingNote");
        togSignIn.disabled = true;
        if (note) note.hidden = false;
        try {
          const r = await api().SetStartAtSignIn(enabled);
          if (!r.ok) {
            togSignIn.checked = !enabled;
            return showApiError(r);
          }
          toast(enabled ? "SleekLocal Press tray service will start automatically at Windows sign-in" : "Turned off auto-start at Windows sign-in", "success");
          await refreshCore();
        } finally {
          togSignIn.disabled = false;
          if (note) note.hidden = true;
        }
      };
    }

    const selEd = document.getElementById("selPreferredEditor");
    if (selEd) {
      selEd.onchange = () => {
        const customRow = document.getElementById("customEditorRow");
        if (customRow) customRow.hidden = selEd.value !== "custom";
      };
    }
    const btnPickEd = document.getElementById("btnPickCustomEditor");
    if (btnPickEd) {
      btnPickEd.onclick = () =>
        withButtonBusy(btnPickEd, "Browsing…", async () => {
          const r = await api().PickExecutable("Select Code Editor Executable (.exe)");
          if (!r.ok) return showApiError(r);
          if (r.data && r.data.path) document.getElementById("inpCustomEditorPath").value = r.data.path;
        });
    }
    const btnSaveEd = document.getElementById("btnSaveEditorPref");
    if (btnSaveEd) {
      btnSaveEd.onclick = () =>
        withButtonBusy(btnSaveEd, "Saving…", async () => {
          const preferred_editor = document.getElementById("selPreferredEditor").value;
          const custom_editor_path = document.getElementById("inpCustomEditorPath").value.trim();
          const r = await api().SetWorkspacePrefs({ preferred_editor, custom_editor_path });
          if (!r.ok) return showApiError(r);
          state.workspacePrefs = r.data;
          toast(`Preferred editor saved (${r.data.active_editor_name || preferred_editor})`, "success");
          renderView();
        });
    }
    const btnPickBkp = document.getElementById("btnPickBackupDir");
    if (btnPickBkp) {
      btnPickBkp.onclick = () =>
        withButtonBusy(btnPickBkp, "Browsing…", async () => {
          const r = await api().PickDirectory("Select Default Export / Cloud-Sync Folder");
          if (!r.ok) return showApiError(r);
          if (r.data && r.data.path) document.getElementById("inpBackupExportDir").value = r.data.path;
        });
    }
    const btnSaveBkp = document.getElementById("btnSaveBackupDir");
    if (btnSaveBkp) {
      btnSaveBkp.onclick = () =>
        withButtonBusy(btnSaveBkp, "Saving…", async () => {
          const backup_export_dir = document.getElementById("inpBackupExportDir").value.trim();
          const r = await api().SetWorkspacePrefs({ backup_export_dir });
          if (!r.ok) return showApiError(r);
          state.workspacePrefs = r.data;
          toast(backup_export_dir ? `Default export folder saved: ${backup_export_dir}` : "Reset default export folder to SleekLocal Press home", "success");
          renderView();
        });
    }
  }

  async function handleApplyUpdate(triggerBtn = null) {
    if (state.busyActions.has("apply-update")) return;
    state.busyActions.add("apply-update");
    try {
      await withButtonBusy(triggerBtn, "Applying update…", async () => {
        const r = await api().ApplyStagedUpdate();
        if (!r.ok) return showApiError(r);
        toast("Applying verified update — SleekLocal Press will restart running sites automatically…", "info");
      });
    } finally {
      state.busyActions.delete("apply-update");
    }
  }

  // --- Top-Level Navigation & Global Bindings ---
  async function switchTopView(target) {
    stopLogAutoRefresh();
    if (target === "sites") {
      if (state.sites.length > 0) {
        let slug = state.selectedSlug && state.sites.some((s) => s.slug === state.selectedSlug)
          ? state.selectedSlug
          : "";
        let tab = state.detailTab || "overview";
        if (!slug) {
          try {
            const savedSlug = localStorage.getItem("sleek_last_site");
            const savedTab = localStorage.getItem("sleek_last_tab");
            if (savedSlug && state.sites.some((s) => s.slug === savedSlug)) {
              slug = savedSlug;
              if (savedTab) tab = savedTab;
            }
          } catch {}
        }
        await openSiteDetail(slug || state.sites[0].slug, tab);
        return;
      }
      state.view = "sites";
      state.selectedSlug = null;
      renderSidebar();
      renderView();
      return;
    }
    state.view = target;
    renderSidebar();
    renderView();
    if (target === "mcp") await loadMCPData();
    else if (target === "tools") await loadToolsData(true);
  }

  const btnBrandHome = document.getElementById("btnBrandHome");
  if (btnBrandHome) btnBrandHome.onclick = () => switchTopView("sites");
  const btnLocalSitesHome = document.getElementById("btnLocalSitesHome");
  if (btnLocalSitesHome) btnLocalSitesHome.onclick = () => switchTopView("sites");

  const btnStartServiceBanner = document.getElementById("btnStartServiceBanner");
  if (btnStartServiceBanner) {
    btnStartServiceBanner.onclick = () =>
      withButtonBusy(btnStartServiceBanner, "Starting service…", handleStartBackgroundService);
  }
  const btnRetryServiceBanner = document.getElementById("btnRetryServiceBanner");
  if (btnRetryServiceBanner) {
    btnRetryServiceBanner.onclick = () =>
      withButtonBusy(btnRetryServiceBanner, "Connecting…", refreshCore);
  }

  document.getElementById("btnSidebarNewSite").onclick = () => openCreateSiteView();

  const sidebarUpdateAll = document.getElementById("btnSidebarUpdateAllWP");
  if (sidebarUpdateAll) {
    sidebarUpdateAll.onclick = async () => {
      if (state.busyActions.has("update-all-wp")) return;
      state.busyActions.add("update-all-wp");
      renderSidebar();
      try {
        const res = await api().UpdateWPCore("", true);
        if (!res.ok) return showApiError(res);
        trackJob(res.data, "Updating outdated WordPress sites");
      } finally {
        state.busyActions.delete("update-all-wp");
        renderSidebar();
      }
    };
  }

  const sidebarSearchInput = document.getElementById("sidebarSearchInput");
  if (sidebarSearchInput) {
    sidebarSearchInput.oninput = (e) => {
      state.searchQuery = e.target.value;
      renderSidebar();
    };
    sidebarSearchInput.onkeydown = (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        const firstRow = document.querySelector("#sidebarSiteList [data-rail-select]");
        if (firstRow) {
          firstRow.click();
          sidebarSearchInput.blur();
        }
      }
    };
  }

  const btnSidebarSearchToggle = document.getElementById("btnSidebarSearchToggle");
  if (btnSidebarSearchToggle) {
    btnSidebarSearchToggle.onclick = () => {
      // When >= 5 sites are shown, search stays visible so clicking the icon focuses the input instead of dead-clicking.
      if (state.sites.length >= 5) {
        focusSidebarSearch();
        return;
      }
      if (state.searchVisible && !state.searchQuery) {
        state.searchVisible = false;
        renderSidebar();
      } else {
        focusSidebarSearch();
      }
    };
  }

  const btnTitlebarSearch = document.getElementById("btnTitlebarSearch");
  if (btnTitlebarSearch) btnTitlebarSearch.onclick = openCommandPalette;

  // Frameless Titlebar Window Controls + Debounced Resize Sync (fixes Windows Snap maximize icon desync)
  const appWinEl = document.getElementById("appWindow");
  const winMaxIcon = document.getElementById("winMaxIcon");
  function syncMaxState(isMax) {
    if (appWinEl) appWinEl.classList.toggle("is-maximized", !!isMax);
    if (winMaxIcon) {
      winMaxIcon.innerHTML = isMax
        ? `<rect x="2" y="3.5" width="6.2" height="6.2" rx="0.9"/><path d="M3.8 3.5V2.4a.8.8 0 01.8-.8h5a.8.8 0 01.8.8v5a.8.8 0 01-.8.8H8.4"/>`
        : `<rect x="2.2" y="2.2" width="7.6" height="7.6" rx="1"/>`;
    }
  }
  let resizeSyncTimer = null;
  window.addEventListener("resize", () => {
    clearTimeout(resizeSyncTimer);
    resizeSyncTimer = setTimeout(() => {
      if (window.go && window.go.main && window.go.main.App && api().WindowIsMaximized) {
        api().WindowIsMaximized().then(syncMaxState).catch(() => {});
      }
    }, 120);
  });

  const btnWinMin = document.getElementById("btnWinMin");
  if (btnWinMin) btnWinMin.onclick = () => api().WindowMinimize();
  const btnWinMax = document.getElementById("btnWinMax");
  if (btnWinMax) btnWinMax.onclick = async () => syncMaxState(await api().WindowToggleMaximize());
  const btnWinClose = document.getElementById("btnWinClose");
  if (btnWinClose) btnWinClose.onclick = () => api().WindowClose();
  const titlebarEl = document.getElementById("titlebar");
  if (titlebarEl) {
    titlebarEl.ondblclick = async (e) => {
      if (e.target.closest("button")) return;
      syncMaxState(await api().WindowToggleMaximize());
    };
  }

  document.querySelectorAll(".nav-item").forEach((b) => {
    b.onclick = () => switchTopView(b.dataset.view);
  });

  document.getElementById("btnStopAllSidebar").onclick = async () => {
    if (state.busyActions.has("stop-all")) return;
    state.busyActions.add("stop-all");
    renderSidebar();
    try {
      const r = await api().StopAllSites();
      if (!r.ok) return showApiError(r);
      toast(`Stopped ${r.data.stopped_count} site${r.data.stopped_count === 1 ? "" : "s"}`, "success");
      await refreshCore();
      if (state.view === "detail" && state.selectedSlug) await loadDetailData({ silent: true });
    } finally {
      state.busyActions.delete("stop-all");
      renderSidebar();
    }
  };

  // --- Theme Management (System / Light / Dark) with Monotonic Sequence Guard ---
  const systemDarkQuery = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

  function resolveEffectiveTheme(pref) {
    if (pref === "dark") return "dark";
    if (pref === "light") return "light";
    return systemDarkQuery && systemDarkQuery.matches ? "dark" : "light";
  }

  function applyThemeUI(pref, syncNative = true) {
    const normalized = pref === "light" || pref === "dark" ? pref : "system";
    state.theme = normalized;
    const resolved = resolveEffectiveTheme(normalized);
    const prevResolved = document.documentElement.dataset.theme;
    document.documentElement.dataset.theme = resolved;
    document.querySelectorAll("#themeSwitcher .theme-opt").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.themeMode === normalized);
    });
    if (syncNative && window.go && window.go.main && window.go.main.App && api().SyncNativeTitlebar) {
      api().SyncNativeTitlebar(normalized, resolved).catch(() => {});
    }
    if (prevResolved !== resolved && state.view === "detail" && state.detailTab === "mail" && state.mailBodyMode === "html") {
      updateMailPreviewInPlace();
    }
  }

  async function setThemePreference(mode) {
    const reqId = ++themeReqId;
    applyThemeUI(mode, true);
    const r = await api().SetTheme(mode);
    if (reqId !== themeReqId) return;
    if (!r.ok) {
      showApiError(r, "Could not save theme preference");
      return;
    }
    applyThemeUI(r.data.theme || mode, false);
  }

  if (systemDarkQuery && systemDarkQuery.addEventListener) {
    systemDarkQuery.addEventListener("change", () => {
      if (state.theme === "system") {
        applyThemeUI("system", true);
      }
    });
  }

  document.querySelectorAll("#themeSwitcher .theme-opt").forEach((btn) => {
    btn.onclick = () => setThemePreference(btn.dataset.themeMode || "system");
  });

  const sleekLink = document.getElementById("sleekEngineLink");
  if (sleekLink) {
    sleekLink.onclick = () => {
      if (window.go && window.go.main && window.go.main.App) {
        openExternalURL("https://sleekengine.com");
      }
    };
  }

  const btnApplyUpdateBanner = document.getElementById("btnApplyUpdateBanner");
  if (btnApplyUpdateBanner) btnApplyUpdateBanner.onclick = () => handleApplyUpdate(btnApplyUpdateBanner);
  document.getElementById("btnDismissUpdateBanner").onclick = () => {
    state.updateBannerDismissed = true;
    document.getElementById("updateBanner").hidden = true;
  };

  async function boot() {
    applyThemeUI(state.theme, false);

    let tries = 0;
    while ((!window.go || !window.go.main || !window.go.main.App) && tries < 100) {
      await new Promise((r) => setTimeout(r, 30));
      tries++;
    }
    if (!window.go || !window.go.main || !window.go.main.App) {
      const vc = document.getElementById("viewContainer");
      if (vc) {
        vc.innerHTML = `<div class="welcome-empty"><h1>Could not connect to desktop bridge</h1><p>Please close and reopen SleekLocal.</p></div>`;
      }
      return;
    }

    const infoRes = await api().GetAppInfo();
    if (infoRes.ok) {
      state.appInfo = infoRes.data;
      document.getElementById("appVersionLabel").textContent = `v${infoRes.data.version}`;
      if (infoRes.data.theme) {
        applyThemeUI(infoRes.data.theme, true);
      }
    }

    // Fetch core daemon, sites list, workspace prefs, runtimes & active jobs before choosing initial view
    const [dRes, sRes, wpRes, rtRes, jobsRes] = await Promise.all([
      api().GetDaemonStatus(),
      api().ListSites(),
      api().GetWorkspacePrefs(),
      api().GetRuntimes(),
      api().ListJobs(10),
    ]);
    if (dRes.ok) {
      state.daemon = dRes.data;
      state.daemonOffline = false;
      state.daemonError = null;
    } else {
      state.daemon = null;
      state.daemonOffline = true;
      state.daemonError = dRes.error || { message: "Background service is offline." };
    }
    renderDaemonOfflineBanner();
    if (sRes.ok) state.sites = sRes.data || [];
    if (wpRes.ok) state.workspacePrefs = wpRes.data;
    if (rtRes.ok) state.runtimes = rtRes.data;
    if (jobsRes.ok && jobsRes.data && Array.isArray(jobsRes.data.jobs)) {
      for (const j of jobsRes.data.jobs) {
        if (j.status !== "running") continue;
        if (j.kind === "system_init_runtimes") {
          state.setupState.jobId = j.job_id;
          state.setupState.startedAt = Date.parse(j.created_at) || Date.now();
          state.setupState.progress = Math.max(5, Number(j.progress || 5));
          trackJob(j, "First-time setup");
        } else if (j.kind === "site_create" && j.site_slug) {
          state.creatingSite = {
            jobId: j.job_id,
            slug: j.site_slug,
            dbMode: "mariadb",
            phpVersion: "8.4",
            blueprint: "",
            group: "",
            https: true,
            startedAt: Date.parse(j.created_at) || Date.now(),
            stage: j.stage || "preparing_database",
            progress: Number(j.progress || 10),
            status: "running",
            error: null,
            result: null,
          };
          trackJob(j, `Creating site ${j.site_slug}`);
        } else {
          trackJob(j, formatJobStage(j.stage));
        }
      }
    }
    if (api().WindowIsMaximized) {
      api().WindowIsMaximized().then(syncMaxState).catch(() => {});
    }
    if (state.daemon && state.daemon.theme && !(state.appInfo && state.appInfo.theme && state.appInfo.theme !== "system")) {
      applyThemeUI(state.daemon.theme, true);
    }
    renderSidebar();
    refreshUpdateBanner();

    // Honor optional --view deep-link (e.g., mcp, tools, detail:slug:tab, modal:create, modal:unlock:slug).
    const iv = state.appInfo && state.appInfo.initial_view;
    if (iv) {
      if (iv === "mcp" || iv === "tools" || iv === "sites") {
        await switchTopView(iv);
      } else if (iv.startsWith("tools:")) {
        state.toolsTab = iv.slice("tools:".length) || "general";
        await switchTopView("tools");
      } else if (iv.startsWith("detail:")) {
        const parts = iv.split(":");
        if (parts[1]) await openSiteDetail(parts[1], parts[2] || "overview");
      } else if (iv === "modal:create" || iv === "create") {
        await openCreateSiteView();
      } else if (iv === "setup") {
        await startFirstTimeSetup();
      } else if (iv.startsWith("modal:unlock:")) {
        const slug = iv.slice("modal:unlock:".length);
        if (slug && state.sites.some((s) => s.slug === slug)) await openSiteDetail(slug, "overview");
        else if (state.sites.length > 0) await openSiteDetail(state.sites[0].slug, "overview");
        else renderView();
        if (slug) await openUnlockProtectModal(slug);
      } else {
        await switchTopView("sites");
      }
    } else if (!state.daemonOffline && (!areDefaultRuntimesReady(state.runtimes) || state.setupState.jobId)) {
      await startFirstTimeSetup();
    } else if (state.creatingSite && state.creatingSite.status === "running") {
      state.view = "creating";
      renderSidebar();
      renderView();
    } else {
      await switchTopView("sites");
    }

    // Gentle 6s background refresh for RAM/site status telemetry
    pollTimer = setInterval(async () => {
      if (document.hidden) return;
      await refreshCore();
    }, 6000);
  }

  // Expose lightweight hooks strictly for read-only visual verification / view navigation.
  window.__sleekUI = {
    switchView: switchTopView,
    openDetail: openSiteDetail,
    openCreateModal: openCreateSiteView,
    openCreateView: openCreateSiteView,
    openSetupView: startFirstTimeSetup,
    openUnlockModal: openUnlockProtectModal,
    openCommandPalette,
    setToolsTab: (tab) => {
      state.toolsTab = tab;
      if (state.view === "tools") renderView();
    },
    setTheme: async (mode) => {
      applyThemeUI(mode, true);
      return await api().SetTheme(mode);
    },
  };

  window.addEventListener("DOMContentLoaded", boot);
})();
