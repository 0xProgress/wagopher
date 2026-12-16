const ROUTE_PAGES = {
  "/": { canonical: "/", file: "/index.html", protected: false },
  "/index.html": { canonical: "/", file: "/index.html", protected: false },
  "/login": { canonical: "/login", file: "/login.html", protected: false },
  "/login.html": { canonical: "/login", file: "/login.html", protected: false },
  "/pair": { canonical: "/pair", file: "/pair.html", protected: false },
  "/pair.html": { canonical: "/pair", file: "/pair.html", protected: false },
  "/dashboard": {
    canonical: "/dashboard",
    file: "/dashboard.html",
    protected: true,
  },
  "/dashboard.html": {
    canonical: "/dashboard",
    file: "/dashboard.html",
    protected: true,
  },
  "/settings": {
    canonical: "/settings",
    file: "/settings.html",
    protected: true,
  },
  "/settings.html": {
    canonical: "/settings",
    file: "/settings.html",
    protected: true,
  },
};

let isAuthenticated = false;
let pendingRoute = "/dashboard";
let isNavigating = false;
let activePairEventSource = null;

function closeActivePairStream() {
  if (activePairEventSource) {
    try {
      activePairEventSource.close();
    } catch (_) { }
    activePairEventSource = null;
  }
}

function setTopLoader(state) {
  const bar = document.getElementById("top-loader");
  if (!bar) return;
  bar.classList.remove("active", "done");
  if (state === "start") {
    void bar.offsetWidth;
    bar.classList.add("active");
  } else if (state === "end") {
    bar.classList.add("done");
    setTimeout(() => bar.classList.remove("done"), 420);
  }
}

function setBtnLoading(btn, loading) {
  if (!btn) return;
  btn.disabled = loading;
  const sp = btn.querySelector(".spinner");
  if (sp) sp.hidden = !loading;
}

function showToast(message) {
  const toast = document.getElementById("toast");
  const msgEl = document.getElementById("toast-message");
  if (!toast || !msgEl) return;
  msgEl.textContent = message;
  toast.hidden = false;
  clearTimeout(window.__toastTimer);
  window.__toastTimer = setTimeout(() => {
    toast.hidden = true;
  }, 3600);
}

document.addEventListener("click", (e) => {
  if (e.target.closest("#toast-dismiss")) {
    const toast = document.getElementById("toast");
    if (toast) toast.hidden = true;
    return;
  }

  if (e.target.closest("#mobile-menu-btn")) {
    const drawer = document.getElementById("mobile-drawer");
    if (drawer) drawer.hidden = false;
    return;
  }

  if (e.target.closest("#mobile-close-btn")) {
    const drawer = document.getElementById("mobile-drawer");
    if (drawer) drawer.hidden = true;
    return;
  }

  const logoutBtn = e.target.closest("#nav-logout-btn");
  if (logoutBtn) {
    closeActivePairStream();
    fetch("/api/auth/logout", { method: "POST" }).finally(() => {
      isAuthenticated = false;
      syncAuthChrome();
      navigate("/login");
      showToast("Logged out");
    });
    return;
  }

  const navEl = e.target.closest("[data-nav]");
  if (navEl) {
    e.preventDefault();
    navigate(navEl.getAttribute("data-nav"));
  }
});

function syncAuthChrome() {
  document.querySelectorAll(".auth-only-link").forEach((el) => {
    el.hidden = !isAuthenticated;
  });

  const drawerLogin = document.getElementById("drawer-login-link");
  const primaryCta = document.getElementById("nav-primary-cta");
  const heroBtn = document.getElementById("hero-primary-btn");

  if (isAuthenticated) {
    if (drawerLogin) drawerLogin.hidden = true;
    if (primaryCta) {
      primaryCta.setAttribute("href", "/dashboard.html");
      primaryCta.setAttribute("data-nav", "/dashboard");
      const span = primaryCta.querySelector("span");
      if (span) span.textContent = "Dashboard";
    }
    if (heroBtn) {
      heroBtn.setAttribute("href", "/dashboard.html");
      heroBtn.setAttribute("data-nav", "/dashboard");
      const span = heroBtn.querySelector("span");
      if (span) span.textContent = "Open dashboard";
    }
  } else {
    if (drawerLogin) drawerLogin.hidden = false;
    if (primaryCta) {
      primaryCta.setAttribute("href", "/login.html");
      primaryCta.setAttribute("data-nav", "/login");
      const span = primaryCta.querySelector("span");
      if (span) span.textContent = "Sign in";
    }
    if (heroBtn) {
      heroBtn.setAttribute("href", "/pair.html");
      heroBtn.setAttribute("data-nav", "/pair");
      const span = heroBtn.querySelector("span");
      if (span) span.textContent = "Pair WhatsApp";
    }
  }
}

function highlightActiveNav(canonicalPath) {
  document.querySelectorAll("[data-nav]").forEach((link) => {
    link.classList.toggle(
      "active",
      link.getAttribute("data-nav") === canonicalPath,
    );
  });
}

async function navigate(path) {
  if (isNavigating) return;
  closeActivePairStream();
  const clean = path === "/" ? "/" : path.replace(/\/+$/, "");
  const route = ROUTE_PAGES[clean] || ROUTE_PAGES["/"];

  if (route.protected && !isAuthenticated) {
    pendingRoute = route.canonical;
    history.pushState({}, "", "/login");
    await loadPage("/login", false);
    showToast("Sign in required");
    return;
  }

  history.pushState({}, "", route.canonical);
  await loadPage(route.canonical, true);
}

async function loadPage(path, animate) {
  closeActivePairStream();
  const clean = path === "/" ? "/" : path.replace(/\/+$/, "");
  let route = ROUTE_PAGES[clean] || ROUTE_PAGES["/"];

  if (route.protected && !isAuthenticated) {
    pendingRoute = route.canonical;
    route = ROUTE_PAGES["/login"];
  }

  isNavigating = true;
  if (animate) setTopLoader("start");

  try {
    const res = await fetch(route.file, { cache: "no-store" });
    if (!res.ok) throw new Error("Failed to load page");
    const html = await res.text();
    const doc = new DOMParser().parseFromString(html, "text/html");

    const nextMain = doc.getElementById("page-root");
    const currentMain = document.getElementById("page-root");
    if (nextMain && currentMain) {
      currentMain.innerHTML = nextMain.innerHTML;
      currentMain.classList.remove("page-enter");
      void currentMain.offsetWidth;
      currentMain.classList.add("page-enter");
    }

    if (doc.title) document.title = doc.title;

    const drawer = document.getElementById("mobile-drawer");
    if (drawer) drawer.hidden = true;

    highlightActiveNav(route.canonical);
    syncAuthChrome();
    bindCurrentView(route.canonical);

    if (route.canonical === "/dashboard" || route.canonical === "/settings") {
      await loadOverview();
    } else if (route.canonical === "/pair") {
      const savedPhone = sessionStorage.getItem("wagopher_pair_phone");
      const phoneInput = document.getElementById("pair-phone-input");
      if (savedPhone && phoneInput && !phoneInput.value) {
        phoneInput.value = savedPhone;
      }
    }

    window.scrollTo({ top: 0, behavior: animate ? "smooth" : "auto" });
  } catch (err) {
    showToast("Could not load page");
  } finally {
    isNavigating = false;
    if (animate) setTopLoader("end");
  }
}

window.addEventListener("popstate", () => {
  loadPage(location.pathname, true);
});

window.addEventListener("beforeunload", () => {
  closeActivePairStream();
});

function bindCurrentView(canonicalPath) {
  if (canonicalPath === "/login") bindLoginView();
  if (canonicalPath === "/pair") bindPairView();
  if (canonicalPath === "/dashboard") bindDashboardView();
  if (canonicalPath === "/settings") bindSettingsView();
}

function bindLoginView() {
  document.querySelectorAll("[data-auth-mode]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const mode = btn.getAttribute("data-auth-mode");
      document
        .querySelectorAll("[data-auth-mode]")
        .forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      const passForm = document.getElementById("auth-password-form");
      const codeForm = document.getElementById("auth-code-form");
      if (passForm) passForm.hidden = mode !== "password";
      if (codeForm) codeForm.hidden = mode !== "whatsapp";
    });
  });

  const passForm = document.getElementById("auth-password-form");
  if (passForm) {
    passForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      const submitBtn = document.getElementById("login-submit-btn");
      setBtnLoading(submitBtn, true);
      setTopLoader("start");
      try {
        const phone = document.getElementById("login-phone").value.trim();
        const password = document.getElementById("login-password").value;

        const res = await fetch("/api/auth/login", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ phone, password }),
        });
        const data = await res.json();

        if (!res.ok) {
          showToast(data.error || "Sign in failed");
          return;
        }

        isAuthenticated = true;
        syncAuthChrome();
        const dest = data.redirect || pendingRoute || "/dashboard";
        pendingRoute = "/dashboard";
        await navigate(dest);
        showToast("Signed in");
      } finally {
        setBtnLoading(submitBtn, false);
        setTopLoader("end");
      }
    });
  }

  const sendCodeBtn = document.getElementById("send-wa-code-btn");
  if (sendCodeBtn) {
    sendCodeBtn.addEventListener("click", async () => {
      const phone = document.getElementById("code-phone").value.trim();
      if (!phone) {
        showToast("Enter phone number first");
        return;
      }
      setBtnLoading(sendCodeBtn, true);
      try {
        const res = await fetch("/api/auth/request-code", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ phone }),
        });
        const data = await res.json();

        if (!res.ok) {
          showToast(data.error || "Could not send code");
          return;
        }

        const note = document.getElementById("code-dispatch-note");
        if (note) note.textContent = data.message || "Code sent to WhatsApp.";
        showToast("Code sent to WhatsApp");
      } finally {
        setBtnLoading(sendCodeBtn, false);
      }
    });
  }

  const codeForm = document.getElementById("auth-code-form");
  if (codeForm) {
    codeForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      const verifyBtn = document.getElementById("verify-code-btn");
      const phone = document.getElementById("code-phone").value.trim();
      const code = document.getElementById("login-otp").value.trim();
      if (!code) {
        showToast("Enter login code");
        return;
      }
      setBtnLoading(verifyBtn, true);
      try {
        const res = await fetch("/api/auth/verify-code", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ phone, code }),
        });
        const data = await res.json();

        if (!res.ok) {
          showToast(data.error || "Invalid or expired code");
          return;
        }

        isAuthenticated = true;
        syncAuthChrome();
        const dest = data.redirect || pendingRoute || "/dashboard";
        pendingRoute = "/dashboard";
        await navigate(dest);
        showToast("Verified");
      } finally {
        setBtnLoading(verifyBtn, false);
      }
    });
  }
}

function renderQRBox(container, payload) {
  if (!container) return;
  container.hidden = false;
  container.innerHTML = "";

  const stage = document.createElement("div");
  stage.className = "qr-stage";

  const svgMarkup =
    window.WagopherQR && typeof window.WagopherQR.renderSVG === "function"
      ? window.WagopherQR.renderSVG(payload)
      : null;

  if (svgMarkup) {
    const frame = document.createElement("div");
    frame.className = "qr-canvas-frame";
    frame.innerHTML = svgMarkup;
    stage.appendChild(frame);

    const hint = document.createElement("div");
    hint.className = "caption-muted";
    hint.textContent = "Open WhatsApp → Linked Devices → Link a Device";
    stage.appendChild(hint);
  }

  const details = document.createElement("details");
  details.className = "qr-raw-details";
  if (!svgMarkup) details.open = true;

  const summary = document.createElement("summary");
  summary.textContent = svgMarkup
    ? "View raw QR payload"
    : "Scan QR payload in WhatsApp → Linked Devices";

  const codeEl = document.createElement("code");
  codeEl.textContent = payload;

  details.appendChild(summary);
  details.appendChild(codeEl);
  stage.appendChild(details);
  container.appendChild(stage);
}

function bindPairView() {
  const codeForm = document.getElementById("pair-code-form");
  if (codeForm) {
    codeForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      const btn = document.getElementById("pair-code-btn");
      const phone = document.getElementById("pair-phone-input").value.trim();
      sessionStorage.setItem("wagopher_pair_phone", phone);
      const out = document.getElementById("pair-code-result");
      out.hidden = false;
      out.textContent = "Requesting pairing code…";
      setBtnLoading(btn, true);

      try {
        const res = await fetch("/api/pair/code", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ phone }),
        });
        const data = await res.json();
        if (!res.ok) {
          out.textContent = data.error || "Failed to generate pairing code";
          return;
        }
        out.innerHTML = `<span class="caption-muted">Enter in WhatsApp → Linked Devices</span><span class="pairing-code-digits">${escapeHTML(data.code)}</span>`;
        showToast("Pairing code ready");
      } finally {
        setBtnLoading(btn, false);
      }
    });
  }

  const qrBtn = document.getElementById("start-qr-btn");
  if (qrBtn) {
    qrBtn.addEventListener("click", () => {
      closeActivePairStream();
      const out = document.getElementById("pair-qr-result");
      out.hidden = false;
      out.textContent = "Opening QR stream…";
      setBtnLoading(qrBtn, true);

      const es = new EventSource("/api/pair/qr");
      activePairEventSource = es;

      es.onmessage = async (ev) => {
        let evt;
        try {
          evt = JSON.parse(ev.data);
        } catch (_) {
          return;
        }
        if (evt.event === "code") {
          renderQRBox(out, evt.code);
        } else if (evt.event === "success") {
          out.textContent = `Linked: ${evt.account_jid}`;
          closeActivePairStream();
          setBtnLoading(qrBtn, false);
          showToast("Device linked");
          if (isAuthenticated) {
            await loadOverview();
          }
        } else {
          out.textContent = `Ended: ${evt.error || evt.event}`;
          closeActivePairStream();
          setBtnLoading(qrBtn, false);
        }
      };
      es.onerror = () => {
        closeActivePairStream();
        setBtnLoading(qrBtn, false);
      };
    });
  }
}

function bindDashboardView() {
  const refreshBtn = document.getElementById("refresh-dashboard-btn");
  if (refreshBtn) {
    refreshBtn.addEventListener("click", async () => {
      setBtnLoading(refreshBtn, true);
      try {
        await loadOverview();
        showToast("Refreshed");
      } finally {
        setBtnLoading(refreshBtn, false);
      }
    });
  }
}

function bindSettingsView() {
  const select = document.getElementById("settings-account-select");
  if (select) {
    select.addEventListener("change", (e) => {
      loadAccountState(e.target.value);
    });
  }

  const saveBtn = document.getElementById("save-account-btn");
  if (saveBtn) {
    saveBtn.addEventListener("click", async () => {
      const jid = document.getElementById("settings-account-select").value;
      if (!jid) {
        showToast("No account selected");
        return;
      }
      setBtnLoading(saveBtn, true);
      try {
        const payload = {
          bot_name:
            document.getElementById("set-bot-name").value.trim() || "Wagopher",
          prefix: document.getElementById("set-prefix").value.trim() || "!",
          cache_ttl_hours:
            parseInt(document.getElementById("set-ttl").value, 10) || 24,
          sudo_jids: document
            .getElementById("set-sudo")
            .value.split(",")
            .map((s) => s.trim())
            .filter(Boolean),
          owner_only: document.getElementById("set-owner-only").checked,
          auto_read: document.getElementById("set-auto-read").checked,
          react_on_cmd: document.getElementById("set-react-cmd").checked,
          send_to_self: document.getElementById("set-send-self").checked,
          cache_media: document.getElementById("set-cache-media").checked,
        };

        const res = await fetch(
          `/api/accounts/${encodeURIComponent(jid)}/settings`,
          {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(payload),
          },
        );
        if (res.status === 401) {
          isAuthenticated = false;
          syncAuthChrome();
          await navigate("/login");
          return;
        }
        if (res.ok) {
          showToast("Settings saved");
          await loadOverview();
        }
      } finally {
        setBtnLoading(saveBtn, false);
      }
    });
  }
}

function formatUptime(sec) {
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  return `${h}h ${m}m ${s}s`;
}

async function loadOverview() {
  const res = await fetch("/api/overview");
  if (res.status === 401) {
    isAuthenticated = false;
    syncAuthChrome();
    await loadPage("/login", false);
    return;
  }
  if (!res.ok) return;
  const data = await res.json();

  const upEl = document.getElementById("dash-uptime");
  const cmdEl = document.getElementById("dash-commands");
  const accEl = document.getElementById("dash-accounts");
  const ribEl = document.getElementById("ribbon-summary");

  if (upEl) upEl.textContent = formatUptime(data.uptime_seconds || 0);
  if (cmdEl) cmdEl.textContent = String(data.commands_loaded ?? 0);
  if (accEl) accEl.textContent = String(data.accounts_count ?? 0);
  if (ribEl) {
    ribEl.textContent = `${data.accounts_count ?? 0} linked account(s) · ${data.commands_loaded ?? 0} plugins loaded.`;
  }

  renderAccountsGrid(data.accounts || []);
  populateAccountSelect(data.accounts || []);
}

function renderAccountsGrid(accounts) {
  const grid = document.getElementById("dashboard-accounts-grid");
  if (!grid) return;
  grid.innerHTML = "";

  if (!accounts.length) {
    grid.innerHTML = `
      <div class="account-row-card card-enter">
        <strong>No linked accounts</strong>
        <p class="caption-muted">Pair a WhatsApp number to start.</p>
        <div style="margin-top:6px;"><a href="/pair.html" data-nav="/pair" class="btn-primary btn-sm">Pair number</a></div>
      </div>
    `;
    return;
  }

  accounts.forEach((acc, i) => {
    const cell = document.createElement("div");
    cell.className = "account-row-card card-enter";
    cell.style.animationDelay = `${Math.min(i * 40, 200)}ms`;
    cell.innerHTML = `
      <div class="account-row-top">
        <strong>${escapeHTML(acc.bot_name || "Wagopher")}</strong>
        <span class="utility-chip ${acc.connected ? "status-live" : "status-offline"}">${acc.connected ? "Connected" : "Offline"}</span>
      </div>
      <div class="caption-muted">${escapeHTML(acc.account_jid)} · Prefix <code>${escapeHTML(acc.prefix || "!")}</code></div>
      <div class="row-actions" style="margin-top:8px;">
        <button type="button" class="btn-secondary btn-sm" data-manage-jid="${escapeHTML(acc.account_jid)}">Settings</button>
        <button type="button" class="btn-secondary btn-sm" data-disconnect-jid="${escapeHTML(acc.account_jid)}">Disconnect</button>
      </div>
    `;
    grid.appendChild(cell);
  });

  grid.querySelectorAll("[data-manage-jid]").forEach((btn) => {
    btn.addEventListener("click", async () => {
      const jid = btn.getAttribute("data-manage-jid");
      sessionStorage.setItem("wagopher_selected_jid", jid);
      await navigate("/settings");
    });
  });

  grid.querySelectorAll("[data-disconnect-jid]").forEach((btn) => {
    btn.addEventListener("click", async () => {
      const jid = btn.getAttribute("data-disconnect-jid");
      const res = await fetch(`/api/accounts/${encodeURIComponent(jid)}`, {
        method: "DELETE",
      });
      if (res.status === 401) {
        isAuthenticated = false;
        syncAuthChrome();
        await navigate("/login");
        return;
      }
      if (res.ok) {
        showToast("Account disconnected");
        await loadOverview();
      }
    });
  });
}

function populateAccountSelect(accounts) {
  const select = document.getElementById("settings-account-select");
  if (!select) return;
  const saved = sessionStorage.getItem("wagopher_selected_jid");
  const prev = select.value || saved || "";
  select.innerHTML = "";

  accounts.forEach((acc) => {
    const opt = document.createElement("option");
    opt.value = acc.account_jid;
    opt.textContent = `${acc.bot_name || "Wagopher"} (${acc.account_jid})`;
    select.appendChild(opt);
  });

  const chosen = accounts.some((a) => a.account_jid === prev)
    ? prev
    : (accounts[0] && accounts[0].account_jid) || "";

  if (chosen) {
    select.value = chosen;
    loadAccountState(chosen);
  }
}

async function loadAccountState(jid) {
  if (!jid) return;
  const res = await fetch(`/api/accounts/${encodeURIComponent(jid)}/state`);
  if (res.status === 401) {
    isAuthenticated = false;
    syncAuthChrome();
    await loadPage("/login", false);
    return;
  }
  if (!res.ok) return;
  const state = await res.json();

  const a = state.account || {};
  const setVal = (id, v) => {
    const el = document.getElementById(id);
    if (el) el.value = v;
  };
  const setChk = (id, v) => {
    const el = document.getElementById(id);
    if (el) el.checked = !!v;
  };

  setVal("set-bot-name", a.bot_name || "Wagopher");
  setVal("set-prefix", a.prefix || "!");
  setVal("set-ttl", a.cache_ttl_hours || 24);
  setVal("set-sudo", (a.sudo_jids || []).join(", "));
  setChk("set-owner-only", a.owner_only);
  setChk("set-auto-read", a.auto_read);
  setChk("set-react-cmd", a.react_on_cmd);
  setChk("set-send-self", a.send_to_self);
  setChk("set-cache-media", a.cache_media);

  renderPluginsMatrix(jid, state.plugins || []);
}

function renderPluginsMatrix(jid, plugins) {
  const container = document.getElementById("plugins-matrix");
  if (!container) return;
  container.innerHTML = "";
  const chip = document.getElementById("plugin-count-chip");
  if (chip) chip.textContent = `${plugins.length} plugins`;

  plugins.forEach((plg, idx) => {
    const scope = plg.scope || { mode: "all", targets: [], allow_cmds: true };
    const drawerId = `info-${encodeURIComponent(plg.name)}`;
    const card = document.createElement("article");
    card.className = "plugin-card card-enter";
    card.style.animationDelay = `${Math.min(idx * 35, 210)}ms`;

    const schemaMap = new Map((plg.schema || []).map((f) => [f.key, f]));

    const schemaInputs = (plg.schema || [])
      .map((field) => {
        const val =
          plg.values && plg.values[field.key] !== undefined
            ? plg.values[field.key]
            : field.default;
        if (field.type === "bool") {
          return `
          <label class="check-pill">
            <input type="checkbox" data-schema-key="${escapeHTML(field.key)}" ${val ? "checked" : ""} />
            <span>${escapeHTML(field.label || field.key)}</span>
          </label>
        `;
        }
        const type = field.type === "number" ? "number" : "text";
        return `
        <label class="field-label">
          <span>${escapeHTML(field.label || field.key)}</span>
          <input class="text-input" type="${type}" data-schema-key="${escapeHTML(field.key)}" value="${escapeHTML(String(val ?? ""))}" />
        </label>
      `;
      })
      .join("");

    card.innerHTML = `
      <div class="plugin-card-head">
        <div class="plugin-title-group">
          <h3>${escapeHTML(plg.name)}</h3>
          <span class="utility-chip">${escapeHTML(plg.category || "general")}</span>
          <button type="button" class="info-btn" aria-expanded="false" aria-controls="${escapeHTML(drawerId)}" title="Plugin info">i</button>
        </div>
        <label class="check-pill">
          <input type="checkbox" data-role="enabled" ${plg.enabled ? "checked" : ""} />
          <span>Enabled</span>
        </label>
      </div>

      <div id="${escapeHTML(drawerId)}" class="plugin-info-drawer" hidden>
        <p><strong>Description:</strong> ${escapeHTML(plg.description || "No description.")}</p>
        ${plg.usage ? `<p style="margin-top:6px;"><strong>Usage:</strong> <code>${escapeHTML(plg.usage)}</code></p>` : ""}
      </div>

      <div class="scope-grid">
        <label class="field-label compact">
          <span>Chat Scope</span>
          <select class="select-input" data-role="scope-mode">
            <option value="all" ${scope.mode === "all" ? "selected" : ""}>All</option>
            <option value="private" ${scope.mode === "private" ? "selected" : ""}>Private</option>
            <option value="group" ${scope.mode === "group" ? "selected" : ""}>Group</option>
            <option value="allowlist" ${scope.mode === "allowlist" ? "selected" : ""}>Allowlist</option>
            <option value="blocklist" ${scope.mode === "blocklist" ? "selected" : ""}>Blocklist</option>
          </select>
        </label>
        <label class="field-label compact">
          <span>Targets</span>
          <input class="text-input" type="text" data-role="scope-targets" value="${escapeHTML((scope.targets || []).join(", "))}" placeholder="JIDs / LIDs" />
        </label>
      </div>

      <label class="check-pill" style="align-self:flex-start;">
        <input type="checkbox" data-role="allow-cmds" ${scope.allow_cmds ? "checked" : ""} />
        <span>Allow explicit command outside passive scope</span>
      </label>

      <div class="plugin-dynamic-fields">${schemaInputs}</div>

      <div class="plugin-card-foot">
        <span class="caption-muted">Per-account config</span>
        <button type="button" class="btn-primary btn-sm" data-role="save-plugin">
          <span class="btn-label">Save plugin</span>
          <span class="spinner" hidden aria-hidden="true"></span>
        </button>
      </div>
    `;

    const infoBtn = card.querySelector(".info-btn");
    const infoDrawer = card.querySelector(`#${CSS.escape(drawerId)}`);
    infoBtn.addEventListener("click", () => {
      const open = infoDrawer.hidden;
      infoDrawer.hidden = !open;
      infoBtn.setAttribute("aria-expanded", String(open));
    });

    const savePlgBtn = card.querySelector('[data-role="save-plugin"]');
    savePlgBtn.addEventListener("click", async () => {
      setBtnLoading(savePlgBtn, true);
      try {
        const enabled = card.querySelector('[data-role="enabled"]').checked;
        const scopePayload = {
          mode: card.querySelector('[data-role="scope-mode"]').value,
          targets: card
            .querySelector('[data-role="scope-targets"]')
            .value.split(",")
            .map((s) => s.trim())
            .filter(Boolean),
          allow_cmds: card.querySelector('[data-role="allow-cmds"]').checked,
        };
        const values = {};
        card.querySelectorAll("[data-schema-key]").forEach((input) => {
          const key = input.getAttribute("data-schema-key");
          const fieldSpec = schemaMap.get(key);
          if (input.type === "checkbox") {
            values[key] = input.checked;
          } else if (input.type === "number") {
            const parsed = Number(input.value);
            values[key] =
              input.value.trim() === "" || Number.isNaN(parsed)
                ? (fieldSpec?.default ?? 0)
                : parsed;
          } else {
            values[key] = input.value;
          }
        });

        const saveRes = await fetch(
          `/api/accounts/${encodeURIComponent(jid)}/plugins/${encodeURIComponent(plg.name)}`,
          {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ enabled, scope: scopePayload, values }),
          },
        );
        if (saveRes.status === 401) {
          isAuthenticated = false;
          syncAuthChrome();
          await navigate("/login");
          return;
        }
        if (saveRes.ok) {
          showToast(`Saved ${plg.name}`);
        }
      } finally {
        setBtnLoading(savePlgBtn, false);
      }
    });

    container.appendChild(card);
  });
}

function escapeHTML(str) {
  return String(str)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

async function initApp() {
  const initialPath =
    location.pathname === "/" ? "/" : location.pathname.replace(/\/+$/, "");
  const route = ROUTE_PAGES[initialPath] || ROUTE_PAGES["/"];
  if (route.protected) {
    pendingRoute = route.canonical;
  }

  const meRes = await fetch("/api/auth/me");
  if (meRes.ok) {
    const me = await meRes.json();
    isAuthenticated = !!me.authenticated;
  }

  syncAuthChrome();
  await loadPage(route.canonical, false);
}

initApp();
