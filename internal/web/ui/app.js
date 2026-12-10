document.addEventListener("alpine:init", () => {
  Alpine.data("dashboard", () => ({
    view: "login",
    page: "overview",
    notice: "",
    busy: false,
    loading: false,
    loadError: "",
    cooldown: 0,
    csrf: "",
    phone: "",
    code: "",
    remember: false,
    codeRequested: false,
    setupToken: "",
    initialized: false,
    setupAcknowledged: false,
    pairNumber: "",
    showPhonePair: false,
    pairingImage: "",
    pairCode: "",
    setupLinked: false,
    status: {},
    tools: [],
    settings: {},
    savedSettings: {},
    settingSaveIDs: {},
    stats: {},
    commands: [],
    commandSearch: "",
    logs: [],
    logFeature: "",
    logLevel: "",
    logsPaused: false,
    liveState: "Live",
    numbers: [],
    chats: [],
    chatSearch: "",
    sessions: [],
    newNumber: "",
    noticeTimer: null,
    get diskPercent() {
      const pct = Number(this.stats.disk_usage_percent || 0);
      return pct ? Math.round(pct) : null;
    },
    get cacheBucket() {
      return Math.min(100, Math.max(0, Math.round(this.cachePercent / 5) * 5));
    },
    get queueBucket() {
      return Math.min(100, Math.max(0, Math.round(this.queuePercent / 5) * 5));
    },
    flashNotice(msg) {
      this.notice = msg;
      window.clearTimeout(this.noticeTimer);
      if (msg) {
        this.noticeTimer = window.setTimeout(() => {
          this.notice = "";
        }, 3200);
      }
    },
    setChoice(key, value) {
      if (this.settings[key] === value) return;
      this.settings[key] = value;
      this.saveSetting(key);
    },
    toggleSwitch(key) {
      const next = this.settings[key] === "on" ? "off" : "on";
      this.settings[key] = next;
      this.saveSetting(key);
    },
    get cachePercent() {
      const limit = Number(this.stats.cache_limit_bytes || 0);
      if (!limit) return 0;
      return Math.min(
        100,
        Math.round((Number(this.stats.cache_bytes || 0) / limit) * 100),
      );
    },
    get queuePercent() {
      const cap = Number(this.stats.queue_capacity || 0);
      if (!cap) return 0;
      return Math.min(
        100,
        Math.round((Number(this.stats.queue_depth || 0) / cap) * 100),
      );
    },
    get diskPercent() {
      const pct = Number(this.stats.disk_usage_percent || 0);
      return pct ? Math.round(pct) : null;
    },
    nav: [
      { id: "overview", label: "Overview", icon: "⌂" },
      { id: "privacy", label: "Privacy controls", icon: "◈" },
      { id: "utilities", label: "Utilities", icon: "⌘" },
      { id: "commands", label: "Commands", icon: "⌕" },
      { id: "logs", label: "Activity logs", icon: "◷" },
      { id: "account", label: "Account", icon: "◎" },
    ],
    privacyCards: [
      {
        key: "antidelete",
        label: "Anti-delete",
        icon: "◈",
        description: "Preserve deleted messages in your private cache.",
      },
      {
        key: "antiedit",
        label: "Anti-edit",
        icon: "↻",
        description: "Keep a record when a message is edited.",
      },
      {
        key: "antiviewonce",
        label: "View-once",
        icon: "◉",
        description: "Apply your chosen view-once privacy mode.",
      },
      {
        key: "cache_media",
        label: "Media cache",
        icon: "▧",
        description: "Retain media locally according to your scope.",
      },
    ],
    privacySettings: [
      {
        key: "antidelete",
        chatListKey: "antidelete_chats",
        label: "Anti-delete",
        description:
          "Cache and forward deleted messages within the chosen scope.",
        choices: ["off", "all", "private", "groups", "chats"],
      },
      {
        key: "antiedit",
        chatListKey: "antiedit_chats",
        label: "Anti-edit",
        description: "Keep both the original and edited versions.",
        choices: ["off", "all", "private", "groups", "chats"],
      },
      {
        key: "antiviewonce",
        chatListKey: "antiviewonce_chats",
        label: "View-once privacy",
        description: "Choose where view-once media is handled.",
        choices: ["off", "all", "private", "groups", "chats"],
      },
      {
        key: "antiviewonce_mode",
        label: "View-once mode",
        description: "React first or automatically forward to your self-chat.",
        choices: ["react", "auto"],
      },
      {
        key: "cache_media",
        chatListKey: "cache_media_chats",
        label: "Media cache",
        description:
          "Media is stored privately on this device until it expires.",
        choices: ["off", "viewonce_only", "private", "groups", "all", "chats"],
      },
    ],
    toggleSettings: [
      {
        key: "away",
        label: "Away replies",
        description: "Send a cooldown-limited response to private messages.",
      },
      {
        key: "away_groups",
        label: "Away replies in groups",
        description: "Also send away replies in group chats.",
      },
      {
        key: "owner_only",
        label: "Owner-only commands",
        description: "Restrict command handling to the account owner.",
      },
      {
        key: "status_auto_view",
        label: "Auto-view statuses",
        description: "Automatically mark incoming statuses as viewed.",
      },
      {
        key: "ghost",
        label: "Ghost mode",
        description: "Hide online and read activity where WhatsApp permits.",
      },
    ],
    utilitySettings: [
      {
        key: "prefix",
        label: "Command prefix",
        description: "Prefix used for bot commands.",
        type: "text",
      },
      {
        key: "cache_ttl_h",
        label: "Cache retention (hours)",
        description: "Choose a value from 24 to 168 hours.",
        type: "number",
      },
      {
        key: "away_text",
        label: "Away message",
        description: "Short message sent while away.",
        type: "text",
      },
      {
        key: "away_cooldown_h",
        label: "Away cooldown (hours)",
        description: "Choose a value from 1 to 168 hours.",
        type: "number",
      },
      {
        key: "away_schedule",
        label: "Away schedule",
        description: "Optional local-time window, for example 22:00-07:00.",
        type: "text",
      },
      {
        key: "timezone",
        label: "Timezone",
        description: "IANA timezone used by the away schedule.",
        type: "text",
      },
      {
        key: "vo_react_emoji",
        label: "View-once reaction",
        description: "Emoji used by the react-first mode.",
        type: "text",
      },
    ],
    setupFeatures: [
      {
        key: "antidelete",
        label: "Anti-delete",
        description: "Keep cached copies of deleted messages.",
        value: "off",
        choices: [
          { value: "off", label: "off" },
          { value: "private", label: "private chats" },
          { value: "all", label: "all chats" },
        ],
      },
      {
        key: "antiedit",
        label: "Anti-edit",
        description: "Keep a copy of the message before an edit.",
        value: "off",
        choices: [
          { value: "off", label: "off" },
          { value: "private", label: "private chats" },
          { value: "all", label: "all chats" },
        ],
      },
      {
        key: "antiviewonce",
        label: "View-once privacy",
        description: "Choose where view-once messages are handled.",
        value: "off",
        choices: [
          { value: "off", label: "off" },
          { value: "private", label: "private chats" },
          { value: "all", label: "all chats" },
        ],
      },
      {
        key: "away",
        label: "Away replies",
        description: "Send a short reply while you are away.",
        value: "off",
        choices: [
          { value: "off", label: "off" },
          { value: "on", label: "on" },
        ],
      },
    ],
    get pageTitle() {
      const item = this.nav.find((entry) => entry.id === this.page);
      return item ? item.label : "Overview";
    },
    async loadChats() {
      try {
        const result = await this.api(
          `/api/chats?q=${encodeURIComponent(this.chatSearch)}`,
        );
        this.chats = result.chats || [];
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    selectedChatIDs(item) {
      return (this.settings[item.chatListKey] || "").split(",").filter(Boolean);
    },
    isChatSelected(item, id) {
      return this.selectedChatIDs(item).includes(id);
    },
    selectedChatCount(item) {
      return this.selectedChatIDs(item).length;
    },
    async toggleChat(item, chat) {
      const selected = this.selectedChatIDs(item);
      const next = selected.includes(chat.id)
        ? selected.filter((id) => id !== chat.id)
        : [...selected, chat.id];
      this.settings[item.chatListKey] = next.join(",");
      await this.saveSetting(item.chatListKey);
    },
    get pageLabel() {
      return this.page.replace("-", " ");
    },
    get uptimeLabel() {
      const seconds = Number(this.status.uptime_seconds || 0);
      const hours = Math.floor(seconds / 3600);
      const minutes = Math.floor((seconds % 3600) / 60);
      return hours ? `${hours}h ${minutes}m` : `${minutes}m`;
    },
    get connectionLabel() {
      if (this.status.connected) return "Connected";
      return this.status.linked ? "Connecting…" : "Needs pairing";
    },
    get filteredCommands() {
      const query = this.commandSearch.trim().toLowerCase();
      if (!query) return this.commands;
      return this.commands.filter((command) =>
        [
          command.Name,
          command.Summary,
          command.Category,
          ...(command.Aliases || []),
        ]
          .join(" ")
          .toLowerCase()
          .includes(query),
      );
    },
    get hasNoEnabledFeatures() {
      return !this.privacyCards.some((item) => this.isEnabled(item.key));
    },
    get missingTools() {
      return this.tools.filter((tool) => !tool.available);
    },
    get missingToolsLabel() {
      return this.missingTools
        .map((tool) => `${tool.name} is ${tool.reason}`)
        .join("; ");
    },
    async init() {
      if (this.initialized) return;
      this.initialized = true;
      let savedTheme = "";
      try {
        savedTheme = localStorage.getItem("wagopher-theme") || "";
      } catch (_) {}
      this.theme =
        savedTheme ||
        (window.matchMedia("(prefers-color-scheme: light)").matches
          ? "light"
          : "dark");
      document.documentElement.dataset.theme = this.theme;
      this.setupToken =
        new URLSearchParams(window.location.search).get("token") || "";
      if (this.setupToken) {
        await this.redeemSetup();
        return;
      }
      try {
        const session = await this.api("/api/auth/session");
        this.csrf = session.csrf_token;
        if (session.setup) {
          this.view = "setup";
          this.openPairingStream();
          return;
        }
        this.view = "app";
        await this.loadAll();
      } catch (_) {
        this.view = "login";
      }
    },
    async finishSetup() {
      this.busy = true;
      try {
        for (const item of this.setupFeatures) {
          if (item.value !== "off") {
            await this.api(`/api/settings/${encodeURIComponent(item.key)}`, {
              method: "PUT",
              body: JSON.stringify({ value: item.value }),
            });
          }
        }
        this.view = "app";
        await this.loadAll();
      } catch (error) {
        this.flashNotice(error.message);
      } finally {
        this.busy = false;
      }
    },
    async api(path, options = {}) {
      const headers = new Headers(options.headers || {});
      if (options.body && !(options.body instanceof FormData)) {
        headers.set("Content-Type", "application/json");
      }
      if (options.method && options.method !== "GET" && this.csrf) {
        headers.set("X-CSRF-Token", this.csrf);
      }
      const response = await fetch(path, {
        ...options,
        headers,
        credentials: "same-origin",
      });
      const rawText = await response.text();
      const type = response.headers.get("content-type") || "";
      let body = rawText;
      if (rawText && type.includes("application/json")) {
        try {
          body = JSON.parse(rawText);
        } catch {
          throw new Error("Server returned invalid JSON.");
        }
      }
      if (!response.ok) {
        throw new Error(
          body && typeof body === "object" && body.error
            ? body.error.message
            : rawText || "Request could not be completed.",
        );
      }
      return body;
    },
    async redeemSetup() {
      this.busy = true;
      try {
        const result = await this.api("/api/auth/setup", {
          method: "POST",
          body: JSON.stringify({ token: this.setupToken }),
        });
        this.csrf = result.csrf_token;
        this.view = "setup";
        history.replaceState(null, "", "/setup");
        this.openPairingStream();
      } catch (error) {
        this.flashNotice(error.message);
        this.view = "setup";
      } finally {
        this.busy = false;
      }
    },
    async requestCode() {
      this.busy = true;
      this.flashNotice("");
      try {
        const result = await this.api("/api/auth/request-code", {
          method: "POST",
          body: JSON.stringify({ number: this.phone }),
        });
        this.codeRequested = true;
        this.flashNotice(
          "If this number is authorised, a sign-in code will arrive shortly.",
        );
        this.cooldown = Math.max(Number(result.retry_after_seconds || 0), 60);
        window.clearInterval(this.cooldownTimer);
        this.cooldownTimer = window.setInterval(() => {
          this.cooldown = Math.max(0, this.cooldown - 1);
          if (!this.cooldown) window.clearInterval(this.cooldownTimer);
        }, 1000);
      } catch (error) {
        this.flashNotice(error.message);
      } finally {
        this.busy = false;
      }
    },
    async verifyCode() {
      this.busy = true;
      this.flashNotice("");
      try {
        const result = await this.api("/api/auth/verify", {
          method: "POST",
          body: JSON.stringify({
            number: this.phone,
            code: this.code,
            remember: this.remember,
          }),
        });
        this.csrf = result.csrf_token;
        this.view = "app";
        await this.loadAll();
      } catch (error) {
        this.flashNotice(error.message);
      } finally {
        this.busy = false;
      }
    },
    openPairingStream() {
      if (this.pairStream) this.pairStream.close();
      this.pairStream = new EventSource("/api/pair/stream");
      ["qr", "phone_code", "success", "timeout", "error"].forEach((type) => {
        this.pairStream.addEventListener(type, (event) =>
          this.handlePairingEvent(event),
        );
      });
    },
    async handlePairingEvent(event) {
      const update = JSON.parse(event.data);
      if (update.type === "qr") {
        try {
          const image = await fetch("/api/pair/qr-image", {
            method: "POST",
            credentials: "same-origin",
            headers: {
              "Content-Type": "application/json",
              "X-CSRF-Token": this.csrf,
            },
            body: JSON.stringify({ code: update.code }),
          });
          if (image.ok)
            this.pairingImage = URL.createObjectURL(await image.blob());
        } catch (_) {}
      } else if (update.type === "phone_code") {
        this.pairCode = update.code;
      } else if (update.type === "success") {
        this.flashNotice("");
        this.setupLinked = true;
        this.pairStream.close();
      } else if (update.type === "timeout" || update.type === "error") {
        this.flashNotice("Pairing expired. Start a new QR code to try again.");
      }
    },
    async startQR() {
      this.flashNotice("");
      try {
        await this.api("/api/pair/qr", { method: "POST", body: "{}" });
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async pairPhone() {
      this.busy = true;
      try {
        const result = await this.api("/api/pair/phone", {
          method: "POST",
          body: JSON.stringify({ number: this.pairNumber }),
        });
        this.pairCode = result.code;
      } catch (error) {
        this.flashNotice(error.message);
      } finally {
        this.busy = false;
      }
    },
    setView(page) {
      this.page = page;
      if (page === "privacy") this.loadChats();
      if (page === "account") {
        this.loadNumbers();
        this.loadSessions();
      }
    },
    async loadAll() {
      this.loading = true;
      this.loadError = "";
      try {
        const jobs = [
          this.loadStatus(),
          this.loadSettings(),
          this.loadCommands(),
          this.loadLogs(),
          this.loadStats(),
        ];
        await Promise.all(jobs);
        this.openEvents();
      } catch (error) {
        this.loadError = error.message || "Dashboard data could not be loaded.";
      } finally {
        this.loading = false;
      }
    },
    async loadStatus() {
      this.status = await this.api("/api/status");
      this.tools = Object.values(this.status.tools || {});
    },
    async loadSettings() {
      const result = await this.api("/api/settings");
      this.settings = result.values || {};
      this.savedSettings = { ...this.settings };
    },
    async loadCommands() {
      const result = await this.api("/api/commands");
      this.commands = result.commands || [];
    },
    async loadLogs() {
      const query = new URLSearchParams();
      if (this.logFeature) query.set("feature", this.logFeature);
      if (this.logLevel) query.set("level", this.logLevel);
      const result = await this.api(`/api/logs?${query.toString()}`);
      this.logs = result.logs || [];
    },
    async loadStats() {
      this.stats = await this.api("/api/stats");
    },
    async loadNumbers() {
      try {
        const result = await this.api("/api/auth/numbers");
        this.numbers = result.numbers || [];
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async loadSessions() {
      try {
        const result = await this.api("/api/auth/sessions");
        this.sessions = result.sessions || [];
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    openEvents() {
      if (this.events) this.events.close();
      this.events = new EventSource("/api/events");
      this.events.addEventListener("status", (event) => {
        try {
          this.status = { ...this.status, ...JSON.parse(event.data) };
        } catch (_) {}
      });
      this.events.addEventListener("feature", (event) => {
        try {
          if (!this.logsPaused) {
            const entry = JSON.parse(event.data);
            if (
              (!this.logFeature || entry.Feature === this.logFeature) &&
              (!this.logLevel || entry.Level === this.logLevel)
            ) {
              this.logs.unshift(entry);
              this.logs = this.logs.slice(0, 200);
            }
          }
        } catch (_) {}
      });
      this.events.onopen = () => {
        this.liveState = "Live";
      };
      this.events.onerror = () => {
        this.liveState = "Reconnecting…";
      };
    },
    isEnabled(key) {
      return this.settings[key] && this.settings[key] !== "off";
    },
    async saveSetting(key) {
      const previous = this.savedSettings[key];
      const value = this.settings[key];
      const requestID = (this.settingSaveIDs[key] || 0) + 1;
      this.settingSaveIDs[key] = requestID;
      try {
        await this.api(`/api/settings/${encodeURIComponent(key)}`, {
          method: "PUT",
          body: JSON.stringify({ value }),
        });
        if (this.settingSaveIDs[key] === requestID) {
          this.savedSettings[key] = value;
          this.flashNotice("Setting saved.");
        }
      } catch (error) {
        if (this.settingSaveIDs[key] === requestID) {
          if (this.settings[key] === value) this.settings[key] = previous;
          this.flashNotice(error.message);
        }
      }
    },
    async wipeCache() {
      const cachedSize = this.formatBytes(this.stats.cache_bytes || 0);
      if (
        !window.confirm(
          `Wipe all cached messages and media from this device (${cachedSize})?`,
        )
      )
        return;
      try {
        await this.api("/api/cache/wipe", { method: "POST", body: "{}" });
        this.flashNotice("Cached data was cleared.");
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async changeNumber(action, number = this.newNumber) {
      try {
        await this.api("/api/auth/numbers", {
          method: "PUT",
          body: JSON.stringify({ action, number }),
        });
        this.newNumber = "";
        await this.loadNumbers();
        this.flashNotice("Authorised numbers updated.");
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async revokeSessions() {
      try {
        await this.api("/api/auth/sessions", { method: "DELETE", body: "{}" });
        await this.loadSessions();
        this.flashNotice("Other sessions were signed out.");
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async reconnect() {
      try {
        await this.api("/api/account/reconnect", {
          method: "POST",
          body: "{}",
        });
        this.flashNotice("Reconnect requested.");
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async logoutAccount() {
      if (
        !window.confirm("Unlink the WhatsApp account from this installation?")
      )
        return;
      try {
        await this.api("/api/account/logout", { method: "POST", body: "{}" });
        window.location.href = "/";
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    async logout() {
      try {
        await this.api("/api/logout", { method: "POST", body: "{}" });
        window.location.href = "/";
      } catch (error) {
        this.flashNotice(error.message);
      }
    },
    formatTime(value) {
      return value ? new Date(value).toLocaleString() : "";
    },
    formatBytes(value) {
      const bytes = Number(value || 0);
      if (bytes < 1024) return `${bytes} B`;
      const units = ["KB", "MB", "GB", "TB"];
      let size = bytes / 1024;
      let unit = 0;
      while (size >= 1024 && unit < units.length - 1) {
        size /= 1024;
        unit += 1;
      }
      return `${size.toFixed(1)} ${units[unit]}`;
    },
    toggleTheme() {
      this.theme = this.theme === "dark" ? "light" : "dark";
      document.documentElement.dataset.theme = this.theme;
      try {
        localStorage.setItem("wagopher-theme", this.theme);
      } catch (_) {}
    },
  }));
});
