package plugins

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"rsc.io/qr"

	"github.com/0xProgress/wagopher/internal/plugin"
)

const (
	maxStickerInputBytes = 25 * 1024 * 1024
	maxStickerOutBytes   = 950 * 1024
	defaultStickerName   = "We love 0xProgress"
	fullBleedFilter      = "scale=512:512:force_original_aspect_ratio=increase,crop=512:512"
)

func init() {
	plugin.Register(&getppPlugin{})
	plugin.Register(&savePlugin{})
	plugin.Register(&stickerPlugin{})
	plugin.Register(&toImgPlugin{})
}

// --- Shared media & message helpers ---

func resolveTargetJID(c *plugin.CommandContext) types.JID {
	if c == nil || c.Event == nil {
		return types.JID{}
	}

	if ext := c.Event.Message.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		ctxInfo := ext.GetContextInfo()
		if mentioned := ctxInfo.GetMentionedJID(); len(mentioned) > 0 {
			if jid, err := types.ParseJID(mentioned[0]); err == nil && !jid.IsEmpty() {
				return jid.ToNonAD()
			}
		}
		if part := ctxInfo.GetParticipant(); part != "" {
			if jid, err := types.ParseJID(part); err == nil && !jid.IsEmpty() {
				return jid.ToNonAD()
			}
		}
	}

	if len(c.Args) > 0 {
		raw := strings.TrimSpace(c.Args[0])
		if strings.Contains(raw, "@") {
			if jid, err := types.ParseJID(raw); err == nil && !jid.IsEmpty() {
				return jid.ToNonAD()
			}
		}
		var digits strings.Builder
		for _, r := range raw {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			}
		}
		if digits.Len() >= 7 {
			return types.NewJID(digits.String(), types.DefaultUserServer)
		}
	}

	return c.Event.Info.Chat.ToNonAD()
}

func downloadHTTPBytes(ctx context.Context, rawURL string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

var ytdlpBinPath string

func selfChatJID(client *whatsmeow.Client, fallback types.JID) types.JID {
	if client != nil && client.Store != nil {
		if client.Store.ID != nil && !client.Store.ID.IsEmpty() {
			return client.Store.ID.ToNonAD()
		}
		if !client.Store.LID.IsEmpty() {
			return client.Store.LID.ToNonAD()
		}
	}
	if !fallback.IsEmpty() {
		return fallback.ToNonAD()
	}
	return types.JID{}
}

func sendPlainText(ctx context.Context, client *whatsmeow.Client, dest types.JID, text string) error {
	if client == nil || dest.IsEmpty() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msg := &waE2E.Message{
		Conversation: new(text),
	}
	_, err := client.SendMessage(ctx, dest, msg)
	return err
}

func extractQuotedMessage(m *waE2E.Message) (*waE2E.Message, *waE2E.ContextInfo) {
	if m == nil {
		return nil, nil
	}
	if ext := m.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		return ext.GetContextInfo().GetQuotedMessage(), ext.GetContextInfo()
	}
	return nil, nil
}

func unwrapContainerMessage(m *waE2E.Message) *waE2E.Message {
	if m == nil {
		return nil
	}
	if inner := unwrapViewOnce(m); inner != nil {
		return inner
	}
	if eph := m.GetEphemeralMessage(); eph != nil && eph.GetMessage() != nil {
		return eph.GetMessage()
	}
	return m
}

func mergeHeaderCaption(header, caption string) string {
	c := strings.TrimSpace(caption)
	if c == "" {
		return header
	}
	return fmt.Sprintf("%s\n> %s", header, c)
}

func orDefault(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}

func stickerTempBase() string {
	if st := getStore(); st != nil {
		if dir := strings.TrimSpace(st.MediaDir()); dir != "" {
			return dir
		}
	}
	if dir := strings.TrimSpace(os.Getenv("WAGOPHER_MEDIA_DIR")); dir != "" {
		return dir
	}
	return os.TempDir()
}

func sendUploadedImage(c *plugin.CommandContext, dest types.JID, data []byte, mimeType, caption string, quoteSource bool) error {
	if c == nil || c.Client == nil {
		return nil
	}
	ctx := c.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	up, err := c.Client.Upload(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return fmt.Errorf("upload image: %w", err)
	}

	imgMsg := &waE2E.ImageMessage{
		Caption:       new(caption),
		Mimetype:      new(mimeType),
		URL:           new(up.URL),
		DirectPath:    new(up.DirectPath),
		MediaKey:      up.MediaKey,
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    new(uint64(len(data))),
	}

	if quoteSource && c.Event != nil {
		sender := c.Event.Info.Sender.ToNonAD().String()
		imgMsg.ContextInfo = &waE2E.ContextInfo{
			StanzaID:      new(c.Event.Info.ID),
			Participant:   new(sender),
			QuotedMessage: c.Event.Message,
		}
	}

	_, err = c.Client.SendMessage(ctx, dest, &waE2E.Message{ImageMessage: imgMsg})
	return err
}

// --- getpp ---

type getppPlugin struct{}

func (p *getppPlugin) Name() string                   { return "getpp" }
func (p *getppPlugin) Description() string            { return "Fetch profile picture" }
func (p *getppPlugin) Category() string               { return "utilities" }
func (p *getppPlugin) Usage() string                  { return "getpp [reply|@user|phone]" }
func (p *getppPlugin) DefaultEnabled() bool           { return true }
func (p *getppPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }
func (p *getppPlugin) Schema() []plugin.SettingField  { return nil }

func (p *getppPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	target := resolveTargetJID(c)
	if target.IsEmpty() {
		return replyText(c, "Could not determine target user or group.")
	}

	picInfo, err := c.Client.GetProfilePictureInfo(c.Ctx, target, &whatsmeow.GetProfilePictureParams{
		Preview:     false,
		ExistingID:  "",
		IsCommunity: false,
	})
	if err != nil || picInfo == nil || picInfo.URL == "" {
		return replyText(c, fmt.Sprintf("No public profile picture found for `%s`.", target.User))
	}

	imgBytes, err := downloadHTTPBytes(c.Ctx, picInfo.URL)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to download profile picture: %v", err))
	}

	caption := fmt.Sprintf("*Profile Picture*\n• Target: `%s`", target.ToNonAD().String())
	if err := sendUploadedImage(c, c.Event.Info.Chat, imgBytes, "image/jpeg", caption, true); err != nil {
		return replyText(c, fmt.Sprintf("Failed to send image: %v", err))
	}
	return nil
}

// --- save ---

type savePlugin struct{}

func (p *savePlugin) Name() string                   { return "save" }
func (p *savePlugin) Description() string            { return "Save a replied status to self-chat" }
func (p *savePlugin) Category() string               { return "utilities" }
func (p *savePlugin) Usage() string                  { return "save (reply to a status)" }
func (p *savePlugin) DefaultEnabled() bool           { return true }
func (p *savePlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }
func (p *savePlugin) Schema() []plugin.SettingField  { return nil }

func (p *savePlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}
	if !c.Event.Info.IsFromMe {
		return replyText(c, "Only the account owner can save statuses.")
	}

	quoted, ctxInfo := extractQuotedMessage(c.Event.Message)
	if quoted == nil {
		return replyText(c, fmt.Sprintf("Reply to a status update with `%ssave` to forward it to your self-chat.", effectivePrefix(c)))
	}

	dest := selfChatJID(c.Client, c.Event.Info.Chat)
	author := "Status"
	if ctxInfo != nil && ctxInfo.GetParticipant() != "" {
		if jid, err := types.ParseJID(ctxInfo.GetParticipant()); err == nil {
			author = "+" + jid.User
		}
	}

	if err := forwardMediaOrText(c, dest, quoted, fmt.Sprintf("*Saved Status* · `%s`", author)); err != nil {
		return replyText(c, fmt.Sprintf("Failed to save status: %v", err))
	}

	if c.Event.Info.Chat.ToNonAD() != dest {
		return replyText(c, "Saved to your self-chat.")
	}
	return nil
}

func forwardMediaOrText(c *plugin.CommandContext, dest types.JID, src *waE2E.Message, header string) error {
	if src == nil {
		return fmt.Errorf("empty quoted message")
	}

	if vo := src.GetViewOnceMessage(); vo != nil && vo.GetMessage() != nil {
		src = vo.GetMessage()
	}
	if vo2 := src.GetViewOnceMessageV2(); vo2 != nil && vo2.GetMessage() != nil {
		src = vo2.GetMessage()
	}
	if vo2Ext := src.GetViewOnceMessageV2Extension(); vo2Ext != nil && vo2Ext.GetMessage() != nil {
		src = vo2Ext.GetMessage()
	}
	if eph := src.GetEphemeralMessage(); eph != nil && eph.GetMessage() != nil {
		src = eph.GetMessage()
	}

	switch {
	case src.GetImageMessage() != nil:
		img := src.GetImageMessage()
		data, err := c.Client.Download(c.Ctx, img)
		if err != nil {
			return err
		}
		caption := mergeHeaderCaption(header, img.GetCaption())
		return sendUploadedImage(c, dest, data, orDefault(img.GetMimetype(), "image/jpeg"), caption, false)

	case src.GetVideoMessage() != nil:
		vid := src.GetVideoMessage()
		data, err := c.Client.Download(c.Ctx, vid)
		if err != nil {
			return err
		}
		up, err := c.Client.Upload(c.Ctx, data, whatsmeow.MediaVideo)
		if err != nil {
			return err
		}
		caption := mergeHeaderCaption(header, vid.GetCaption())
		_, err = c.Client.SendMessage(c.Ctx, dest, &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{
				Caption:       new(caption),
				Mimetype:      new(orDefault(vid.GetMimetype(), "video/mp4")),
				GifPlayback:   new(vid.GetGifPlayback()),
				URL:           new(up.URL),
				DirectPath:    new(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    new(uint64(len(data))),
			},
		})
		return err

	case src.GetAudioMessage() != nil:
		aud := src.GetAudioMessage()
		data, err := c.Client.Download(c.Ctx, aud)
		if err != nil {
			return err
		}
		up, err := c.Client.Upload(c.Ctx, data, whatsmeow.MediaAudio)
		if err != nil {
			return err
		}
		_ = sendPlainText(c.Ctx, c.Client, dest, header)
		_, err = c.Client.SendMessage(c.Ctx, dest, &waE2E.Message{
			AudioMessage: &waE2E.AudioMessage{
				Mimetype:      new(orDefault(aud.GetMimetype(), "audio/ogg; codecs=opus")),
				PTT:           new(aud.GetPTT()),
				Seconds:       new(aud.GetSeconds()),
				URL:           new(up.URL),
				DirectPath:    new(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    new(uint64(len(data))),
			},
		})
		return err

	default:
		body := strings.TrimSpace(src.GetConversation())
		if body == "" && src.GetExtendedTextMessage() != nil {
			body = strings.TrimSpace(src.GetExtendedTextMessage().GetText())
		}
		if body == "" {
			return fmt.Errorf("unsupported message type")
		}
		return sendPlainText(c.Ctx, c.Client, dest, fmt.Sprintf("%s\n> %s", header, body))
	}
}

// --- sticker ---

type stickerPlugin struct{}

func (p *stickerPlugin) Name() string                   { return "sticker" }
func (p *stickerPlugin) Description() string            { return "Make a sticker from image, video, GIF, or URL" }
func (p *stickerPlugin) Category() string               { return "utilities" }
func (p *stickerPlugin) Usage() string                  { return "sticker [url] [--sound]" }
func (p *stickerPlugin) DefaultEnabled() bool           { return true }
func (p *stickerPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *stickerPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "author",
			Label:       "Sticker name / pack",
			Type:        "text",
			Default:     defaultStickerName,
			Description: "Sticker title and pack name embedded into the WebP metadata.",
		},
		{
			Key:         "max_seconds",
			Label:       "Max animated duration (seconds)",
			Type:        "number",
			Default:     6,
			Description: "Maximum clip length in seconds for animated GIF/video stickers.",
		},
	}
}

func (p *stickerPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return replyText(c, "`ffmpeg` is required for `/sticker` but was not found on PATH.")
	}

	withSound := false
	var targetURL string
	for _, arg := range c.Args {
		trimmed := strings.TrimSpace(arg)
		switch strings.ToLower(trimmed) {
		case "--sound", "-s", "--audio":
			withSound = true
		default:
			if targetURL == "" && (strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://")) {
				targetURL = trimmed
			}
		}
	}

	stickerTitle := defaultStickerName
	if v, ok := c.Settings["author"].(string); ok && strings.TrimSpace(v) != "" {
		stickerTitle = strings.TrimSpace(v)
	}

	maxSec := settingInt(c.Settings, "max_seconds", 6, 1, 10)

	tmpDir, err := os.MkdirTemp(stickerTempBase(), "sticker-*")
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to create temp dir: %v", err))
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	inputPath, isAnimated, err := loadStickerSource(c, targetURL, tmpDir)
	if err != nil {
		return replyText(c, fmt.Sprintf("Sticker source error: %v", err))
	}

	webpPath := filepath.Join(tmpDir, "out.webp")
	finalAnimated, err := convertMediaToWebP(c.Ctx, inputPath, webpPath, isAnimated, maxSec)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to convert to sticker: %v", err))
	}

	webpBytes, err := os.ReadFile(webpPath)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to read sticker file: %v", err))
	}

	webpBytes = embedWebPExifName(webpBytes, stickerTitle)
	if len(webpBytes) > maxStickerOutBytes {
		return replyText(c, "Generated sticker exceeded WhatsApp's size limit; try a shorter or smaller clip.")
	}

	up, err := c.Client.Upload(c.Ctx, webpBytes, whatsmeow.MediaImage)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to upload sticker: %v", err))
	}

	sender := c.Event.Info.Sender.ToNonAD().String()
	stickerMsg := &waE2E.StickerMessage{
		Mimetype:      new("image/webp"),
		IsAnimated:    new(finalAnimated),
		Width:         new(uint32(512)),
		Height:        new(uint32(512)),
		URL:           new(up.URL),
		DirectPath:    new(up.DirectPath),
		MediaKey:      up.MediaKey,
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    new(uint64(len(webpBytes))),
		ContextInfo: &waE2E.ContextInfo{
			StanzaID:      new(c.Event.Info.ID),
			Participant:   new(sender),
			QuotedMessage: c.Event.Message,
		},
	}

	if _, err := c.Client.SendMessage(c.Ctx, c.Event.Info.Chat, &waE2E.Message{
		StickerMessage: stickerMsg,
	}); err != nil {
		return err
	}

	if withSound {
		oggPath := filepath.Join(tmpDir, "sound.ogg")
		audCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		if err := extractAudioTrack(audCtx, inputPath, oggPath, maxSec); err == nil {
			if oggBytes, readErr := os.ReadFile(oggPath); readErr == nil && len(oggBytes) > 0 {
				if audUp, audErr := c.Client.Upload(audCtx, oggBytes, whatsmeow.MediaAudio); audErr == nil {
					_, _ = c.Client.SendMessage(audCtx, c.Event.Info.Chat, &waE2E.Message{
						AudioMessage: &waE2E.AudioMessage{
							Mimetype:      new("audio/ogg; codecs=opus"),
							PTT:           new(false),
							URL:           new(audUp.URL),
							DirectPath:    new(audUp.DirectPath),
							MediaKey:      audUp.MediaKey,
							FileEncSHA256: audUp.FileEncSHA256,
							FileSHA256:    audUp.FileSHA256,
							FileLength:    new(uint64(len(oggBytes))),
						},
					})
				}
			}
		} else {
			_ = replyText(c, "No audio track found in that media to send with `--sound`.")
		}
	}

	return nil
}

func embedWebPExifName(webp []byte, title string) []byte {
	if len(webp) < 12 || string(webp[0:4]) != "RIFF" || string(webp[8:12]) != "WEBP" || strings.TrimSpace(title) == "" {
		return webp
	}

	descBytes := append([]byte(title), 0)
	tiff := make([]byte, 26+len(descBytes))
	copy(tiff[0:2], "II")
	binary.LittleEndian.PutUint16(tiff[2:4], 42)
	binary.LittleEndian.PutUint32(tiff[4:8], 8)

	binary.LittleEndian.PutUint16(tiff[8:10], 1)
	binary.LittleEndian.PutUint16(tiff[10:12], 0x010E)
	binary.LittleEndian.PutUint16(tiff[12:14], 2)
	binary.LittleEndian.PutUint32(tiff[14:18], uint32(len(descBytes)))
	binary.LittleEndian.PutUint32(tiff[18:22], 26)
	copy(tiff[26:], descBytes)

	exifPayload := append([]byte("Exif\x00\x00"), tiff...)
	var chunk []byte
	chunk = append(chunk, "EXIF"...)
	var sizeBuf [4]byte
	binary.LittleEndian.PutUint32(sizeBuf[:], uint32(len(exifPayload)))
	chunk = append(chunk, sizeBuf[:]...)
	chunk = append(chunk, exifPayload...)
	if len(exifPayload)%2 == 1 {
		chunk = append(chunk, 0x00)
	}

	out := make([]byte, len(webp)+len(chunk))
	copy(out, webp)
	copy(out[len(webp):], chunk)

	if len(out) >= 30 && string(out[12:16]) == "VP8X" {
		out[20] |= 0x08
	}

	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out
}

func loadStickerSource(c *plugin.CommandContext, rawURL, tmpDir string) (string, bool, error) {
	if rawURL != "" {
		parsed, err := url.ParseRequestURI(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return "", false, fmt.Errorf("invalid URL")
		}

		host := strings.ToLower(parsed.Hostname())
		if strings.Contains(host, "x.com") || strings.Contains(host, "twitter.com") {
			if ytdlpBin := findYTDLPBinary(); ytdlpBin != "" {
				outTpl := filepath.Join(tmpDir, "x_media.%(ext)s")
				cmd := exec.CommandContext(c.Ctx, ytdlpBin,
					"--no-playlist",
					"-f", "mp4/best[ext=mp4]/best",
					"-o", outTpl,
					rawURL,
				)
				if err := cmd.Run(); err == nil {
					if matches, _ := filepath.Glob(filepath.Join(tmpDir, "x_media.*")); len(matches) > 0 {
						ext := strings.ToLower(filepath.Ext(matches[0]))
						anim := ext == ".mp4" || ext == ".webm" || ext == ".gif" || ext == ".mov"
						return matches[0], anim, nil
					}
				}
			}
		}

		data, contentType, err := downloadURLBounded(c.Ctx, rawURL, maxStickerInputBytes)
		if err != nil {
			return "", false, err
		}

		ext, anim := guessMediaExt(parsed.Path, contentType)
		inPath := filepath.Join(tmpDir, "source"+ext)
		if err := os.WriteFile(inPath, data, 0o600); err != nil {
			return "", false, err
		}
		return inPath, anim, nil
	}

	candidates := []*waE2E.Message{}
	if quoted, _ := extractQuotedMessage(c.Event.Message); quoted != nil {
		candidates = append(candidates, unwrapContainerMessage(quoted))
	}
	candidates = append(candidates, unwrapContainerMessage(c.Event.Message))

	for _, m := range candidates {
		if m == nil {
			continue
		}
		if img := m.GetImageMessage(); img != nil {
			data, err := c.Client.Download(c.Ctx, img)
			if err != nil {
				return "", false, err
			}
			inPath := filepath.Join(tmpDir, "input.jpg")
			if err := os.WriteFile(inPath, data, 0o600); err != nil {
				return "", false, err
			}
			return inPath, false, nil
		}
		if vid := m.GetVideoMessage(); vid != nil {
			data, err := c.Client.Download(c.Ctx, vid)
			if err != nil {
				return "", false, err
			}
			ext := ".mp4"
			if vid.GetGifPlayback() {
				ext = ".gif"
			}
			inPath := filepath.Join(tmpDir, "input"+ext)
			if err := os.WriteFile(inPath, data, 0o600); err != nil {
				return "", false, err
			}
			return inPath, true, nil
		}
		if stk := m.GetStickerMessage(); stk != nil {
			data, err := c.Client.Download(c.Ctx, stk)
			if err != nil {
				return "", false, err
			}
			inPath := filepath.Join(tmpDir, "input.webp")
			if err := os.WriteFile(inPath, data, 0o600); err != nil {
				return "", false, err
			}
			return inPath, stk.GetIsAnimated(), nil
		}
	}

	return "", false, fmt.Errorf("reply to an image/video/sticker or pass a media URL")
}

func findYTDLPBinary() string {
	if ytdlpBinPath != "" {
		if info, err := os.Stat(ytdlpBinPath); err == nil && !info.IsDir() {
			return ytdlpBinPath
		}
	}
	localBin := filepath.Join(stickerTempBase(), "bin", "yt-dlp")
	if info, err := os.Stat(localBin); err == nil && !info.IsDir() {
		return localBin
	}
	if p, err := exec.LookPath("yt-dlp"); err == nil {
		return p
	}
	return ""
}

func downloadURLBounded(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; WagopherBot/0.1)")

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("downloaded file exceeds %d MB limit", maxBytes/(1024*1024))
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func guessMediaExt(urlPath, contentType string) (string, bool) {
	ct := strings.ToLower(contentType)
	lowerPath := strings.ToLower(urlPath)

	switch {
	case strings.Contains(ct, "gif") || strings.HasSuffix(lowerPath, ".gif"):
		return ".gif", true
	case strings.Contains(ct, "video/mp4") || strings.HasSuffix(lowerPath, ".mp4"):
		return ".mp4", true
	case strings.Contains(ct, "video/webm") || strings.HasSuffix(lowerPath, ".webm"):
		return ".webm", true
	case strings.Contains(ct, "webp") || strings.HasSuffix(lowerPath, ".webp"):
		return ".webp", false
	case strings.Contains(ct, "png") || strings.HasSuffix(lowerPath, ".png"):
		return ".png", false
	default:
		return ".jpg", false
	}
}

func convertMediaToWebP(ctx context.Context, inputPath, outputPath string, animated bool, maxSec int) (bool, error) {
	if animated {
		args := []string{
			"-y",
			"-t", fmt.Sprintf("%d", maxSec),
			"-i", inputPath,
			"-vf", fullBleedFilter + ",fps=12",
			"-c:v", "libwebp",
			"-loop", "0",
			"-preset", "default",
			"-an",
			"-vsync", "0",
			"-q:v", "60",
			outputPath,
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", args...)
		if out, err := cmd.CombinedOutput(); err == nil {
			return true, nil
		} else {
			staticArgs := []string{
				"-y",
				"-ss", "0.5",
				"-i", inputPath,
				"-vframes", "1",
				"-vf", fullBleedFilter,
				"-c:v", "libwebp",
				"-q:v", "75",
				outputPath,
			}
			if _, sErr := exec.CommandContext(ctx, "ffmpeg", staticArgs...).CombinedOutput(); sErr == nil {
				return false, nil
			}
			return false, fmt.Errorf("%v (%s)", err, strings.TrimSpace(truncateText(string(out), 160)))
		}
	}

	args := []string{
		"-y",
		"-i", inputPath,
		"-vf", fullBleedFilter,
		"-c:v", "libwebp",
		"-q:v", "75",
		outputPath,
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("%v (%s)", err, strings.TrimSpace(truncateText(string(out), 160)))
	}
	return false, nil
}

func extractAudioTrack(ctx context.Context, inputPath, outputPath string, maxSec int) error {
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y",
		"-t", fmt.Sprintf("%d", maxSec),
		"-i", inputPath,
		"-vn",
		"-c:a", "libopus",
		"-b:a", "64k",
		outputPath,
	)
	return cmd.Run()
}

// --- toimg ---

type toImgPlugin struct{}

func (p *toImgPlugin) Name() string                   { return "toimg" }
func (p *toImgPlugin) Description() string            { return "Convert sticker to image" }
func (p *toImgPlugin) Category() string               { return "utilities" }
func (p *toImgPlugin) Usage() string                  { return "toimg (reply to a sticker)" }
func (p *toImgPlugin) DefaultEnabled() bool           { return true }
func (p *toImgPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }
func (p *toImgPlugin) Schema() []plugin.SettingField  { return nil }

func (p *toImgPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	var sticker *waE2E.StickerMessage
	if quoted, _ := extractQuotedMessage(c.Event.Message); quoted != nil {
		sticker = unwrapContainerMessage(quoted).GetStickerMessage()
	}
	if sticker == nil {
		sticker = unwrapContainerMessage(c.Event.Message).GetStickerMessage()
	}
	if sticker == nil {
		return replyText(c, fmt.Sprintf("Reply to a sticker with `%stoimg`.", effectivePrefix(c)))
	}

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return replyText(c, "`ffmpeg` is required for `/toimg` but was not found on PATH.")
	}

	rawBytes, err := c.Client.Download(c.Ctx, sticker)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to download sticker: %v", err))
	}

	tmpDir, err := os.MkdirTemp(stickerTempBase(), "toimg-*")
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to create temp dir: %v", err))
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	inPath := filepath.Join(tmpDir, "sticker.webp")
	outPath := filepath.Join(tmpDir, "image.png")

	if err := os.WriteFile(inPath, rawBytes, 0o600); err != nil {
		return replyText(c, fmt.Sprintf("Failed to write temp sticker: %v", err))
	}

	cmd := exec.CommandContext(c.Ctx, "ffmpeg", "-y", "-i", inPath, "-frames:v", "1", "-update", "1", outPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return replyText(c, fmt.Sprintf("Failed to convert sticker: %v (%s)", err, strings.TrimSpace(truncateText(string(out), 160))))
	}

	pngBytes, err := os.ReadFile(outPath)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to read converted image: %v", err))
	}

	if err := sendUploadedImage(c, c.Event.Info.Chat, pngBytes, "image/png", "*Sticker → Image*", true); err != nil {
		return replyText(c, fmt.Sprintf("Failed to send image: %v", err))
	}
	return nil
}

// Keep unused QR/image helper imports cleanly satisfied if shared across package plugins.
var (
	_ = qr.M
	_ = image.NewRGBA
	_ = color.RGBA{}
	_ = png.Encode
	_ = bytes.Buffer{}
)
