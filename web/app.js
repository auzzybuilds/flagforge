/* FlagForge dashboard — vanilla JS, no dependencies. */
(() => {
  "use strict";

  const root = document.getElementById("root");

  const state = {
    auth: null, // {setupRequired, authenticated, user}
    user: null,
    view: "flags",
    flags: [],
    users: [],
    keys: [],
    audit: [],
    search: "",
    live: "off",
    loading: true,
    modal: null, // {type, ...}
    toasts: [],
    secretKey: null,
  };

  let eventSource = null;
  let refreshTimer = null;
  let toastID = 0;

  const ICONS = {
    flag: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M5 21V4"/><path d="M5 4h11l-2.2 4L16 12H5"/></svg>',
    users: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="9" cy="8" r="3.2"/><path d="M2.8 20c.6-3.4 3-5.3 6.2-5.3s5.6 1.9 6.2 5.3"/><path d="M16 5.2a3 3 0 0 1 0 5.6"/><path d="M17.5 14.9c2 .6 3.3 2.3 3.7 5.1"/></svg>',
    key: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="3.5"/><path d="M10.5 12.5 20 3"/><path d="m16 7 3 3"/><path d="m13.5 9.5 2 2"/></svg>',
    audit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3h9l4 4v14H6z"/><path d="M15 3v4h4"/><path d="M9 12h7"/><path d="M9 16h5"/></svg>',
    plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
    edit: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 20h4L19 9l-4-4L4 16z"/><path d="m13.5 6.5 4 4"/></svg>',
    trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 7h16"/><path d="M9 7V4h6v3"/><path d="m6 7 1 13h10l1-13"/></svg>',
    search: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="6.5"/><path d="m20 20-4.2-4.2"/></svg>',
    close: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg>',
    logout: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M10 4H5v16h5"/><path d="M9 12h11"/><path d="m16 8 4 4-4 4"/></svg>',
    check: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12.5 4.5 4.5L19 7"/></svg>',
    shield: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 4.5 6v6c0 4.4 3.1 7.5 7.5 9 4.4-1.5 7.5-4.6 7.5-9V6z"/><path d="m9 12 2.2 2.2L15.5 10"/></svg>',
    bolt: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M13 3 5 13h5l-1 8 8-10h-5z"/></svg>',
    live: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M5 12a7 7 0 0 1 14 0"/><path d="M8.2 12a3.8 3.8 0 0 1 7.6 0"/><circle cx="12" cy="12" r="1.2" fill="currentColor"/></svg>',
  };

  const brandMark = `<span class="brand-mark" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="url(#ffg)" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round"><defs><linearGradient id="ffg" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#a5b4fc"/><stop offset="1" stop-color="#67e8f9"/></linearGradient></defs><path d="M6 21V3"/><path d="M6 4h11l-2.4 4L17 12H6"/></svg></span>`;

  // ---------- utilities ----------

  function esc(value) {
    return String(value ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function fmtDate(iso) {
    if (!iso) return "—";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "—";
    const now = Date.now();
    const diff = Math.max(0, now - d.getTime());
    if (diff < 60_000) return "just now";
    if (diff < 3_600_000) return `${Math.floor(diff / 60_000)}m ago`;
    if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)}h ago`;
    return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
  }

  function fmtFullDate(iso) {
    if (!iso) return "—";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "—";
    return d.toLocaleString(undefined, {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    });
  }

  function toast(message, kind = "info") {
    const id = ++toastID;
    state.toasts.push({ id, message, kind });
    renderToasts();
    setTimeout(() => {
      state.toasts = state.toasts.filter((t) => t.id !== id);
      renderToasts();
    }, 4200);
  }

  function renderToasts() {
    const host = document.getElementById("toasts");
    if (!host) return;
    host.innerHTML = state.toasts
      .map(
        (t) =>
          `<div class="toast ${t.kind}" role="status"><span class="toast-dot"></span><span>${esc(t.message)}</span></div>`
      )
      .join("");
  }

  async function api(path, options = {}) {
    const opts = {
      method: options.method || "GET",
      credentials: "same-origin",
      headers: { Accept: "application/json", ...(options.headers || {}) },
    };
    if (options.body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(options.body);
    }
    let res;
    try {
      res = await fetch(path, opts);
    } catch (err) {
      throw new Error("Network error. Check that the server is running.");
    }
    if (res.status === 204) return null;
    let data = null;
    const text = await res.text();
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (err) {
        data = null;
      }
    }
    if (!res.ok) {
      const message = (data && data.error && data.error.message) || `Request failed (${res.status})`;
      const error = new Error(message);
      error.status = res.status;
      error.code = data && data.error && data.error.code;
      throw error;
    }
    return data;
  }

  function initials(name) {
    const parts = String(name || "?").trim().split(/\s+/);
    const first = parts[0] ? parts[0][0] : "?";
    const last = parts.length > 1 ? parts[parts.length - 1][0] : "";
    return (first + last).toUpperCase();
  }

  function roleBadge(role) {
    const cls = role === "admin" ? "badge-indigo" : role === "editor" ? "badge-amber" : "";
    return `<span class="badge ${cls}">${esc(role)}</span>`;
  }

  function canEdit() {
    return state.user && (state.user.role === "admin" || state.user.role === "editor");
  }

  function isAdmin() {
    return state.user && state.user.role === "admin";
  }

  // ---------- boot / routing ----------

  async function boot() {
    try {
      const auth = await api("/api/auth/state");
      state.auth = auth;
      state.user = auth.user || null;
      if (auth.authenticated) {
        await loadView(state.view);
        connectEvents();
      }
    } catch (err) {
      toast(err.message, "error");
    } finally {
      state.loading = false;
      render();
    }
  }

  async function loadView(view) {
    state.view = view;
    if (!state.user) return;
    try {
      if (view === "flags") {
        const data = await api("/api/flags");
        state.flags = data.flags || [];
      } else if (view === "users") {
        const data = await api("/api/users");
        state.users = data.users || [];
      } else if (view === "keys") {
        const data = await api("/api/keys");
        state.keys = data.keys || [];
      } else if (view === "audit") {
        const data = await api("/api/audit?limit=200");
        state.audit = data.entries || [];
      }
    } catch (err) {
      if (err.status === 401) {
        handleSignedOut();
        return;
      }
      toast(err.message, "error");
    }
    render();
  }

  function scheduleRefresh(type) {
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(async () => {
      if (!state.user) return;
      if (type && type.startsWith("flag")) {
        // Refresh flags and audit in the background.
        try {
          const [flags, audit] = await Promise.all([
            api("/api/flags"),
            api("/api/audit?limit=200"),
          ]);
          state.flags = flags.flags || [];
          state.audit = audit.entries || [];
        } catch (err) {
          /* ignore transient refresh errors */
        }
        render();
      } else {
        loadView(state.view);
      }
    }, 180);
  }

  function connectEvents() {
    if (eventSource) {
      eventSource.close();
      eventSource = null;
    }
    if (!state.user || typeof EventSource === "undefined") return;
    setLive("reconnecting");
    eventSource = new EventSource("/api/events");
    eventSource.onopen = () => setLive("live");
    eventSource.onmessage = (event) => {
      setLive("live");
      try {
        const ev = JSON.parse(event.data);
        if (ev && ev.type) scheduleRefresh(ev.type);
      } catch (err) {
        scheduleRefresh();
      }
    };
    eventSource.onerror = () => {
      setLive("reconnecting");
      if (!state.user) disconnectEvents();
    };
  }

  function disconnectEvents() {
    if (eventSource) {
      eventSource.close();
      eventSource = null;
    }
    setLive("off");
  }

  function setLive(status) {
    state.live = status;
    const pill = document.getElementById("live-pill");
    if (!pill) return;
    pill.dataset.state = status;
    const label = pill.querySelector("span:last-child");
    if (label) {
      label.textContent = status === "live" ? "Live" : status === "reconnecting" ? "Reconnecting" : "Offline";
    }
  }

  function handleSignedOut() {
    disconnectEvents();
    state.user = null;
    state.flags = [];
    state.users = [];
    state.keys = [];
    state.audit = [];
    state.auth = { setupRequired: false, authenticated: false };
    render();
  }

  // ---------- rendering: auth ----------

  function renderAuth() {
    const setup = state.auth && state.auth.setupRequired;
    root.innerHTML = `
      <div class="auth">
        <section class="auth-brand">
          <div class="brand-row">${brandMark}<span>FlagForge</span></div>
          <div class="auth-hero">
            <h1>Ship features <span>with proof.</span></h1>
            <p>Feature flags, deterministic percentage rollouts and role-based access — with an audit trail for every change.</p>
            <ul class="auth-points">
              <li>${ICONS.bolt}<span>Deterministic bucketing by flag key and user key, stable across restarts.</span></li>
              <li>${ICONS.shield}<span>Admin, editor and viewer roles, hashed sessions and revocable SDK keys.</span></li>
              <li>${ICONS.live}<span>Live dashboard updates over server-sent events and Prometheus metrics.</span></li>
            </ul>
          </div>
          <div class="auth-foot">Single binary · JSON snapshot storage · no external dependencies</div>
        </section>
        <section class="auth-panel">
          <div class="auth-card">
            <h2>${setup ? "Create your admin account" : "Welcome back"}</h2>
            <p class="sub">${setup ? "This is the first run. The account you create here is the workspace admin." : "Sign in to manage flags, users and SDK keys."}</p>
            <div class="form-error" id="auth-error" role="alert"></div>
            <form id="auth-form" novalidate>
              ${
                setup
                  ? `<div class="field"><label for="auth-name">Name</label><input class="input" id="auth-name" name="name" autocomplete="name" placeholder="Auzzy" required /></div>`
                  : ""
              }
              <div class="field"><label for="auth-email">Email</label><input class="input" id="auth-email" name="email" type="email" autocomplete="email" placeholder="you@example.com" required /></div>
              <div class="field">
                <label for="auth-password">Password</label>
                <input class="input" id="auth-password" name="password" type="password" autocomplete="${setup ? "new-password" : "current-password"}" placeholder="${setup ? "At least 10 characters" : "Your password"}" required />
                ${setup ? '<span class="hint">Minimum 10 characters. Stored as PBKDF2-HMAC-SHA256 with a random salt.</span>' : ""}
              </div>
              <button class="btn btn-primary btn-block" id="auth-submit" type="submit">${setup ? "Create admin account" : "Sign in"}</button>
            </form>
          </div>
        </section>
      </div>
      <div class="toasts" id="toasts"></div>
    `;
    const form = document.getElementById("auth-form");
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const errBox = document.getElementById("auth-error");
      errBox.classList.remove("show");
      const fd = new FormData(form);
      const body = {
        email: String(fd.get("email") || "").trim(),
        password: String(fd.get("password") || ""),
      };
      if (setup) body.name = String(fd.get("name") || "").trim();
      const btn = document.getElementById("auth-submit");
      btn.disabled = true;
      try {
        const user = await api(setup ? "/api/setup" : "/api/auth/login", { method: "POST", body });
        state.user = user;
        state.auth = { setupRequired: false, authenticated: true, user };
        toast(setup ? "Admin account created." : `Welcome back, ${user.name.split(" ")[0]}.`, "success");
        state.loading = false;
        state.view = "flags";
        render();
        await loadView("flags");
        connectEvents();
      } catch (err) {
        errBox.textContent = err.message;
        errBox.classList.add("show");
        btn.disabled = false;
      }
    });
    renderToasts();
  }

  // ---------- rendering: app shell ----------

  const VIEW_META = {
    flags: { title: "Feature flags", sub: "Control rollouts, overrides and kill switches." },
    users: { title: "Team", sub: "Invite teammates and assign roles." },
    keys: { title: "SDK keys", sub: "Credentials for evaluating flags from your services." },
    audit: { title: "Audit log", sub: "Every state-changing action, newest first." },
  };

  function renderApp() {
    const meta = VIEW_META[state.view] || VIEW_META.flags;
    const counts = { flags: state.flags.length };
    const liveLabel = state.live === "live" ? "Live" : state.live === "reconnecting" ? "Reconnecting" : "Offline";
    root.innerHTML = `
      <div class="app">
        <aside class="sidebar">
          <div class="brand-row">${brandMark}<span class="brand-text">FlagForge</span></div>
          <nav class="nav" aria-label="Main navigation">
            <div class="nav-label">Workspace</div>
            ${navItem("flags", "Flags", ICONS.flag, counts.flags)}
            ${navItem("audit", "Audit", ICONS.audit, null)}
            <div class="nav-label">Admin</div>
            ${navItem("users", "Team", ICONS.users, null)}
            ${navItem("keys", "SDK keys", ICONS.key, null)}
          </nav>
          <div class="sidebar-foot">
            <div class="user-card">
              <div class="avatar" aria-hidden="true">${esc(initials(state.user.name))}</div>
              <div class="user-meta"><strong>${esc(state.user.name)}</strong><span>${esc(state.user.email)}</span></div>
              <button class="icon-btn" id="logout-btn" title="Sign out" aria-label="Sign out">${ICONS.logout}</button>
            </div>
          </div>
        </aside>
        <main class="main">
          <header class="topbar">
            <div>
              <h1>${esc(meta.title)}</h1>
              <p>${esc(meta.sub)}</p>
            </div>
            <div class="topbar-actions">
              <span class="live-pill" id="live-pill" data-state="${state.live}" title="Live updates">
                <span class="live-dot"></span><span>${liveLabel}</span>
              </span>
              ${state.view === "flags" ? `<button class="btn btn-primary" id="new-flag-btn">${ICONS.plus} New flag</button>` : ""}
              ${state.view === "users" ? `<button class="btn btn-primary" id="new-user-btn">${ICONS.plus} Add teammate</button>` : ""}
              ${state.view === "keys" ? `<button class="btn btn-primary" id="new-key-btn">${ICONS.plus} Create key</button>` : ""}
            </div>
          </header>
          <div id="view-content">${renderViewContent()}</div>
        </main>
      </div>
      <div id="modal-host">${renderModal()}</div>
      <div class="toasts" id="toasts"></div>
    `;
    bindAppEvents();
    renderToasts();
  }

  function navItem(view, label, icon, count) {
    return `<button class="nav-item ${state.view === view ? "active" : ""}" data-view="${view}">${icon}<span>${esc(label)}</span>${count !== null && count !== undefined ? `<span class="count">${count}</span>` : ""}</button>`;
  }

  function renderViewContent() {
    if (state.view === "flags") return renderFlagsView();
    if (state.view === "users") return renderUsersView();
    if (state.view === "keys") return renderKeysView();
    if (state.view === "audit") return renderAuditView();
    return "";
  }

  function renderFlagsView() {
    const flags = state.flags;
    const enabled = flags.filter((f) => f.enabled).length;
    const avg = flags.length ? Math.round(flags.reduce((s, f) => s + f.rolloutPercent, 0) / flags.length) : 0;
    const overrides = flags.reduce((s, f) => s + (f.allow ? f.allow.length : 0) + (f.deny ? f.deny.length : 0), 0);
    const q = state.search.trim().toLowerCase();
    const filtered = q
      ? flags.filter((f) => `${f.key} ${f.name} ${f.description || ""}`.toLowerCase().includes(q))
      : flags;
    const editable = canEdit();

    const rows = filtered
      .map((f) => {
        const overridesCount = (f.allow ? f.allow.length : 0) + (f.deny ? f.deny.length : 0);
        return `
          <tr>
            <td class="cell-main">
              <div class="flag-key">${esc(f.key)}</div>
              <div class="flag-name">${esc(f.name)}</div>
            </td>
            <td>
              <button class="switch" role="switch" aria-checked="${f.enabled ? "true" : "false"}" aria-label="Toggle ${esc(f.key)}" data-toggle-flag="${esc(f.key)}" ${editable ? "" : "disabled"}></button>
            </td>
            <td>
              <div class="rollout">
                <div class="rollout-top"><span>Rollout</span><strong>${f.rolloutPercent}%</strong></div>
                <div class="meter"><div class="meter-fill" data-width="${f.rolloutPercent}"></div></div>
              </div>
            </td>
            <td>
              ${
                overridesCount
                  ? `<span class="badge badge-amber" title="Allow: ${esc((f.allow || []).join(", ") || "none")} · Deny: ${esc((f.deny || []).join(", ") || "none")}">${overridesCount} override${overridesCount === 1 ? "" : "s"}</span>`
                  : `<span class="faint small">None</span>`
              }
            </td>
            <td>
              <div class="small">${esc(f.updatedBy || "—")}</div>
              <div class="faint small">v${f.version} · ${esc(fmtDate(f.updatedAt))}</div>
            </td>
            <td>
              <div class="actions">
                <button class="icon-btn" title="Edit flag" aria-label="Edit ${esc(f.key)}" data-edit-flag="${esc(f.key)}">${ICONS.edit}</button>
                <button class="icon-btn danger" title="Delete flag" aria-label="Delete ${esc(f.key)}" data-delete-flag="${esc(f.key)}">${ICONS.trash}</button>
              </div>
            </td>
          </tr>`;
      })
      .join("");

    return `
      <section class="stats" aria-label="Flag statistics">
        <div class="stat"><div class="stat-label">Total flags</div><div class="stat-value">${flags.length}</div><div class="stat-hint">in this workspace</div></div>
        <div class="stat"><div class="stat-label">Enabled</div><div class="stat-value">${enabled}</div><div class="stat-hint">${flags.length - enabled} disabled</div></div>
        <div class="stat"><div class="stat-label">Avg rollout</div><div class="stat-value">${avg}%</div><div class="stat-hint">across all flags</div></div>
        <div class="stat"><div class="stat-label">User overrides</div><div class="stat-value">${overrides}</div><div class="stat-hint">allow + deny entries</div></div>
      </section>
      <section class="panel">
        <div class="panel-head">
          <div><h2>All flags</h2><div class="sub">${flags.length} flag${flags.length === 1 ? "" : "s"} · evaluated by key with an SDK key</div></div>
          <div class="search">${ICONS.search}<input class="input" id="flag-search" type="search" placeholder="Search flags…" value="${esc(state.search)}" aria-label="Search flags" /></div>
        </div>
        ${
          flags.length === 0
            ? `<div class="empty">
                 <div class="empty-icon">${ICONS.flag}</div>
                 <h3>No flags yet</h3>
                 <p>Create your first flag, set a rollout percentage and evaluate it with an SDK key.</p>
                 ${editable ? `<button class="btn btn-primary" id="empty-new-flag">${ICONS.plus} Create your first flag</button>` : ""}
               </div>`
            : filtered.length === 0
            ? `<div class="empty"><h3>No matches</h3><p>No flag matches “${esc(state.search)}”.</p></div>`
            : `<div class="table-wrap"><table>
                 <thead><tr><th>Flag</th><th>State</th><th>Rollout</th><th>Overrides</th><th>Updated</th><th><span class="sr-only">Actions</span></th></tr></thead>
                 <tbody>${rows}</tbody>
               </table></div>`
        }
      </section>`;
  }

  function renderUsersView() {
    const rows = state.users
      .map(
        (u) => `
        <tr>
          <td>
            <div style="display:flex;align-items:center;gap:10px">
              <div class="avatar" aria-hidden="true">${esc(initials(u.name))}</div>
              <div><div style="font-weight:560">${esc(u.name)}</div><div class="faint small">${esc(u.email)}</div></div>
            </div>
          </td>
          <td>
            <select class="select" data-role-select="${esc(u.id)}" aria-label="Role for ${esc(u.name)}" ${u.id === state.user.id ? "disabled" : ""} style="max-width:130px;padding:6px 8px">
              ${["admin", "editor", "viewer"].map((r) => `<option value="${r}" ${u.role === r ? "selected" : ""}>${r}</option>`).join("")}
            </select>
          </td>
          <td class="small muted">${esc(fmtDate(u.createdAt))}</td>
          <td><div class="actions"><button class="icon-btn danger" title="Remove user" aria-label="Remove ${esc(u.email)}" data-delete-user="${esc(u.id)}" ${u.id === state.user.id ? "disabled" : ""}>${ICONS.trash}</button></div></td>
        </tr>`
      )
      .join("");
    return `
      <section class="panel">
        <div class="panel-head">
          <div><h2>Workspace members</h2><div class="sub">Admins manage everything. Editors manage flags. Viewers have read-only access.</div></div>
          <span class="badge badge-indigo">${state.users.length} member${state.users.length === 1 ? "" : "s"}</span>
        </div>
        <div class="table-wrap"><table>
          <thead><tr><th>Member</th><th>Role</th><th>Joined</th><th><span class="sr-only">Actions</span></th></tr></thead>
          <tbody>${rows}</tbody>
        </table></div>
      </section>`;
  }

  function renderKeysView() {
    const rows = state.keys
      .map(
        (k) => `
        <tr>
          <td><div style="font-weight:560">${esc(k.name)}</div><div class="faint small mono">${esc(k.prefix)}••••••••</div></td>
          <td class="small muted">${esc(fmtDate(k.createdAt))}</td>
          <td><div class="actions"><button class="icon-btn danger" title="Revoke key" aria-label="Revoke ${esc(k.name)}" data-delete-key="${esc(k.id)}">${ICONS.trash}</button></div></td>
        </tr>`
      )
      .join("");
    return `
      <div class="panel" style="margin-bottom:16px">
        <div class="panel-head" style="border-bottom:none">
          <div><h2>SDK keys</h2><div class="sub">Use a key with <code class="mono">Authorization: Bearer &lt;key&gt;</code> or <code class="mono">X-API-Key</code> on <code class="mono">POST /api/evaluate</code>. Keys are shown once and stored only as a SHA-256 hash.</div></div>
        </div>
      </div>
      <section class="panel">
        <div class="panel-head"><div><h2>Active keys</h2><div class="sub">${state.keys.length} key${state.keys.length === 1 ? "" : "s"}</div></div></div>
        ${
          state.keys.length === 0
            ? `<div class="empty"><div class="empty-icon">${ICONS.key}</div><h3>No SDK keys yet</h3><p>Create a key so your services can evaluate flags for users.</p><button class="btn btn-primary" id="empty-new-key">${ICONS.plus} Create key</button></div>`
            : `<div class="table-wrap"><table><thead><tr><th>Key</th><th>Created</th><th><span class="sr-only">Actions</span></th></tr></thead><tbody>${rows}</tbody></table></div>`
        }
      </section>`;
  }

  function renderAuditView() {
    const rows = state.audit
      .map(
        (e) => `
        <tr>
          <td class="small muted" style="white-space:nowrap">${esc(fmtFullDate(e.at))}</td>
          <td class="small">${esc(e.actor || "system")}</td>
          <td><span class="badge badge-indigo">${esc(e.action)}</span></td>
          <td class="mono small">${esc(e.target)}</td>
          <td class="small muted">${esc(e.details || "—")}</td>
        </tr>`
      )
      .join("");
    return `
      <section class="panel">
        <div class="panel-head">
          <div><h2>Recent activity</h2><div class="sub">Last ${state.audit.length} state-changing action${state.audit.length === 1 ? "" : "s"}</div></div>
        </div>
        ${
          state.audit.length === 0
            ? `<div class="empty"><div class="empty-icon">${ICONS.audit}</div><h3>No activity yet</h3><p>Create a flag or invite a teammate and it will show up here.</p></div>`
            : `<div class="table-wrap"><table><thead><tr><th>When</th><th>Actor</th><th>Action</th><th>Target</th><th>Details</th></tr></thead><tbody>${rows}</tbody></table></div>`
        }
      </section>`;
  }

  // ---------- modal ----------

  function renderModal() {
    const m = state.modal;
    if (!m) return "";
    if (m.type === "flag") {
      const editing = Boolean(m.flag);
      const f = m.flag || { key: "", name: "", description: "", enabled: false, rolloutPercent: 100, allow: [], deny: [] };
      return `
        <div class="modal-backdrop" data-close-modal="backdrop">
          <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title">
            <div class="modal-head">
              <div><h2 id="modal-title">${editing ? "Edit flag" : "New feature flag"}</h2><p>${editing ? `Updating ${esc(f.key)}` : "Keys are lowercase letters, numbers, dashes and underscores."}</p></div>
              <button class="icon-btn" data-close-modal="button" aria-label="Close">${ICONS.close}</button>
            </div>
            <form id="flag-form" novalidate>
              <div class="modal-body">
                <div class="form-error" id="modal-error" role="alert"></div>
                <div class="field">
                  <label for="flag-key">Key</label>
                  <input class="input mono" id="flag-key" name="key" value="${esc(f.key)}" placeholder="checkout-redesign" ${editing ? "disabled" : ""} required />
                </div>
                <div class="field">
                  <label for="flag-name">Name</label>
                  <input class="input" id="flag-name" name="name" value="${esc(f.name)}" placeholder="Checkout redesign" required />
                </div>
                <div class="field">
                  <label for="flag-description">Description</label>
                  <input class="input" id="flag-description" name="description" value="${esc(f.description || "")}" placeholder="Rolls out the new checkout flow to a share of users." />
                </div>
                <div class="field">
                  <label class="checkbox-row"><input type="checkbox" id="flag-enabled" name="enabled" ${f.enabled ? "checked" : ""} /><span>Flag is enabled</span></label>
                </div>
                <div class="field">
                  <label for="flag-rollout">Rollout percentage</label>
                  <div class="range-row">
                    <input type="range" id="flag-rollout" name="rollout" min="0" max="100" step="1" value="${f.rolloutPercent}" />
                    <span class="range-value" id="flag-rollout-value">${f.rolloutPercent}%</span>
                  </div>
                  <span class="hint">Deterministic: the same flag + user key always lands in the same bucket.</span>
                </div>
                <div class="field">
                  <label for="flag-allow">Always allow (user keys, comma or newline separated)</label>
                  <textarea class="textarea" id="flag-allow" name="allow" placeholder="user_42, beta-tester">${esc((f.allow || []).join(", "))}</textarea>
                </div>
                <div class="field">
                  <label for="flag-deny">Always deny</label>
                  <textarea class="textarea" id="flag-deny" name="deny" placeholder="internal-bot">${esc((f.deny || []).join(", "))}</textarea>
                </div>
              </div>
              <div class="modal-foot">
                <button class="btn btn-ghost" type="button" data-close-modal="cancel">Cancel</button>
                <button class="btn btn-primary" id="flag-save" type="submit">${editing ? "Save changes" : "Create flag"}</button>
              </div>
            </form>
          </div>
        </div>`;
    }
    if (m.type === "user") {
      return `
        <div class="modal-backdrop" data-close-modal="backdrop">
          <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title">
            <div class="modal-head">
              <div><h2 id="modal-title">Add teammate</h2><p>They can sign in right away with this password.</p></div>
              <button class="icon-btn" data-close-modal="button" aria-label="Close">${ICONS.close}</button>
            </div>
            <form id="user-form" novalidate>
              <div class="modal-body">
                <div class="form-error" id="modal-error" role="alert"></div>
                <div class="field"><label for="user-name">Name</label><input class="input" id="user-name" name="name" placeholder="Sam Rivera" required /></div>
                <div class="field"><label for="user-email">Email</label><input class="input" id="user-email" name="email" type="email" placeholder="sam@example.com" required /></div>
                <div class="field"><label for="user-password">Temporary password</label><input class="input" id="user-password" name="password" type="password" placeholder="At least 10 characters" autocomplete="new-password" required /></div>
                <div class="field"><label for="user-role">Role</label><select class="select" id="user-role" name="role"><option value="editor">Editor — manage flags</option><option value="viewer">Viewer — read only</option><option value="admin">Admin — manage everything</option></select></div>
              </div>
              <div class="modal-foot">
                <button class="btn btn-ghost" type="button" data-close-modal="cancel">Cancel</button>
                <button class="btn btn-primary" id="user-save" type="submit">Add teammate</button>
              </div>
            </form>
          </div>
        </div>`;
    }
    if (m.type === "key") {
      return `
        <div class="modal-backdrop" data-close-modal="backdrop">
          <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title">
            <div class="modal-head">
              <div><h2 id="modal-title">Create SDK key</h2><p>Name it after the service that will use it.</p></div>
              <button class="icon-btn" data-close-modal="button" aria-label="Close">${ICONS.close}</button>
            </div>
            <form id="key-form" novalidate>
              <div class="modal-body">
                <div class="form-error" id="modal-error" role="alert"></div>
                <div class="field"><label for="key-name">Key name</label><input class="input" id="key-name" name="name" placeholder="checkout-service" required /></div>
              </div>
              <div class="modal-foot">
                <button class="btn btn-ghost" type="button" data-close-modal="cancel">Cancel</button>
                <button class="btn btn-primary" id="key-save" type="submit">Create key</button>
              </div>
            </form>
          </div>
        </div>`;
    }
    if (m.type === "secret") {
      return `
        <div class="modal-backdrop" data-close-modal="backdrop">
          <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title">
            <div class="modal-head">
              <div><h2 id="modal-title">SDK key created</h2><p>Copy it now — it will not be shown again.</p></div>
              <button class="icon-btn" data-close-modal="button" aria-label="Close">${ICONS.close}</button>
            </div>
            <div class="modal-body">
              <p class="small muted" style="margin-top:0">Key name: <strong style="color:var(--text)">${esc(m.name)}</strong></p>
              <div class="secret-box"><code id="secret-value">${esc(m.key)}</code><button class="btn btn-sm" id="copy-secret" type="button">Copy</button></div>
              <p class="hint">Example: <code class="mono">curl -X POST /api/evaluate -H "Authorization: Bearer &lt;key&gt;" -d '{"flagKey":"…","userKey":"…"}'</code></p>
            </div>
            <div class="modal-foot"><button class="btn btn-primary" type="button" data-close-modal="button">Done</button></div>
          </div>
        </div>`;
    }
    if (m.type === "confirm") {
      return `
        <div class="modal-backdrop" data-close-modal="backdrop">
          <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title" style="width:min(100%,420px)">
            <div class="modal-head"><div><h2 id="modal-title">${esc(m.title)}</h2><p>${esc(m.message)}</p></div></div>
            <div class="modal-foot" style="padding-top:18px">
              <button class="btn btn-ghost" type="button" data-close-modal="cancel">Cancel</button>
              <button class="btn btn-danger" id="confirm-action" type="button">${esc(m.confirmLabel || "Delete")}</button>
            </div>
          </div>
        </div>`;
    }
    return "";
  }

  function openModal(modal) {
    state.modal = modal;
    const host = document.getElementById("modal-host");
    if (host) host.innerHTML = renderModal();
    bindModalEvents();
    const first = host && host.querySelector("input, select, textarea, button");
    if (first && modal.type !== "confirm" && modal.type !== "secret") first.focus();
  }

  function closeModal() {
    state.modal = null;
    const host = document.getElementById("modal-host");
    if (host) host.innerHTML = "";
  }

  function bindModalEvents() {
    const host = document.getElementById("modal-host");
    if (!host) return;
    host.querySelectorAll("[data-close-modal]").forEach((el) => {
      el.addEventListener("click", (e) => {
        if (el.dataset.closeModal === "backdrop" && e.target !== el) return;
        closeModal();
      });
    });
    const flagForm = document.getElementById("flag-form");
    if (flagForm) {
      const rollout = document.getElementById("flag-rollout");
      const rolloutValue = document.getElementById("flag-rollout-value");
      rollout.addEventListener("input", () => {
        rolloutValue.textContent = `${rollout.value}%`;
      });
      flagForm.addEventListener("submit", submitFlagForm);
    }
    const userForm = document.getElementById("user-form");
    if (userForm) userForm.addEventListener("submit", submitUserForm);
    const keyForm = document.getElementById("key-form");
    if (keyForm) keyForm.addEventListener("submit", submitKeyForm);
    const copyBtn = document.getElementById("copy-secret");
    if (copyBtn) {
      copyBtn.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(state.modal.key);
          toast("Key copied to clipboard.", "success");
        } catch (err) {
          toast("Select and copy the key manually.", "info");
        }
      });
    }
    const confirmBtn = document.getElementById("confirm-action");
    if (confirmBtn) {
      confirmBtn.addEventListener("click", async () => {
        confirmBtn.disabled = true;
        try {
          await state.modal.onConfirm();
          closeModal();
        } catch (err) {
          toast(err.message, "error");
          confirmBtn.disabled = false;
        }
      });
    }
  }

  function parseList(raw) {
    return String(raw || "")
      .split(/[\n,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
  }

  function showModalError(message) {
    const box = document.getElementById("modal-error");
    if (box) {
      box.textContent = message;
      box.classList.add("show");
    }
  }

  async function submitFlagForm(e) {
    e.preventDefault();
    const form = e.currentTarget;
    const fd = new FormData(form);
    const editing = state.modal.flag;
    const body = {
      name: String(fd.get("name") || "").trim(),
      description: String(fd.get("description") || "").trim(),
      enabled: form.querySelector("#flag-enabled").checked,
      rolloutPercent: Number(fd.get("rollout") || 0),
      allow: parseList(fd.get("allow")),
      deny: parseList(fd.get("deny")),
    };
    const btn = document.getElementById("flag-save");
    btn.disabled = true;
    try {
      if (editing) {
        await api(`/api/flags/${encodeURIComponent(editing.key)}`, { method: "PUT", body });
        toast(`Updated ${editing.key}.`, "success");
      } else {
        body.key = String(fd.get("key") || "").trim();
        await api("/api/flags", { method: "POST", body });
        toast(`Created ${body.key}.`, "success");
      }
      closeModal();
      await loadView("flags");
    } catch (err) {
      showModalError(err.message);
      btn.disabled = false;
    }
  }

  async function submitUserForm(e) {
    e.preventDefault();
    const form = e.currentTarget;
    const fd = new FormData(form);
    const body = {
      name: String(fd.get("name") || "").trim(),
      email: String(fd.get("email") || "").trim(),
      password: String(fd.get("password") || ""),
      role: String(fd.get("role") || "viewer"),
    };
    const btn = document.getElementById("user-save");
    btn.disabled = true;
    try {
      await api("/api/users", { method: "POST", body });
      toast(`Added ${body.name}.`, "success");
      closeModal();
      await loadView("users");
    } catch (err) {
      showModalError(err.message);
      btn.disabled = false;
    }
  }

  async function submitKeyForm(e) {
    e.preventDefault();
    const form = e.currentTarget;
    const fd = new FormData(form);
    const name = String(fd.get("name") || "").trim();
    const btn = document.getElementById("key-save");
    btn.disabled = true;
    try {
      const data = await api("/api/keys", { method: "POST", body: { name } });
      await loadView("keys");
      openModal({ type: "secret", name, key: data.key });
    } catch (err) {
      showModalError(err.message);
      btn.disabled = false;
    }
  }

  // ---------- event binding ----------

  function bindAppEvents() {
    document.querySelectorAll("[data-view]").forEach((el) => {
      el.addEventListener("click", () => {
        state.search = "";
        if (state.view !== el.dataset.view) {
          state.view = el.dataset.view;
          render();
          loadView(el.dataset.view);
        }
      });
    });
    const logout = document.getElementById("logout-btn");
    if (logout) {
      logout.addEventListener("click", async () => {
        try {
          await api("/api/auth/logout", { method: "POST" });
        } catch (err) {
          /* clear local state anyway */
        }
        toast("Signed out.", "info");
        handleSignedOut();
      });
    }
    const newFlag = document.getElementById("new-flag-btn");
    if (newFlag) newFlag.addEventListener("click", () => openModal({ type: "flag" }));
    const emptyFlag = document.getElementById("empty-new-flag");
    if (emptyFlag) emptyFlag.addEventListener("click", () => openModal({ type: "flag" }));
    const newUser = document.getElementById("new-user-btn");
    if (newUser) newUser.addEventListener("click", () => openModal({ type: "user" }));
    const newKey = document.getElementById("new-key-btn");
    if (newKey) newKey.addEventListener("click", () => openModal({ type: "key" }));
    const emptyKey = document.getElementById("empty-new-key");
    if (emptyKey) emptyKey.addEventListener("click", () => openModal({ type: "key" }));

    const search = document.getElementById("flag-search");
    if (search) {
      search.addEventListener("input", () => {
        state.search = search.value;
        const content = document.getElementById("view-content");
        if (content) {
          content.innerHTML = renderFlagsView();
          bindViewEvents();
          applyMeterWidths();
          const nextSearch = document.getElementById("flag-search");
          if (nextSearch) {
            nextSearch.focus();
            nextSearch.setSelectionRange(nextSearch.value.length, nextSearch.value.length);
          }
        }
      });
    }

    // Rollout meter widths are set via CSSOM (CSP keeps style-src 'self').
    applyMeterWidths();
    bindViewEvents();
  }

  function applyMeterWidths() {
    document.querySelectorAll(".meter-fill").forEach((el) => {
      const pct = Math.max(0, Math.min(100, Number(el.dataset.width || 0)));
      el.style.width = `${pct}%`;
    });
  }

  function bindViewEvents() {
    document.querySelectorAll("[data-toggle-flag]").forEach((el) => {
      el.addEventListener("click", async () => {
        const key = el.dataset.toggleFlag;
        const flag = state.flags.find((f) => f.key === key);
        if (!flag) return;
        el.disabled = true;
        try {
          await api(`/api/flags/${encodeURIComponent(key)}`, { method: "PUT", body: { enabled: !flag.enabled } });
          toast(`${key} ${!flag.enabled ? "enabled" : "disabled"}.`, "success");
          await loadView("flags");
        } catch (err) {
          toast(err.message, "error");
          el.disabled = false;
        }
      });
    });
    document.querySelectorAll("[data-edit-flag]").forEach((el) => {
      el.addEventListener("click", () => {
        const flag = state.flags.find((f) => f.key === el.dataset.editFlag);
        if (flag) openModal({ type: "flag", flag });
      });
    });
    document.querySelectorAll("[data-delete-flag]").forEach((el) => {
      el.addEventListener("click", () => {
        const key = el.dataset.deleteFlag;
        openModal({
          type: "confirm",
          title: `Delete ${key}?`,
          message: "Evaluations for this flag will return enabled=false with reason not_found. This cannot be undone.",
          confirmLabel: "Delete flag",
          onConfirm: async () => {
            await api(`/api/flags/${encodeURIComponent(key)}`, { method: "DELETE" });
            toast(`Deleted ${key}.`, "success");
            await loadView("flags");
          },
        });
      });
    });
    document.querySelectorAll("[data-role-select]").forEach((el) => {
      el.addEventListener("change", async () => {
        const id = el.dataset.roleSelect;
        const role = el.value;
        try {
          await api(`/api/users/${encodeURIComponent(id)}`, { method: "PATCH", body: { role } });
          toast("Role updated.", "success");
          await loadView("users");
        } catch (err) {
          toast(err.message, "error");
          await loadView("users");
        }
      });
    });
    document.querySelectorAll("[data-delete-user]").forEach((el) => {
      el.addEventListener("click", () => {
        const id = el.dataset.deleteUser;
        const user = state.users.find((u) => u.id === id);
        if (!user) return;
        openModal({
          type: "confirm",
          title: `Remove ${user.name}?`,
          message: `${user.email} will be signed out and lose access immediately.`,
          confirmLabel: "Remove teammate",
          onConfirm: async () => {
            await api(`/api/users/${encodeURIComponent(id)}`, { method: "DELETE" });
            toast(`Removed ${user.name}.`, "success");
            await loadView("users");
          },
        });
      });
    });
    document.querySelectorAll("[data-delete-key]").forEach((el) => {
      el.addEventListener("click", () => {
        const id = el.dataset.deleteKey;
        const key = state.keys.find((k) => k.id === id);
        if (!key) return;
        openModal({
          type: "confirm",
          title: `Revoke ${key.name}?`,
          message: "Requests using this SDK key will start failing with 401 immediately.",
          confirmLabel: "Revoke key",
          onConfirm: async () => {
            await api(`/api/keys/${encodeURIComponent(id)}`, { method: "DELETE" });
            toast(`Revoked ${key.name}.`, "success");
            await loadView("keys");
          },
        });
      });
    });
  }

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && state.modal) closeModal();
  });

  function render() {
    if (state.loading) return;
    if (!state.user) {
      renderAuth();
    } else {
      renderApp();
    }
  }

  boot();
})();
