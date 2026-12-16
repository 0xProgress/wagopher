package plugins

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lrstanley/go-ytdlp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/0xProgress/wagopher/internal/plugin"
	"github.com/0xProgress/wagopher/internal/store"
)

const (
	maxAwayCooldownEntries = 2048
	voCacheTTL             = 24 * time.Hour
	maxVOCacheEntries      = 512
)

type cachedViewOnce struct {
	ChatJID   types.JID
	SenderJID types.JID
	MessageID string
	Timestamp time.Time
	CachedAt  time.Time
	MediaType string
	MediaPath string
	Caption   string
	Inner     *waE2E.Message
}

var (
	awayCooldownMu sync.Mutex
	awayLastSent   = make(map[string]time.Time)

	voCacheMu sync.RWMutex
	voCache   = make(map[string]cachedViewOnce)

	ytdlpEnsureMu  sync.Mutex
	ytdlpInstalled bool
)

func init() {
	plugin.Register(&awayPlugin{})
	plugin.Register(&clearPlugin{})
	plugin.Register(&dlPlugin{})
	plugin.Register(&ghostPlugin{})
	plugin.Register(&statusPlugin{})
	plugin.Register(&antiViewOncePlugin{})
	plugin.Register(&antiDeletePlugin{})
	plugin.Register(&antiEditPlugin{})
	plugin.Register(&settingsPlugin{})
	plugin.Register(&passwdPlugin{})
}

// --- Shared helpers for this file ---

func defaultAllScope() plugin.ChatScope {
	return plugin.ChatScope{Mode: "all", Targets: nil, AllowCmds: true}
}

func defaultPrivateScope() plugin.ChatScope {
	return plugin.ChatScope{Mode: "private", Targets: nil, AllowCmds: true}
}

func resolveNonADWithLID(ctx context.Context, client *whatsmeow.Client, jid types.JID) types.JID {
	nonAD := jid.ToNonAD()
	if nonAD.Server == types.HiddenUserServer && client != nil && client.Store != nil && client.Store.LIDs != nil {
		if pn, err := client.Store.LIDs.GetPNForLID(ctx, nonAD); err == nil && !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return nonAD
}

func pruneAwayCooldownsLocked(now time.Time, maxAge time.Duration) {
	for k, ts := range awayLastSent {
		if now.Sub(ts) >= maxAge {
			delete(awayLastSent, k)
		}
	}
	if len(awayLastSent) <= maxAwayCooldownEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, ts := range awayLastSent {
		if oldestKey == "" || ts.Before(oldestTime) {
			oldestKey = k
			oldestTime = ts
		}
	}
	if oldestKey != "" {
		delete(awayLastSent, oldestKey)
	}
}

func pruneVOCacheLocked(now time.Time) {
	for k, item := range voCache {
		refTime := item.CachedAt
		if refTime.IsZero() {
			refTime = item.Timestamp
		}
		if !refTime.IsZero() && now.Sub(refTime) > voCacheTTL {
			delete(voCache, k)
		}
	}
	for len(voCache) > maxVOCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, item := range voCache {
			refTime := item.CachedAt
			if refTime.IsZero() {
				refTime = item.Timestamp
			}
			if oldestKey == "" || refTime.Before(oldestTime) {
				oldestKey = k
				oldestTime = refTime
			}
		}
		if oldestKey == "" {
			break
		}
		delete(voCache, oldestKey)
	}
}

// --- 1. Away ---

type awayPlugin struct{}

func (p *awayPlugin) Name() string                   { return "away" }
func (p *awayPlugin) Description() string            { return "Configure auto-replies" }
func (p *awayPlugin) Category() string               { return "utilities" }
func (p *awayPlugin) Usage() string                  { return "away [on|off|<message>]" }
func (p *awayPlugin) DefaultEnabled() bool           { return false }
func (p *awayPlugin) DefaultScope() plugin.ChatScope { return defaultPrivateScope() }

func (p *awayPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "message",
			Label:       "Away message",
			Type:        "text",
			Default:     "I'm currently away and will reply as soon as I'm back.",
			Description: "Auto-reply text sent to incoming private messages while away mode is active.",
		},
		{
			Key:         "cooldown_minutes",
			Label:       "Per-contact cooldown (minutes)",
			Type:        "number",
			Default:     30,
			Description: "Minimum minutes between auto-replies to the same contact.",
		},
	}
}

func (p *awayPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can configure away mode.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load away config: %v", err))
	}

	currentMsg, _ := cfg["message"].(string)
	if strings.TrimSpace(currentMsg) == "" {
		currentMsg = "I'm currently away and will reply as soon as I'm back."
	}

	prefix := effectivePrefix(c)
	if len(c.Args) == 0 {
		state := "OFF"
		if enabled {
			state = "ON"
		}
		return replyText(c, fmt.Sprintf(
			"*Away Mode: %s*\n> %s\n\n_Toggle:_ `%saway on` / `%saway off`\n_Set message:_ `%saway <text>`",
			state, currentMsg, prefix, prefix, prefix,
		))
	}

	first := strings.ToLower(strings.TrimSpace(c.Args[0]))
	switch first {
	case "off", "disable":
		if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), false, scope, cfg); err != nil {
			return replyText(c, fmt.Sprintf("Failed to disable away mode: %v", err))
		}
		return replyText(c, "*Away Mode: OFF*")

	case "on", "enable":
		if len(c.Args) > 1 {
			currentMsg = strings.TrimSpace(strings.Join(c.Args[1:], " "))
			cfg["message"] = currentMsg
		}
		if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), true, scope, cfg); err != nil {
			return replyText(c, fmt.Sprintf("Failed to enable away mode: %v", err))
		}
		return replyText(c, fmt.Sprintf("*Away Mode: ON*\n> %s", currentMsg))

	default:
		currentMsg = strings.TrimSpace(strings.Join(c.Args, " "))
		cfg["message"] = currentMsg
		if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), true, scope, cfg); err != nil {
			return replyText(c, fmt.Sprintf("Failed to update away message: %v", err))
		}
		return replyText(c, fmt.Sprintf("*Away Mode: ON*\n> %s", currentMsg))
	}
}

func handleAwayEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	msg, ok := evt.(*events.Message)
	if !ok || msg == nil || msg.Message == nil || msg.Info.IsFromMe || client == nil {
		return
	}
	if msg.Info.Chat.String() == types.StatusBroadcastJID.String() || extractMessageText(msg) == "" {
		return
	}

	enabled, scope, cfg := isPluginActive(ctx, accountJID, "away")
	if !enabled {
		return
	}

	chatJID := resolveNonADWithLID(ctx, client, msg.Info.Chat)
	senderJID := resolveNonADWithLID(ctx, client, msg.Info.Sender)
	if !plugin.AllowsChat(scope, plugin.ModePassive, chatJID.String(), senderJID.String(), msg.Info.IsGroup) {
		return
	}

	cooldownMin := settingInt(cfg, "cooldown_minutes", 30, 1, 1440)
	coolDuration := time.Duration(cooldownMin) * time.Minute
	coolKey := normalizeAccountKey(accountJID) + "|" + senderJID.String()
	now := time.Now()

	awayCooldownMu.Lock()
	pruneAwayCooldownsLocked(now, coolDuration*2)
	if last, ok := awayLastSent[coolKey]; ok && now.Sub(last) < coolDuration {
		awayCooldownMu.Unlock()
		return
	}
	awayLastSent[coolKey] = now
	awayCooldownMu.Unlock()

	replyBody, _ := cfg["message"].(string)
	if strings.TrimSpace(replyBody) == "" {
		replyBody = "I'm currently away and will reply as soon as I'm back."
	}

	chatRaw := msg.Info.Chat
	senderRawStr := msg.Info.Sender.String()
	msgID := msg.Info.ID
	rawMsg := msg.Message

	go func() {
		sendCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = sendQuotedText(sendCtx, client, chatRaw, senderRawStr, msgID, rawMsg, fmt.Sprintf("*Auto-Reply*\n> %s", replyBody))
	}()
}

// --- 2. Clear ---

type clearPlugin struct{}

func (p *clearPlugin) Name() string { return "clear" }
func (p *clearPlugin) Description() string {
	return "Delete chat thread via app state (--delete-media)"
}
func (p *clearPlugin) Category() string               { return "utilities" }
func (p *clearPlugin) Usage() string                  { return "clear [--delete-media]" }
func (p *clearPlugin) DefaultEnabled() bool           { return true }
func (p *clearPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }

func (p *clearPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "delete_media",
			Label:       "Delete media files",
			Type:        "bool",
			Default:     false,
			Description: "Also delete media files when sending the app-state chat deletion patch.",
		},
		{
			Key:         "owner_only_guard",
			Label:       "Restrict to account owner",
			Type:        "bool",
			Default:     true,
			Description: "Require the command to come from the linked account itself.",
		},
	}
}

func (p *clearPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	ownerGuard := true
	if v, ok := c.Settings["owner_only_guard"].(bool); ok {
		ownerGuard = v
	}
	if ownerGuard && !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can run this command.")
	}

	deleteMedia := false
	if v, ok := c.Settings["delete_media"].(bool); ok {
		deleteMedia = v
	}
	for _, arg := range c.Args {
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "--delete-media", "--media":
			deleteMedia = true
		}
	}

	chatJID := resolveNonADWithLID(c.Ctx, c.Client, c.Event.Info.Chat)
	lastKey := &waCommon.MessageKey{
		RemoteJID: new(chatJID.String()),
		FromMe:    new(c.Event.Info.IsFromMe),
		ID:        new(c.Event.Info.ID),
	}
	if c.Event.Info.IsGroup && !c.Event.Info.IsFromMe {
		lastKey.Participant = new(resolveNonADWithLID(c.Ctx, c.Client, c.Event.Info.Sender).String())
	}

	patch := appstate.BuildDeleteChat(chatJID, c.Event.Info.Timestamp, lastKey, deleteMedia)
	if err := c.Client.SendAppState(c.Ctx, patch); err != nil {
		return replyText(c, fmt.Sprintf("AppState error: %v", err))
	}
	return nil
}

// --- 3. Download (dl) ---

type dlPlugin struct{}

func (p *dlPlugin) Name() string                   { return "dl" }
func (p *dlPlugin) Description() string            { return "Download public video or audio from URLs" }
func (p *dlPlugin) Category() string               { return "utilities" }
func (p *dlPlugin) Usage() string                  { return "dl [audio|mp3] <url>" }
func (p *dlPlugin) DefaultEnabled() bool           { return true }
func (p *dlPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }

func (p *dlPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "max_mb",
			Label:       "Max download size (MB)",
			Type:        "number",
			Default:     50,
			Description: "Maximum file size in megabytes before rejecting upload.",
		},
		{
			Key:         "auto_install",
			Label:       "Auto-install yt-dlp if missing",
			Type:        "bool",
			Default:     true,
			Description: "Automatically download and cache yt-dlp when not found on the system.",
		},
	}
}

func (p *dlPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	prefix := effectivePrefix(c)
	audioOnly, rawURL := parseDLArgs(c.Args)
	if rawURL == "" {
		return replyText(c, fmt.Sprintf(
			"Usage: `%s%s`\nExamples:\n• `%sdl https://...`\n• `%sdl audio https://...`",
			prefix, p.Usage(), prefix, prefix,
		))
	}

	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return replyText(c, "Enter a valid `http://` or `https://` URL.")
	}

	maxMB := settingInt(c.Settings, "max_mb", 50, 1, 200)
	maxBytes := int64(maxMB) * 1024 * 1024

	autoInstall := true
	if v, ok := c.Settings["auto_install"].(bool); ok {
		autoInstall = v
	}

	binPath, err := ensureYTDLP(c.Ctx, autoInstall)
	if err != nil {
		return replyText(c, fmt.Sprintf("`yt-dlp` unavailable: %v", err))
	}

	tmpDir, err := os.MkdirTemp(stickerTempBase(), "dl-*")
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to create temp dir: %v", err))
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outTemplate := filepath.Join(tmpDir, "media.%(ext)s")
	dlCtx, cancel := context.WithTimeout(c.Ctx, 2*time.Minute)
	defer cancel()

	cmd := ytdlp.New().
		SetExecutable(binPath).
		NoPlaylist().
		Output(outTemplate).
		MaxFileSize(fmt.Sprintf("%dM", maxMB))

	if audioOnly {
		cmd = cmd.Format("bestaudio/best")
		if _, ffErr := exec.LookPath("ffmpeg"); ffErr == nil {
			cmd = cmd.ExtractAudio().AudioFormat("mp3")
		}
	} else {
		cmd = cmd.FormatSort("res,ext:mp4:m4a").MergeOutputFormat("mp4")
	}

	if _, runErr := cmd.Run(dlCtx, rawURL); runErr != nil {
		return replyText(c, fmt.Sprintf("Download failed: %v", runErr))
	}

	matches, err := filepath.Glob(filepath.Join(tmpDir, "media.*"))
	if err != nil || len(matches) == 0 {
		return replyText(c, "No media file was produced for that URL.")
	}

	filePath := matches[0]
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return replyText(c, "Downloaded file is empty or unreadable.")
	}
	if info.Size() > maxBytes {
		return replyText(c, fmt.Sprintf("File is %.1f MB, which exceeds the %d MB limit.", float64(info.Size())/(1024*1024), maxMB))
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to read downloaded file: %v", err))
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	sender := c.Event.Info.Sender.ToNonAD().String()
	ctxInfo := &waE2E.ContextInfo{
		StanzaID:      new(c.Event.Info.ID),
		Participant:   new(sender),
		QuotedMessage: c.Event.Message,
	}

	if audioOnly || ext == ".mp3" || ext == ".m4a" || ext == ".ogg" || ext == ".opus" || ext == ".wav" {
		up, upErr := c.Client.Upload(dlCtx, data, whatsmeow.MediaAudio)
		if upErr != nil {
			return replyText(c, fmt.Sprintf("Failed to upload audio: %v", upErr))
		}
		mime := audioMimeFromExt(ext)
		_, err = c.Client.SendMessage(dlCtx, c.Event.Info.Chat, &waE2E.Message{
			AudioMessage: &waE2E.AudioMessage{
				Mimetype:      new(mime),
				PTT:           new(false),
				URL:           new(up.URL),
				DirectPath:    new(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    new(uint64(len(data))),
				ContextInfo:   ctxInfo,
			},
		})
		return err
	}

	up, upErr := c.Client.Upload(dlCtx, data, whatsmeow.MediaVideo)
	if upErr != nil {
		return replyText(c, fmt.Sprintf("Failed to upload video: %v", upErr))
	}

	mime := "video/mp4"
	if ext == ".webm" {
		mime = "video/webm"
	}
	caption := fmt.Sprintf("*Downloaded* (`%.1f MB`)", float64(len(data))/(1024*1024))

	_, err = c.Client.SendMessage(dlCtx, c.Event.Info.Chat, &waE2E.Message{
		VideoMessage: &waE2E.VideoMessage{
			Caption:       new(caption),
			Mimetype:      new(mime),
			URL:           new(up.URL),
			DirectPath:    new(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    new(uint64(len(data))),
			ContextInfo:   ctxInfo,
		},
	})
	return err
}

func parseDLArgs(args []string) (bool, string) {
	audioOnly := false
	var targetURL string
	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		switch strings.ToLower(trimmed) {
		case "audio", "mp3", "--audio", "-a":
			audioOnly = true
		default:
			if targetURL == "" && (strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://")) {
				targetURL = trimmed
			}
		}
	}
	return audioOnly, targetURL
}

func ensureYTDLP(ctx context.Context, autoInstall bool) (string, error) {
	ytdlpEnsureMu.Lock()
	defer ytdlpEnsureMu.Unlock()

	if ytdlpInstalled && ytdlpBinPath != "" {
		if info, err := os.Stat(ytdlpBinPath); err == nil && !info.IsDir() {
			return ytdlpBinPath, nil
		}
		ytdlpInstalled = false
	}

	if sysPath, err := exec.LookPath("yt-dlp"); err == nil {
		ytdlpInstalled = true
		ytdlpBinPath = sysPath
		return sysPath, nil
	}

	if !autoInstall {
		return "", fmt.Errorf("not found on PATH and auto_install is disabled")
	}

	installCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	res, err := ytdlp.Install(installCtx, &ytdlp.InstallOptions{})
	if err != nil {
		return "", fmt.Errorf("install yt-dlp: %w", err)
	}
	if res == nil || strings.TrimSpace(res.Executable) == "" {
		return "", fmt.Errorf("yt-dlp install returned empty executable path")
	}

	ytdlpInstalled = true
	ytdlpBinPath = res.Executable
	return res.Executable, nil
}

func audioMimeFromExt(ext string) string {
	switch ext {
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".ogg", ".opus":
		return "audio/ogg; codecs=opus"
	case ".wav":
		return "audio/wav"
	default:
		return "audio/mpeg"
	}
}

// --- 4. Ghost & Status ---

type ghostPlugin struct{}

func (p *ghostPlugin) Name() string                   { return "ghost" }
func (p *ghostPlugin) Description() string            { return "Toggle read receipts" }
func (p *ghostPlugin) Category() string               { return "privacy" }
func (p *ghostPlugin) Usage() string                  { return "ghost [on|off]" }
func (p *ghostPlugin) DefaultEnabled() bool           { return false }
func (p *ghostPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }

func (p *ghostPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "send_unavailable",
			Label:       "Appear offline (unavailable presence)",
			Type:        "bool",
			Default:     true,
			Description: "Send unavailable presence when ghost mode is turned on.",
		},
	}
}

func (p *ghostPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can toggle ghost mode.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load ghost config: %v", err))
	}

	next := !enabled
	if len(c.Args) > 0 {
		if parsed, ok := parseBoolArg(c.Args[0]); ok {
			next = parsed
		} else {
			return replyText(c, fmt.Sprintf("Usage: `%s%s`", effectivePrefix(c), p.Usage()))
		}
	}

	if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), next, scope, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save ghost setting: %v", err))
	}

	if acct, err := st.GetAccount(c.Ctx, c.AccountJID); err == nil {
		acct.AutoRead = !next
		_ = st.SaveAccount(c.Ctx, acct)
	}

	sendUnavailable := true
	if v, ok := cfg["send_unavailable"].(bool); ok {
		sendUnavailable = v
	}

	if next && c.Client != nil {
		if sendUnavailable {
			_ = c.Client.SendPresence(c.Ctx, types.PresenceUnavailable)
		}
		return replyText(c, "*Ghost Mode: ON*\n> Blue ticks & auto-read disabled.")
	}

	return replyText(c, "*Ghost Mode: OFF*\n> Normal read receipts restored.")
}

func handleAutoReadEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	msg, ok := evt.(*events.Message)
	if !ok || msg == nil || msg.Info.IsFromMe || client == nil {
		return
	}
	if msg.Info.Chat.String() == types.StatusBroadcastJID.String() {
		return
	}
	if ghostOn, _, _ := isPluginActive(ctx, accountJID, "ghost"); ghostOn {
		return
	}

	st := getStore()
	if st == nil {
		return
	}
	acct, err := st.GetAccount(ctx, accountJID)
	if err != nil || !acct.AutoRead {
		return
	}

	sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = client.MarkRead(sendCtx, []types.MessageID{msg.Info.ID}, time.Now(), msg.Info.Chat, msg.Info.Sender)
}

type statusPlugin struct{}

func (p *statusPlugin) Name() string                   { return "status" }
func (p *statusPlugin) Description() string            { return "Toggle auto-view statuses" }
func (p *statusPlugin) Category() string               { return "privacy" }
func (p *statusPlugin) Usage() string                  { return "status [on|off]" }
func (p *statusPlugin) DefaultEnabled() bool           { return false }
func (p *statusPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }

func (p *statusPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "delay_seconds",
			Label:       "View delay (seconds)",
			Type:        "number",
			Default:     2,
			Description: "Seconds to wait before marking a new status update as viewed.",
		},
	}
}

func (p *statusPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can toggle status auto-view.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load status config: %v", err))
	}

	next := !enabled
	if len(c.Args) > 0 {
		if parsed, ok := parseBoolArg(c.Args[0]); ok {
			next = parsed
		} else {
			return replyText(c, fmt.Sprintf("Usage: `%s%s`", effectivePrefix(c), p.Usage()))
		}
	}

	if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), next, scope, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save status setting: %v", err))
	}

	if next {
		return replyText(c, "*Auto-View Status: ON*\n> New contact statuses will be viewed automatically.")
	}
	return replyText(c, "*Auto-View Status: OFF*\n> Status updates will remain unviewed.")
}

func handleAutoStatusEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	msg, ok := evt.(*events.Message)
	if !ok || msg == nil || msg.Message == nil || msg.Info.IsFromMe || client == nil {
		return
	}
	if msg.Info.Chat.String() != types.StatusBroadcastJID.String() || msg.Message.GetProtocolMessage() != nil {
		return
	}

	enabled, scope, cfg := isPluginActive(ctx, accountJID, "status")
	if !enabled {
		return
	}

	sender := resolveNonADWithLID(ctx, client, msg.Info.Sender)
	if !plugin.AllowsChat(scope, plugin.ModePassive, msg.Info.Chat.String(), sender.String(), false) {
		return
	}

	delaySec := settingInt(cfg, "delay_seconds", 2, 0, 60)
	msgID := msg.Info.ID
	chatJID := msg.Info.Chat
	senderJID := msg.Info.Sender

	go func() {
		if delaySec > 0 {
			time.Sleep(time.Duration(delaySec) * time.Second)
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = client.MarkRead(sendCtx, []types.MessageID{msgID}, time.Now(), chatJID, senderJID)
	}()
}

// --- 5. Anti-ViewOnce, Anti-Delete, Anti-Edit ---

type antiViewOncePlugin struct{}

func (p *antiViewOncePlugin) Name() string { return "antiviewonce" }
func (p *antiViewOncePlugin) Description() string {
	return "Cache view-once media to disk and forward to self-chat when reacted to or replied"
}
func (p *antiViewOncePlugin) Category() string { return "privacy" }
func (p *antiViewOncePlugin) Usage() string {
	return "antiviewonce [on|off] (or react with any emoji to view-once)"
}
func (p *antiViewOncePlugin) DefaultEnabled() bool           { return true }
func (p *antiViewOncePlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }

func (p *antiViewOncePlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "auto_forward_all",
			Label:       "Auto-forward all view-once without reaction",
			Type:        "bool",
			Default:     false,
			Description: "Automatically forward every incoming view-once media even without reacting.",
		},
	}
}

func (p *antiViewOncePlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can use antiviewonce.")
	}

	acctKey := normalizeAccountKey(c.AccountJID)
	chatKey := resolveNonADWithLID(c.Ctx, c.Client, c.Event.Info.Chat).String()

	if quoted, ctxInfo := extractQuotedMessage(c.Event.Message); quoted != nil || (ctxInfo != nil && ctxInfo.GetStanzaID() != "") {
		var entry cachedViewOnce
		var found bool

		voCacheMu.RLock()
		if ctxInfo != nil && ctxInfo.GetStanzaID() != "" {
			entry, found = voCache[acctKey+"|"+ctxInfo.GetStanzaID()]
		}
		if !found {
			entry, found = voCache[acctKey+"|latest|"+chatKey]
		}
		voCacheMu.RUnlock()

		if found && (entry.MediaPath != "" || unwrapViewOnce(entry.Inner) != nil) {
			dest := selfChatJID(c.Client, c.Event.Info.Chat)
			header := fmt.Sprintf(
				"*ANTI-VIEWONCE*\n• From: *%s*\n• Chat: *%s*",
				formatSenderName(c.Ctx, c.Client, entry.SenderJID),
				formatChatName(c.Ctx, c.Client, c.Event.Info.Chat),
			)
			if err := sendCachedViewOnce(c.Ctx, c.Client, dest, entry, header); err != nil {
				return replyText(c, fmt.Sprintf("Failed to extract view-once: %v", err))
			}
			if c.Event.Info.Chat.ToNonAD() != dest {
				return replyText(c, "View-once media forwarded to your self-chat.")
			}
			return nil
		}

		if inner := unwrapViewOnce(quoted); inner != nil {
			authorJID := resolveNonADWithLID(c.Ctx, c.Client, c.Event.Info.Chat)
			if ctxInfo != nil && ctxInfo.GetParticipant() != "" {
				if parsed, err := types.ParseJID(ctxInfo.GetParticipant()); err == nil && !parsed.IsEmpty() {
					authorJID = resolveNonADWithLID(c.Ctx, c.Client, parsed)
				}
			}
			dest := selfChatJID(c.Client, c.Event.Info.Chat)
			header := fmt.Sprintf(
				"*ANTI-VIEWONCE*\n• From: *%s*\n• Chat: *%s*",
				formatSenderName(c.Ctx, c.Client, authorJID),
				formatChatName(c.Ctx, c.Client, c.Event.Info.Chat),
			)
			if err := forwardMediaOrText(c, dest, inner, header); err != nil {
				return replyText(c, fmt.Sprintf("Failed to extract view-once: %v", err))
			}
			if c.Event.Info.Chat.ToNonAD() != dest {
				return replyText(c, "View-once media forwarded to your self-chat.")
			}
			return nil
		}
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load config: %v", err))
	}

	next := !enabled
	if len(c.Args) > 0 {
		if parsed, ok := parseBoolArg(c.Args[0]); ok {
			next = parsed
		} else {
			return replyText(c, fmt.Sprintf("Usage: `%s%s`", effectivePrefix(c), p.Usage()))
		}
	}

	if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), next, scope, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save setting: %v", err))
	}

	if next {
		return replyText(c, "*Anti-ViewOnce: ON*\n> React to any view-once photo, video, or voice note with any emoji to save it to your self-chat.")
	}
	return replyText(c, "*Anti-ViewOnce: OFF*")
}

func unwrapViewOnce(m *waE2E.Message) *waE2E.Message {
	for depth := 0; depth < 6 && m != nil; depth++ {
		switch {
		case m.GetViewOnceMessage() != nil && m.GetViewOnceMessage().GetMessage() != nil:
			m = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2() != nil && m.GetViewOnceMessageV2().GetMessage() != nil:
			m = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension() != nil && m.GetViewOnceMessageV2Extension().GetMessage() != nil:
			m = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetEphemeralMessage() != nil && m.GetEphemeralMessage().GetMessage() != nil:
			m = m.GetEphemeralMessage().GetMessage()
		default:
			if m.GetImageMessage() != nil || m.GetVideoMessage() != nil || m.GetAudioMessage() != nil || m.GetDocumentMessage() != nil {
				return m
			}
			return nil
		}
	}
	if m != nil && (m.GetImageMessage() != nil || m.GetVideoMessage() != nil || m.GetAudioMessage() != nil || m.GetDocumentMessage() != nil) {
		return m
	}
	return nil
}

func handleAntiViewOnceEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	msg, ok := evt.(*events.Message)
	if !ok || msg == nil || msg.Message == nil || client == nil {
		return
	}

	acctKey := normalizeAccountKey(accountJID)
	chatNonAD := resolveNonADWithLID(ctx, client, msg.Info.Chat)
	senderNonAD := resolveNonADWithLID(ctx, client, msg.Info.Sender)

	if inner := unwrapViewOnce(msg.Message); inner != nil {
		now := time.Now()
		entry := cachedViewOnce{
			ChatJID:   chatNonAD,
			SenderJID: senderNonAD,
			MessageID: msg.Info.ID,
			Timestamp: msg.Info.Timestamp,
			CachedAt:  now,
			Inner:     inner,
		}

		if st := getStore(); st != nil {
			dlCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			switch {
			case inner.GetImageMessage() != nil:
				entry.Caption = strings.TrimSpace(inner.GetImageMessage().GetCaption())
				if data, err := client.Download(dlCtx, inner.GetImageMessage()); err == nil && len(data) > 0 {
					if p, sErr := st.SaveMediaFile(acctKey, "vo_"+msg.Info.ID, ".jpg", data); sErr == nil {
						entry.MediaType = "image"
						entry.MediaPath = p
					}
				}
			case inner.GetVideoMessage() != nil:
				entry.Caption = strings.TrimSpace(inner.GetVideoMessage().GetCaption())
				if data, err := client.Download(dlCtx, inner.GetVideoMessage()); err == nil && len(data) > 0 {
					if p, sErr := st.SaveMediaFile(acctKey, "vo_"+msg.Info.ID, ".mp4", data); sErr == nil {
						entry.MediaType = "video"
						entry.MediaPath = p
					}
				}
			case inner.GetAudioMessage() != nil:
				if data, err := client.Download(dlCtx, inner.GetAudioMessage()); err == nil && len(data) > 0 {
					if p, sErr := st.SaveMediaFile(acctKey, "vo_"+msg.Info.ID, ".ogg", data); sErr == nil {
						entry.MediaType = "audio"
						entry.MediaPath = p
					}
				}
			}
			cancel()
		}

		voCacheMu.Lock()
		pruneVOCacheLocked(now)
		voCache[acctKey+"|"+msg.Info.ID] = entry
		voCache[acctKey+"|latest|"+chatNonAD.String()] = entry
		voCacheMu.Unlock()

		enabled, scope, cfg := isPluginActive(ctx, accountJID, "antiviewonce")
		if enabled {
			if autoAll, _ := cfg["auto_forward_all"].(bool); autoAll && !msg.Info.IsFromMe {
				if plugin.AllowsChat(scope, plugin.ModePassive, chatNonAD.String(), senderNonAD.String(), msg.Info.IsGroup) {
					go deliverViewOnceToSelf(client, entry, "")
				}
			}
		}
		return
	}

	react := msg.Message.GetReactionMessage()
	if react == nil || !msg.Info.IsFromMe || strings.TrimSpace(react.GetText()) == "" {
		return
	}

	enabled, _, _ := isPluginActive(ctx, accountJID, "antiviewonce")
	if !enabled {
		return
	}

	targetID := ""
	if react.GetKey() != nil {
		targetID = strings.TrimSpace(react.GetKey().GetID())
	}
	chatKey := chatNonAD.String()

	voCacheMu.RLock()
	var entry cachedViewOnce
	var found bool
	if targetID != "" {
		entry, found = voCache[acctKey+"|"+targetID]
	}
	if !found {
		entry, found = voCache[acctKey+"|latest|"+chatKey]
	}
	voCacheMu.RUnlock()
	if !found {
		return
	}

	emoji := strings.TrimSpace(react.GetText())
	go deliverViewOnceToSelf(client, entry, emoji)
}

func deliverViewOnceToSelf(client *whatsmeow.Client, entry cachedViewOnce, emoji string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dest := selfChatJID(client, entry.ChatJID)
	if dest.IsEmpty() {
		return
	}

	triggerLine := "• Trigger: `Auto-forward`"
	if emoji != "" {
		triggerLine = fmt.Sprintf("• Trigger: Reacted %s", emoji)
	}

	header := fmt.Sprintf(
		"*ANTI-VIEWONCE*\n• From: *%s*\n• Chat: *%s*\n• Time: `%s`\n%s",
		formatSenderName(ctx, client, entry.SenderJID),
		formatChatName(ctx, client, entry.ChatJID),
		entry.Timestamp.Local().Format("15:04:05"),
		triggerLine,
	)

	_ = sendCachedViewOnce(ctx, client, dest, entry, header)
}

func sendCachedViewOnce(ctx context.Context, client *whatsmeow.Client, dest types.JID, entry cachedViewOnce, header string) error {
	caption := mergeHeaderCaption(header, entry.Caption)

	if entry.MediaPath != "" {
		if data, err := os.ReadFile(entry.MediaPath); err == nil && len(data) > 0 {
			switch entry.MediaType {
			case "image":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaImage); upErr == nil {
					_, err = client.SendMessage(ctx, dest, &waE2E.Message{
						ImageMessage: &waE2E.ImageMessage{
							Caption:       new(caption),
							Mimetype:      new("image/jpeg"),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return err
				}
			case "video":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaVideo); upErr == nil {
					_, err = client.SendMessage(ctx, dest, &waE2E.Message{
						VideoMessage: &waE2E.VideoMessage{
							Caption:       new(caption),
							Mimetype:      new("video/mp4"),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return err
				}
			case "audio":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaAudio); upErr == nil {
					_ = sendPlainText(ctx, client, dest, header)
					_, err = client.SendMessage(ctx, dest, &waE2E.Message{
						AudioMessage: &waE2E.AudioMessage{
							Mimetype:      new("audio/ogg; codecs=opus"),
							PTT:           new(false),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return err
				}
			}
		}
	}

	if entry.Inner != nil {
		fakeCtx := &plugin.CommandContext{
			Ctx:    ctx,
			Client: client,
		}
		return forwardMediaOrText(fakeCtx, dest, entry.Inner, header)
	}

	return fmt.Errorf("cached view-once media is no longer available")
}

type antiDeletePlugin struct{}

func (p *antiDeletePlugin) Name() string                   { return "antidelete" }
func (p *antiDeletePlugin) Description() string            { return "Recover deleted messages and media" }
func (p *antiDeletePlugin) Category() string               { return "privacy" }
func (p *antiDeletePlugin) Usage() string                  { return "antidelete [on|off]" }
func (p *antiDeletePlugin) DefaultEnabled() bool           { return true }
func (p *antiDeletePlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }
func (p *antiDeletePlugin) Schema() []plugin.SettingField  { return nil }

func (p *antiDeletePlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can toggle antidelete.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load config: %v", err))
	}

	next := !enabled
	if len(c.Args) > 0 {
		if parsed, ok := parseBoolArg(c.Args[0]); ok {
			next = parsed
		} else {
			return replyText(c, fmt.Sprintf("Usage: `%s%s`", effectivePrefix(c), p.Usage()))
		}
	}

	if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), next, scope, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save setting: %v", err))
	}

	if next {
		return replyText(c, "*Anti-Delete: ON*\n> Deleted messages will be recovered automatically.")
	}
	return replyText(c, "*Anti-Delete: OFF*")
}

type antiEditPlugin struct{}

func (p *antiEditPlugin) Name() string                   { return "antiedit" }
func (p *antiEditPlugin) Description() string            { return "Log original text when messages are edited" }
func (p *antiEditPlugin) Category() string               { return "privacy" }
func (p *antiEditPlugin) Usage() string                  { return "antiedit [on|off]" }
func (p *antiEditPlugin) DefaultEnabled() bool           { return true }
func (p *antiEditPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }
func (p *antiEditPlugin) Schema() []plugin.SettingField  { return nil }

func (p *antiEditPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can toggle antiedit.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	enabled, scope, cfg, err := st.GetPluginConfig(c.Ctx, c.AccountJID, p)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load config: %v", err))
	}

	next := !enabled
	if len(c.Args) > 0 {
		if parsed, ok := parseBoolArg(c.Args[0]); ok {
			next = parsed
		} else {
			return replyText(c, fmt.Sprintf("Usage: `%s%s`", effectivePrefix(c), p.Usage()))
		}
	}

	if err := st.SavePluginConfig(c.Ctx, c.AccountJID, p.Name(), next, scope, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save setting: %v", err))
	}

	if next {
		return replyText(c, "*Anti-Edit: ON*\n> Edited messages will show their original version.")
	}
	return replyText(c, "*Anti-Edit: OFF*")
}

func handleProtectionEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	msg, ok := evt.(*events.Message)
	if !ok || msg == nil || msg.Message == nil || client == nil {
		return
	}
	if msg.Info.Chat.String() == types.StatusBroadcastJID.String() {
		return
	}

	st := getStore()
	if st == nil {
		return
	}

	delEnabled, delScope, _ := isPluginActive(ctx, accountJID, "antidelete")
	editEnabled, editScope, _ := isPluginActive(ctx, accountJID, "antiedit")
	if !delEnabled && !editEnabled {
		return
	}

	chatJID := resolveNonADWithLID(ctx, client, msg.Info.Chat)
	senderJID := resolveNonADWithLID(ctx, client, msg.Info.Sender)

	if protoMsg := msg.Message.GetProtocolMessage(); protoMsg != nil {
		switch protoMsg.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			if !delEnabled || msg.Info.IsFromMe {
				return
			}
			if !plugin.AllowsChat(delScope, plugin.ModePassive, chatJID.String(), senderJID.String(), msg.Info.IsGroup) {
				return
			}
			targetID := ""
			if protoMsg.GetKey() != nil {
				targetID = strings.TrimSpace(protoMsg.GetKey().GetID())
			}
			if targetID == "" {
				return
			}
			go recoverDeletedMessage(accountJID, client, st, chatJID, senderJID, targetID)

		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			if !editEnabled || msg.Info.IsFromMe {
				return
			}
			if !plugin.AllowsChat(editScope, plugin.ModePassive, chatJID.String(), senderJID.String(), msg.Info.IsGroup) {
				return
			}
			targetID := ""
			if protoMsg.GetKey() != nil {
				targetID = strings.TrimSpace(protoMsg.GetKey().GetID())
			}
			editedInner := protoMsg.GetEditedMessage()
			if targetID == "" || editedInner == nil {
				return
			}
			newText := extractRawMessageText(editedInner)
			if newText == "" {
				return
			}
			go reportEditedMessage(accountJID, client, st, chatJID, senderJID, targetID, newText)
		}
		return
	}

	if msg.Info.IsFromMe || msg.Info.ID == "" {
		return
	}
	go cacheIncomingMessage(accountJID, client, st, chatJID, senderJID, msg)
}

func cacheIncomingMessage(accountJID string, client *whatsmeow.Client, st *store.Store, chatJID, senderJID types.JID, msg *events.Message) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	acct, err := st.GetAccount(ctx, accountJID)
	if err != nil {
		return
	}

	textBody := extractRawMessageText(msg.Message)
	var mediaType, mediaPath string
	if acct.CacheMedia {
		switch {
		case msg.Message.GetImageMessage() != nil:
			if data, dlErr := client.Download(ctx, msg.Message.GetImageMessage()); dlErr == nil && len(data) > 0 {
				if savedPath, saveErr := st.SaveMediaFile(accountJID, msg.Info.ID, ".jpg", data); saveErr == nil {
					mediaType = "image"
					mediaPath = savedPath
				}
			}
		case msg.Message.GetVideoMessage() != nil:
			if data, dlErr := client.Download(ctx, msg.Message.GetVideoMessage()); dlErr == nil && len(data) > 0 && len(data) <= 25*1024*1024 {
				if savedPath, saveErr := st.SaveMediaFile(accountJID, msg.Info.ID, ".mp4", data); saveErr == nil {
					mediaType = "video"
					mediaPath = savedPath
				}
			}
		case msg.Message.GetAudioMessage() != nil:
			if data, dlErr := client.Download(ctx, msg.Message.GetAudioMessage()); dlErr == nil && len(data) > 0 {
				if savedPath, saveErr := st.SaveMediaFile(accountJID, msg.Info.ID, ".ogg", data); saveErr == nil {
					mediaType = "audio"
					mediaPath = savedPath
				}
			}
		}
	}

	if textBody == "" && mediaPath == "" {
		return
	}

	_ = st.SaveCachedMessage(ctx, store.CachedMessage{
		AccountJID: accountJID,
		ChatJID:    chatJID.String(),
		MessageID:  msg.Info.ID,
		SenderJID:  senderJID.String(),
		TextBody:   textBody,
		MediaType:  mediaType,
		MediaPath:  mediaPath,
		CreatedAt:  msg.Info.Timestamp.Unix(),
	})
}

func recoverDeletedMessage(accountJID string, client *whatsmeow.Client, st *store.Store, chatJID, senderJID types.JID, targetID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cached, found, err := st.GetCachedMessage(ctx, accountJID, chatJID.String(), targetID)
	if err != nil || !found {
		return
	}

	dest := chatJID
	if acct, err := st.GetAccount(ctx, accountJID); err == nil && acct.SendToSelf {
		dest = selfChatJID(client, chatJID)
	}

	senderLabel := formatSenderName(ctx, client, senderJID)
	chatLabel := formatChatName(ctx, client, chatJID)

	var b strings.Builder
	fmt.Fprintf(&b, "*ANTI-DELETE*\n")
	fmt.Fprintf(&b, "• Sender: *%s*\n", senderLabel)
	fmt.Fprintf(&b, "• Chat: *%s*\n", chatLabel)
	fmt.Fprintf(&b, "• Sent: `%s`", time.Unix(cached.CreatedAt, 0).Local().Format("15:04:05"))
	if strings.TrimSpace(cached.TextBody) != "" {
		fmt.Fprintf(&b, "\n\n> %s", cached.TextBody)
	}

	card := b.String()

	if cached.MediaPath != "" {
		if data, readErr := os.ReadFile(cached.MediaPath); readErr == nil && len(data) > 0 {
			switch cached.MediaType {
			case "image":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaImage); upErr == nil {
					_, _ = client.SendMessage(ctx, dest, &waE2E.Message{
						ImageMessage: &waE2E.ImageMessage{
							Caption:       new(card),
							Mimetype:      new("image/jpeg"),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return
				}
			case "video":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaVideo); upErr == nil {
					_, _ = client.SendMessage(ctx, dest, &waE2E.Message{
						VideoMessage: &waE2E.VideoMessage{
							Caption:       new(card),
							Mimetype:      new("video/mp4"),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return
				}
			case "audio":
				if up, upErr := client.Upload(ctx, data, whatsmeow.MediaAudio); upErr == nil {
					_ = sendPlainText(ctx, client, dest, card)
					_, _ = client.SendMessage(ctx, dest, &waE2E.Message{
						AudioMessage: &waE2E.AudioMessage{
							Mimetype:      new("audio/ogg; codecs=opus"),
							URL:           new(up.URL),
							DirectPath:    new(up.DirectPath),
							MediaKey:      up.MediaKey,
							FileEncSHA256: up.FileEncSHA256,
							FileSHA256:    up.FileSHA256,
							FileLength:    new(uint64(len(data))),
						},
					})
					return
				}
			}
		}
	}

	_ = sendPlainText(ctx, client, dest, card)
}

func reportEditedMessage(accountJID string, client *whatsmeow.Client, st *store.Store, chatJID, senderJID types.JID, targetID, newText string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cached, found, err := st.GetCachedMessage(ctx, accountJID, chatJID.String(), targetID)
	if err != nil || !found || strings.TrimSpace(cached.TextBody) == "" {
		return
	}
	if strings.TrimSpace(cached.TextBody) == strings.TrimSpace(newText) {
		return
	}

	dest := chatJID
	if acct, err := st.GetAccount(ctx, accountJID); err == nil && acct.SendToSelf {
		dest = selfChatJID(client, chatJID)
	}

	senderLabel := formatSenderName(ctx, client, senderJID)
	chatLabel := formatChatName(ctx, client, chatJID)

	var b strings.Builder
	fmt.Fprintf(&b, "*ANTI-EDIT*\n")
	fmt.Fprintf(&b, "• Sender: *%s*\n", senderLabel)
	fmt.Fprintf(&b, "• Chat: *%s*\n\n", chatLabel)
	fmt.Fprintf(&b, "*Before*\n> %s\n\n", cached.TextBody)
	fmt.Fprintf(&b, "*After*\n> %s", newText)

	_ = sendPlainText(ctx, client, dest, b.String())

	cached.TextBody = newText
	_ = st.SaveCachedMessage(ctx, cached)
}

func extractRawMessageText(m *waE2E.Message) string {
	if m == nil {
		return ""
	}
	switch {
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetCaption()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetCaption()
	default:
		return ""
	}
}

func formatSenderName(ctx context.Context, client *whatsmeow.Client, jid types.JID) string {
	nonAD := jid.ToNonAD()
	if nonAD.IsEmpty() {
		return "Unknown"
	}

	resolved := resolveNonADWithLID(ctx, client, nonAD)
	if client != nil && client.Store != nil && client.Store.Contacts != nil {
		for _, candidateJID := range []types.JID{resolved, nonAD} {
			if contact, err := client.Store.Contacts.GetContact(ctx, candidateJID); err == nil {
				for _, name := range []string{contact.FullName, contact.FirstName, contact.PushName, contact.BusinessName} {
					if strings.TrimSpace(name) != "" {
						return strings.TrimSpace(name)
					}
				}
			}
		}
	}

	if resolved.Server == types.DefaultUserServer && resolved.User != "" {
		return "+" + resolved.User
	}
	return resolved.User
}

func formatChatName(ctx context.Context, client *whatsmeow.Client, chatJID types.JID) string {
	nonAD := chatJID.ToNonAD()
	if nonAD.IsEmpty() {
		return "Chat"
	}
	if nonAD.Server == types.GroupServer && client != nil {
		if info, err := client.GetGroupInfo(ctx, nonAD); err == nil && info != nil && strings.TrimSpace(info.Name) != "" {
			return strings.TrimSpace(info.Name)
		}
		return "Group"
	}
	return formatSenderName(ctx, client, nonAD)
}

func normalizeAccountKey(accountJID string) string {
	if jid, err := types.ParseJID(accountJID); err == nil && !jid.IsEmpty() {
		return jid.ToNonAD().String()
	}
	return strings.TrimSpace(accountJID)
}

// --- 6. Settings & Passwd ---

type settingsPlugin struct{}

func (p *settingsPlugin) Name() string                   { return "settings" }
func (p *settingsPlugin) Description() string            { return "View or update settings" }
func (p *settingsPlugin) Category() string               { return "general" }
func (p *settingsPlugin) Usage() string                  { return "settings [key] [value]" }
func (p *settingsPlugin) DefaultEnabled() bool           { return true }
func (p *settingsPlugin) DefaultScope() plugin.ChatScope { return defaultAllScope() }
func (p *settingsPlugin) Schema() []plugin.SettingField  { return nil }

func (p *settingsPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can view or change settings.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	cfg, err := st.GetAccount(c.Ctx, c.AccountJID)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to load settings: %v", err))
	}

	prefix := effectivePrefix(c)
	if len(c.Args) == 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "*ACCOUNT SETTINGS*\n")
		fmt.Fprintf(&b, "> Synced with Web Dashboard\n\n")
		fmt.Fprintf(&b, "• `name`: `%s`\n", cfg.BotName)
		fmt.Fprintf(&b, "• `prefix`: `%s`\n", cfg.Prefix)
		fmt.Fprintf(&b, "• `owner_only`: `%v`\n", cfg.OwnerOnly)
		fmt.Fprintf(&b, "• `auto_read`: `%v`\n", cfg.AutoRead)
		fmt.Fprintf(&b, "• `react_on_cmd`: `%v`\n", cfg.ReactOnCmd)
		fmt.Fprintf(&b, "• `send_to_self`: `%v`\n", cfg.SendToSelf)
		fmt.Fprintf(&b, "• `cache_media`: `%v`\n", cfg.CacheMedia)
		fmt.Fprintf(&b, "• `cache_ttl`: `%dh`\n\n", cfg.CacheTTLHours)
		fmt.Fprintf(&b, "_Update:_ `%ssettings <key> <value>`\n", prefix)
		fmt.Fprintf(&b, "_Password:_ `%spasswd <new_password>`", prefix)
		return replyText(c, b.String())
	}

	key := strings.ToLower(strings.TrimSpace(c.Args[0]))
	if len(c.Args) < 2 {
		return replyText(c, fmt.Sprintf("Provide a value for `%s`.\nExample: `%ssettings prefix .`", key, prefix))
	}
	rawVal := strings.TrimSpace(strings.Join(c.Args[1:], " "))

	switch key {
	case "name", "bot_name":
		cfg.BotName = rawVal
	case "prefix":
		if len(rawVal) > 5 {
			return replyText(c, "Prefix must be 5 characters or fewer.")
		}
		cfg.Prefix = rawVal
	case "owner_only", "owner":
		b, ok := parseBoolArg(rawVal)
		if !ok {
			return replyText(c, "Use `on`/`off` or `true`/`false` for `owner_only`.")
		}
		cfg.OwnerOnly = b
	case "auto_read", "autoread":
		b, ok := parseBoolArg(rawVal)
		if !ok {
			return replyText(c, "Use `on`/`off` or `true`/`false` for `auto_read`.")
		}
		cfg.AutoRead = b
	case "react_on_cmd", "react":
		b, ok := parseBoolArg(rawVal)
		if !ok {
			return replyText(c, "Use `on`/`off` or `true`/`false` for `react_on_cmd`.")
		}
		cfg.ReactOnCmd = b
	case "send_to_self", "self":
		b, ok := parseBoolArg(rawVal)
		if !ok {
			return replyText(c, "Use `on`/`off` or `true`/`false` for `send_to_self`.")
		}
		cfg.SendToSelf = b
	case "cache_media":
		b, ok := parseBoolArg(rawVal)
		if !ok {
			return replyText(c, "Use `on`/`off` or `true`/`false` for `cache_media`.")
		}
		cfg.CacheMedia = b
	case "cache_ttl", "cache_ttl_hours":
		var hrs int
		if _, err := fmt.Sscanf(rawVal, "%d", &hrs); err != nil || hrs < 1 || hrs > 720 {
			return replyText(c, "Provide hours between `1` and `720`.")
		}
		cfg.CacheTTLHours = hrs
	default:
		return replyText(c, fmt.Sprintf("Unknown setting `%s`. Run `%ssettings` to see available keys.", key, prefix))
	}

	if err := st.SaveAccount(c.Ctx, cfg); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save setting: %v", err))
	}

	return replyText(c, fmt.Sprintf("Updated *%s* → `%s`", key, rawVal))
}

type passwdPlugin struct{}

func (p *passwdPlugin) Name() string                   { return "passwd" }
func (p *passwdPlugin) Description() string            { return "Set or update your Web Dashboard login password" }
func (p *passwdPlugin) Category() string               { return "general" }
func (p *passwdPlugin) Usage() string                  { return "passwd <new_password>" }
func (p *passwdPlugin) DefaultEnabled() bool           { return true }
func (p *passwdPlugin) DefaultScope() plugin.ChatScope { return defaultPrivateScope() }
func (p *passwdPlugin) Schema() []plugin.SettingField  { return nil }

func (p *passwdPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can change the Web UI password.")
	}
	if c.Event.Info.IsGroup {
		return replyText(c, "Run this command in your private chat so your password is not exposed in a group.")
	}

	st := getStore()
	if st == nil {
		return replyText(c, "Store is not initialized.")
	}

	newPass := strings.TrimSpace(strings.Join(c.Args, " "))
	if len(newPass) < 6 {
		return replyText(c, fmt.Sprintf("Password must be at least 6 characters.\nUsage: `%s%s`", effectivePrefix(c), p.Usage()))
	}

	phoneDigits := digitsOnlyFromJID(c.AccountJID)
	if err := st.SetAccountPassword(c.Ctx, phoneDigits, c.AccountJID, newPass); err != nil {
		return replyText(c, fmt.Sprintf("Failed to update password: %v", err))
	}

	if c.Client != nil {
		revoke := c.Client.BuildRevoke(c.Event.Info.Chat, c.Event.Info.Sender.ToNonAD(), c.Event.Info.ID)
		_, _ = c.Client.SendMessage(c.Ctx, c.Event.Info.Chat, revoke)
	}

	selfJID := selfChatJID(c.Client, c.Event.Info.Chat)
	return sendPlainText(c.Ctx, c.Client, selfJID, fmt.Sprintf("*Web Dashboard Password Updated*\n• Account: `+%s`\n• Status: Active (saved to SQLite)", phoneDigits))
}

func parseBoolArg(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes", "enable", "enabled":
		return true, true
	case "0", "false", "off", "no", "disable", "disabled":
		return false, true
	default:
		return false, false
	}
}

func digitsOnlyFromJID(jid string) string {
	user, _, _ := strings.Cut(jid, "@")
	var b strings.Builder
	for _, r := range user {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
