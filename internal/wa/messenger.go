// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// SendText sends a plain-text message to one WhatsApp chat.
func (m *Manager) SendText(ctx context.Context, chat types.JID, text string) error {
	message := &waE2E.Message{Conversation: proto.String(text)}
	if _, err := m.client.SendMessage(ctx, chat, message); err != nil {
		return fmt.Errorf("send WhatsApp text: %w", err)
	}
	return nil
}

// SendImage uploads a small image and sends it without exposing a filesystem path.
func (m *Manager) SendImage(ctx context.Context, chat types.JID, data []byte, mimetype, caption string) error {
	const maxImageBytes = 5 << 20
	if chat.IsEmpty() || len(data) == 0 || len(data) > maxImageBytes ||
		(mimetype != "image/png" && mimetype != "image/jpeg" && mimetype != "image/webp") {
		return fmt.Errorf("image data or destination is invalid")
	}
	tmpDir := filepath.Join(m.dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return fmt.Errorf("create image temp directory: %w", err)
	}
	tmpInfo, err := os.Lstat(tmpDir)
	if err != nil || tmpInfo.Mode()&os.ModeSymlink != 0 || !tmpInfo.IsDir() {
		return fmt.Errorf("image temp directory is invalid")
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return fmt.Errorf("secure image temp directory: %w", err)
	}
	source, err := os.CreateTemp(tmpDir, "image-*")
	if err != nil {
		return fmt.Errorf("create image temp file: %w", err)
	}
	defer func() {
		_ = source.Close()
		_ = os.Remove(source.Name())
	}()
	if _, err := source.Write(data); err != nil {
		return fmt.Errorf("write image temp file: %w", err)
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind image temp file: %w", err)
	}
	return m.sendImageFile(ctx, chat, source, mimetype, caption)
}

func (m *Manager) sendImageFile(ctx context.Context, chat types.JID, source io.ReadWriteSeeker, mimetype, caption string) error {
	tmpDir := filepath.Join(m.dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return fmt.Errorf("create image upload temp directory: %w", err)
	}
	tmpInfo, err := os.Lstat(tmpDir)
	if err != nil || tmpInfo.Mode()&os.ModeSymlink != 0 || !tmpInfo.IsDir() {
		return fmt.Errorf("image upload temp directory is invalid")
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return fmt.Errorf("secure image upload temp directory: %w", err)
	}
	upload, err := os.CreateTemp(tmpDir, "image-upload-*")
	if err != nil {
		return fmt.Errorf("create image upload temp file: %w", err)
	}
	defer func() {
		_ = upload.Close()
		_ = os.Remove(upload.Name())
	}()
	response, err := m.client.UploadReader(ctx, source, upload, whatsmeow.MediaImage)
	if err != nil {
		return fmt.Errorf("upload image: %w", err)
	}
	message := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
		FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
		FileLength: &response.FileLength, Mimetype: &mimetype,
	}}
	if caption != "" {
		message.ImageMessage.Caption = &caption
	}
	if _, err := m.client.SendMessage(ctx, chat, message); err != nil {
		return fmt.Errorf("send image: %w", err)
	}
	return nil
}

// SendProfilePicture retrieves and sends one contact or chat picture with a strict size cap.
func (m *Manager) SendProfilePicture(ctx context.Context, chat, target types.JID) (bool, error) {
	const maxProfilePictureBytes = 5 << 20
	if chat.IsEmpty() || target.IsEmpty() {
		return false, fmt.Errorf("profile-picture destination is invalid")
	}
	info, err := m.client.GetProfilePictureInfo(ctx, target, nil)
	if err != nil {
		return false, fmt.Errorf("get profile-picture URL: %w", err)
	}
	if info == nil || info.URL == "" {
		return false, nil
	}
	pictureURL, err := url.Parse(info.URL)
	if err != nil || !isWhatsAppPictureURL(pictureURL) {
		return false, fmt.Errorf("profile-picture URL is invalid")
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(request *http.Request, _ []*http.Request) error {
			if !isWhatsAppPictureURL(request.URL) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, pictureURL.String(), nil)
	if err != nil {
		return false, fmt.Errorf("create profile-picture request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return false, fmt.Errorf("download profile picture: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized {
		return false, nil
	}
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("profile-picture download returned status %d", response.StatusCode)
	}
	if response.ContentLength > maxProfilePictureBytes {
		return false, fmt.Errorf("profile picture exceeds size limit")
	}
	mimetype := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if mimetype != "image/jpeg" && mimetype != "image/png" && mimetype != "image/webp" {
		return false, fmt.Errorf("profile picture has an unsupported media type")
	}
	tmpDir := filepath.Join(m.dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return false, fmt.Errorf("create profile-picture temp directory: %w", err)
	}
	tmpInfo, err := os.Lstat(tmpDir)
	if err != nil || tmpInfo.Mode()&os.ModeSymlink != 0 || !tmpInfo.IsDir() {
		return false, fmt.Errorf("profile-picture temp directory is invalid")
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return false, fmt.Errorf("secure profile-picture temp directory: %w", err)
	}
	source, err := os.CreateTemp(tmpDir, "profile-picture-*")
	if err != nil {
		return false, fmt.Errorf("create profile-picture temp file: %w", err)
	}
	defer func() {
		_ = source.Close()
		_ = os.Remove(source.Name())
	}()
	written, err := io.Copy(source, io.LimitReader(response.Body, maxProfilePictureBytes+1))
	if err != nil {
		return false, fmt.Errorf("write profile-picture temp file: %w", err)
	}
	if written == 0 || written > maxProfilePictureBytes {
		return false, fmt.Errorf("profile picture is empty or too large")
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return false, fmt.Errorf("rewind profile-picture temp file: %w", err)
	}
	if err := m.sendImageFile(ctx, chat, source, mimetype, ""); err != nil {
		return false, err
	}
	return true, nil
}

// SendStickerFile uploads a generated sticker file kept inside the private temp directory.
func (m *Manager) SendStickerFile(ctx context.Context, chat types.JID, path string, animated bool) error {
	const maxStickerBytes = 2 << 20
	source, response, err := m.uploadGeneratedImage(ctx, chat, path, maxStickerBytes)
	if err != nil {
		return err
	}
	defer source.Close()
	mimetype := "image/webp"
	height, width := uint32(512), uint32(512)
	message := &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
		URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
		FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
		FileLength: &response.FileLength, Mimetype: &mimetype, Height: &height, Width: &width,
		IsAnimated: &animated,
	}}
	if _, err := m.client.SendMessage(ctx, chat, message); err != nil {
		return fmt.Errorf("send sticker: %w", err)
	}
	return nil
}

// SendImageFile uploads a generated PNG image kept inside the private temp directory.
func (m *Manager) SendImageFile(ctx context.Context, chat types.JID, path string) error {
	const maxImageBytes = 5 << 20
	source, response, err := m.uploadGeneratedImage(ctx, chat, path, maxImageBytes)
	if err != nil {
		return err
	}
	defer source.Close()
	mimetype := "image/png"
	message := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
		FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
		FileLength: &response.FileLength, Mimetype: &mimetype,
	}}
	if _, err := m.client.SendMessage(ctx, chat, message); err != nil {
		return fmt.Errorf("send converted image: %w", err)
	}
	return nil
}

// SendMediaFile uploads one generated, bounded media file and sends it using its MIME type.
func (m *Manager) SendMediaFile(ctx context.Context, chat types.JID, path, mimetype, filename string) error {
	const maxFileBytes = 50 << 20
	mediaMIME, _, err := mime.ParseMediaType(mimetype)
	if err != nil || chat.IsEmpty() || filename == "" || len(filename) > 128 || strings.ContainsAny(filename, "\r\n\x00") {
		return fmt.Errorf("media file or destination is invalid")
	}
	var mediaType whatsmeow.MediaType
	switch strings.SplitN(mediaMIME, "/", 2)[0] {
	case "image":
		mediaType = whatsmeow.MediaImage
	case "video":
		mediaType = whatsmeow.MediaVideo
	case "audio":
		mediaType = whatsmeow.MediaAudio
	case "application":
		mediaType = whatsmeow.MediaDocument
	default:
		return fmt.Errorf("unsupported outgoing media type")
	}
	tmpDir, err := filepath.Abs(filepath.Join(m.dataDir, "tmp"))
	if err != nil {
		return fmt.Errorf("resolve media temp directory: %w", err)
	}
	dirInfo, err := os.Lstat(tmpDir)
	if err != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("media temp directory is invalid")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve media path: %w", err)
	}
	relative, err := filepath.Rel(tmpDir, absolute)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("media path is outside the temp directory")
	}
	info, err := os.Lstat(absolute)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() ||
		info.Size() <= 0 || info.Size() > maxFileBytes {
		return fmt.Errorf("media file is invalid or too large")
	}
	source, err := os.Open(absolute)
	if err != nil {
		return fmt.Errorf("open media file: %w", err)
	}
	defer source.Close()
	upload, err := os.CreateTemp(tmpDir, "media-upload-*")
	if err != nil {
		return fmt.Errorf("create media upload temp file: %w", err)
	}
	defer func() {
		_ = upload.Close()
		_ = os.Remove(upload.Name())
	}()
	response, err := m.client.UploadReader(ctx, source, upload, mediaType)
	if err != nil {
		return fmt.Errorf("upload media file: %w", err)
	}
	filename = filepath.Base(filename)
	var outgoing *waE2E.Message
	switch mediaType {
	case whatsmeow.MediaImage:
		outgoing = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &mediaMIME,
		}}
	case whatsmeow.MediaVideo:
		outgoing = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &mediaMIME,
			StreamingSidecar: response.StreamingSidecar,
		}}
	case whatsmeow.MediaAudio:
		ptt := false
		outgoing = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &mediaMIME, PTT: &ptt,
			StreamingSidecar: response.StreamingSidecar,
		}}
	case whatsmeow.MediaDocument:
		outgoing = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &mediaMIME,
			FileName: &filename, Title: &filename,
		}}
	}
	if _, err := m.client.SendMessage(ctx, chat, outgoing); err != nil {
		return fmt.Errorf("send media file: %w", err)
	}
	return nil
}

func (m *Manager) uploadGeneratedImage(ctx context.Context, chat types.JID, path string, maxBytes int64) (*os.File, *whatsmeow.UploadResponse, error) {
	if chat.IsEmpty() || path == "" {
		return nil, nil, fmt.Errorf("generated image or destination is invalid")
	}
	tmpDir, err := filepath.Abs(filepath.Join(m.dataDir, "tmp"))
	if err != nil {
		return nil, nil, fmt.Errorf("resolve generated image directory: %w", err)
	}
	dirInfo, err := os.Lstat(tmpDir)
	if err != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return nil, nil, fmt.Errorf("generated image directory is invalid")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve generated image path: %w", err)
	}
	relative, err := filepath.Rel(tmpDir, absolute)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, nil, fmt.Errorf("generated image path is outside the temp directory")
	}
	info, err := os.Lstat(absolute)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() ||
		info.Size() <= 0 || info.Size() > maxBytes {
		return nil, nil, fmt.Errorf("generated image is invalid or too large")
	}
	source, err := os.Open(absolute)
	if err != nil {
		return nil, nil, fmt.Errorf("open generated image: %w", err)
	}
	upload, err := os.CreateTemp(tmpDir, "generated-upload-*")
	if err != nil {
		_ = source.Close()
		return nil, nil, fmt.Errorf("create generated image upload file: %w", err)
	}
	defer func() {
		_ = upload.Close()
		_ = os.Remove(upload.Name())
	}()
	response, err := m.client.UploadReader(ctx, source, upload, whatsmeow.MediaImage)
	if err != nil {
		_ = source.Close()
		return nil, nil, fmt.Errorf("upload generated image: %w", err)
	}
	return source, &response, nil
}

func isWhatsAppPictureURL(value *url.URL) bool {
	if value == nil || value.Scheme != "https" || value.User != nil {
		return false
	}
	host := strings.ToLower(value.Hostname())
	if host != "whatsapp.net" && !strings.HasSuffix(host, ".whatsapp.net") {
		return false
	}
	return value.Port() == "" || value.Port() == "443"
}

// DownloadToFile streams WhatsApp media into a caller-provided file.
func (m *Manager) DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	if err := m.client.DownloadToFile(ctx, message, file); err != nil {
		return fmt.Errorf("download WhatsApp media: %w", err)
	}
	return nil
}

// SendCachedMedia uploads one bounded cached file without buffering it in memory.
func (m *Manager) SendCachedMedia(ctx context.Context, chat types.JID, message store.CachedMessage) error {
	const maxForwardBytes = 25 << 20
	if chat.IsEmpty() || message.MediaPath == "" {
		return fmt.Errorf("cached media destination or path is invalid")
	}
	mediaRoot, err := filepath.Abs(filepath.Join(m.dataDir, "media"))
	if err != nil {
		return fmt.Errorf("resolve media cache directory: %w", err)
	}
	mediaPath, err := filepath.Abs(message.MediaPath)
	if err != nil {
		return fmt.Errorf("resolve cached media path: %w", err)
	}
	relative, err := filepath.Rel(mediaRoot, mediaPath)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("cached media path is outside the managed directory")
	}
	pathInfo, err := os.Lstat(mediaPath)
	if err != nil {
		return fmt.Errorf("inspect cached media: %w", err)
	}
	if pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() {
		return fmt.Errorf("cached media is not a regular file")
	}
	source, err := os.Open(mediaPath)
	if err != nil {
		return fmt.Errorf("open cached media: %w", err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return fmt.Errorf("stat cached media: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxForwardBytes {
		return fmt.Errorf("cached media exceeds forwarding limits")
	}
	mediaType, err := cachedMediaType(message.Kind)
	if err != nil {
		return err
	}
	tmpDir := filepath.Join(m.dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return fmt.Errorf("create media upload temp directory: %w", err)
	}
	tmpInfo, err := os.Lstat(tmpDir)
	if err != nil || tmpInfo.Mode()&os.ModeSymlink != 0 || !tmpInfo.IsDir() {
		return fmt.Errorf("media upload temp directory is invalid")
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return fmt.Errorf("secure media upload temp directory: %w", err)
	}
	temp, err := os.CreateTemp(tmpDir, "upload-*")
	if err != nil {
		return fmt.Errorf("create media upload temp file: %w", err)
	}
	defer func() {
		_ = temp.Close()
		_ = os.Remove(temp.Name())
	}()
	response, err := m.client.UploadReader(ctx, source, temp, mediaType)
	if err != nil {
		return fmt.Errorf("upload cached media: %w", err)
	}
	var outgoing *waE2E.Message
	switch message.Kind {
	case "image":
		outgoing = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &message.MediaMIME, Caption: &message.Body,
		}}
	case "video":
		outgoing = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &message.MediaMIME, Caption: &message.Body,
			StreamingSidecar: response.StreamingSidecar,
		}}
	case "audio":
		outgoing = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &message.MediaMIME, PTT: boolPointer(true),
			StreamingSidecar: response.StreamingSidecar,
		}}
	case "document":
		outgoing = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &message.MediaMIME,
			Caption: &message.Body, FileName: stringPointer("cached-file"),
		}}
	case "sticker":
		outgoing = &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
			URL: &response.URL, DirectPath: &response.DirectPath, MediaKey: response.MediaKey,
			FileEncSHA256: response.FileEncSHA256, FileSHA256: response.FileSHA256,
			FileLength: &response.FileLength, Mimetype: &message.MediaMIME,
		}}
	default:
		return fmt.Errorf("unsupported cached media kind")
	}
	if _, err := m.client.SendMessage(ctx, chat, outgoing); err != nil {
		return fmt.Errorf("send cached media: %w", err)
	}
	return nil
}

func cachedMediaType(kind string) (whatsmeow.MediaType, error) {
	switch kind {
	case "image", "sticker":
		return whatsmeow.MediaImage, nil
	case "video":
		return whatsmeow.MediaVideo, nil
	case "audio":
		return whatsmeow.MediaAudio, nil
	case "document":
		return whatsmeow.MediaDocument, nil
	default:
		return "", fmt.Errorf("unsupported cached media kind")
	}
}

func boolPointer(value bool) *bool { return &value }

func stringPointer(value string) *string { return &value }

var _ io.ReadWriteSeeker = (*os.File)(nil)

// OwnJID returns the linked account's JID, or the zero JID before pairing.
func (m *Manager) OwnJID() types.JID {
	if m.client.Store.ID == nil {
		return types.JID{}
	}
	return *m.client.Store.ID
}
