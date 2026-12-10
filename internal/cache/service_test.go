// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHandleEventHonorsDefaultsAndStoresEligibleMedia(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	downloader := &fakeDownloader{content: "image-bytes"}
	diskUsage := func(string) (float64, error) { return 0.1, nil }
	root := t.TempDir()
	service, err := NewService(ctx, root, "owner", repository, repository, downloader, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Workers:       1,
		QueueSize:     1,
		MaxFileBytes:  128,
		MaxTotalBytes: 1024,
		DiskUsage:     diskUsage,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	event := testImageEvent("disabled", false)
	service.HandleEvent(event)
	if _, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID); err != nil || found {
		t.Fatalf("disabled feature stored a message: found=%t err=%v", found, err)
	}

	if err := repository.SetSetting(ctx, "owner", "antidelete", "private"); err != nil {
		t.Fatal(err)
	}
	if err := repository.SetSetting(ctx, "owner", "cache_media", "private"); err != nil {
		t.Fatal(err)
	}
	event = testImageEvent("enabled", false)
	service.HandleEvent(event)
	waitFor(t, func() bool {
		message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
		return err == nil && found && message.MediaPath != ""
	})
	message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
	if err != nil || !found {
		t.Fatalf("GetMessage = %#v, %t, %v", message, found, err)
	}
	if message.Kind != "image" || message.Body != "caption" || message.MediaMIME != "image/jpeg" {
		t.Fatalf("unexpected cached metadata: %#v", message)
	}
	if !filepath.IsAbs(message.MediaPath) || filepath.Dir(message.MediaPath) != filepath.Join(root, "media", accountDirectory("owner")) {
		t.Fatalf("media path is not a generated managed path: %q", message.MediaPath)
	}
	info, err := os.Stat(message.MediaPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("media permissions = %o, want 600", info.Mode().Perm())
	}
	content, err := os.ReadFile(message.MediaPath)
	if err != nil || string(content) != downloader.content {
		t.Fatalf("cached media = %q, err=%v", content, err)
	}
}

func TestHandleEventPersistsMetadataWithoutMediaDownload(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := repository.SetSetting(ctx, "owner", "antiedit", "private"); err != nil {
		t.Fatal(err)
	}
	downloader := &fakeDownloader{content: "unused"}
	service, err := NewService(ctx, t.TempDir(), "owner", repository, repository, downloader, nil, Options{
		DiskUsage: func(string) (float64, error) { return 0.1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	event := testImageEvent("metadata-only", false)
	service.HandleEvent(event)
	message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
	if err != nil || !found {
		t.Fatalf("GetMessage = %#v, %t, %v", message, found, err)
	}
	if message.MediaPath != "" || downloader.called.Load() {
		t.Fatalf("media unexpectedly downloaded: path=%q called=%t", message.MediaPath, downloader.called.Load())
	}
}

func TestViewOnceFlagOnMediaIsCachedUnderViewOncePolicy(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"antiviewonce": "private", "antiviewonce_mode": "auto", "cache_media": "viewonce_only",
	} {
		if err := repository.SetSetting(ctx, "owner", key, value); err != nil {
			t.Fatal(err)
		}
	}
	downloader := &fakeDownloader{content: "view-once-media"}
	service, err := NewService(ctx, t.TempDir(), "owner", repository, repository, downloader, nil, Options{
		Workers:       1,
		MaxFileBytes:  128,
		MaxTotalBytes: 1024,
		DiskUsage:     func(string) (float64, error) { return 0.1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	event := testImageEvent("view-once-flag", false)
	event.Message.GetImageMessage().ViewOnce = proto.Bool(true)
	service.HandleEvent(event)
	waitFor(t, func() bool {
		message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
		return err == nil && found && message.MediaPath != ""
	})
	message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
	if err != nil || !found || !message.ViewOnce || message.MediaPath == "" {
		t.Fatalf("view-once cache row = %#v, found=%t, err=%v", message, found, err)
	}
}

func TestHandleEventSkipsMediaWhenDownloadExceedsLimit(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"antidelete": "private", "cache_media": "private"} {
		if err := repository.SetSetting(ctx, "owner", key, value); err != nil {
			t.Fatal(err)
		}
	}
	downloader := &fakeDownloader{content: "this is too large"}
	service, err := NewService(ctx, t.TempDir(), "owner", repository, repository, downloader, nil, Options{
		Workers:       1,
		MaxFileBytes:  5,
		MaxTotalBytes: 100,
		DiskUsage:     func(string) (float64, error) { return 0.1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	event := testImageEvent("too-large", false)
	event.Message.GetImageMessage().FileLength = proto.Uint64(4)
	service.HandleEvent(event)
	waitFor(t, func() bool { return downloader.called.Load() })
	message, found, err := repository.GetMessage(ctx, "owner", event.Info.Chat.String(), event.Info.ID)
	if err != nil || !found || message.MediaPath != "" {
		t.Fatalf("oversized download was saved: %#v, found=%t, err=%v", message, found, err)
	}
	entries, err := os.ReadDir(filepath.Join(service.dataDir, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files remain: %v, err=%v", entries, err)
	}
}

func TestHandleEventDropsMediaWhenQueueIsFull(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"antidelete": "private", "cache_media": "private"} {
		if err := repository.SetSetting(ctx, "owner", key, value); err != nil {
			t.Fatal(err)
		}
	}
	downloader := &blockingDownloader{started: make(chan struct{}), release: make(chan struct{})}
	service, err := NewService(ctx, t.TempDir(), "owner", repository, repository, downloader, nil, Options{
		Workers:       1,
		QueueSize:     1,
		MaxFileBytes:  128,
		MaxTotalBytes: 1024,
		DiskUsage:     func(string) (float64, error) { return 0.1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	first := testImageEvent("queue-1", false)
	service.HandleEvent(first)
	select {
	case <-downloader.started:
	case <-time.After(time.Second):
		close(downloader.release)
		service.Close()
		t.Fatal("first media download did not start")
	}
	service.HandleEvent(testImageEvent("queue-2", false))
	service.HandleEvent(testImageEvent("queue-3", false))
	if got := len(service.jobs); got != 1 {
		close(downloader.release)
		service.Close()
		t.Fatalf("queued media jobs = %d, want 1", got)
	}
	close(downloader.release)
	service.Close()
}

func TestLimitedFileRejectsOversizedWrites(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "limit-test")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	capped := &limitedFile{File: file, maxBytes: 4}
	if _, err := capped.Write([]byte("1234")); err != nil {
		t.Fatal(err)
	}
	if _, err := capped.Write([]byte("5")); err == nil {
		t.Fatal("expected write beyond cap to fail")
	}
	if _, err := capped.WriteAt([]byte("12345"), 0); err == nil {
		t.Fatal("expected WriteAt beyond cap to fail")
	}
	if err := capped.Truncate(5); err == nil {
		t.Fatal("expected truncate beyond cap to fail")
	}
}

func TestReconcileRemovesOrphansAndPreservesReferencedMedia(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	accountDir := filepath.Join(root, "media", accountDirectory("owner"))
	if err := os.MkdirAll(accountDir, 0o700); err != nil {
		t.Fatal(err)
	}
	knownPath := filepath.Join(accountDir, "known")
	orphanPath := filepath.Join(accountDir, "orphan")
	for _, path := range []string{knownPath, orphanPath} {
		if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	message := store.CachedMessage{
		AccountID: "owner",
		ChatJID:   "123@s.whatsapp.net",
		MessageID: "known",
		SenderJID: "123@s.whatsapp.net",
		Timestamp: time.Now().Unix(),
		Kind:      "image",
		MediaPath: knownPath,
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	if _, err := repository.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ctx, root, "owner", repository, repository, &fakeDownloader{}, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if _, err := os.Stat(knownPath); err != nil {
		t.Fatalf("referenced media was removed: %v", err)
	}
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned media remains: err=%v", err)
	}
	loaded, found, err := repository.GetMessage(ctx, "owner", message.ChatJID, message.MessageID)
	if err != nil || !found || loaded.MediaPath != knownPath {
		t.Fatalf("reconciled row = %#v, found=%t, err=%v", loaded, found, err)
	}
}

func TestPurgeExpiredRemovesRowsAndMedia(t *testing.T) {
	ctx := context.Background()
	repository, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	service, err := NewService(ctx, root, "owner", repository, repository, &fakeDownloader{}, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	mediaPath := filepath.Join(service.mediaDir, accountDirectory("owner"), "expired")
	if err := ensurePrivateDirectory(filepath.Dir(mediaPath)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	message := store.CachedMessage{
		AccountID: "owner",
		ChatJID:   "123@s.whatsapp.net",
		MessageID: "expired",
		SenderJID: "123@s.whatsapp.net",
		Timestamp: now - 2,
		Kind:      "image",
		MediaPath: mediaPath,
		ExpiresAt: now - 1,
	}
	if _, err := repository.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := service.purgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found, err := repository.GetMessage(ctx, "owner", message.ChatJID, message.MessageID); err != nil || found {
		t.Fatalf("expired row remains: found=%t err=%v", found, err)
	}
	if _, err := os.Stat(mediaPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired media remains: err=%v", err)
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("hello", 3); got != "hel" {
		t.Fatalf("truncateUTF8 = %q, want hel", got)
	}
	if got := truncateUTF8("a🙂b", 5); got != "a🙂" {
		t.Fatalf("truncateUTF8 split a rune: %q", got)
	}
}

func TestIsViewOnceDetectsWrappersAndMediaFlags(t *testing.T) {
	tests := []struct {
		name  string
		event *events.Message
	}{
		{
			name: "wrapper",
			event: &events.Message{RawMessage: &waE2E.Message{
				ViewOnceMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: proto.String("hidden")}},
			}},
		},
		{
			name: "image flag",
			event: &events.Message{Message: &waE2E.Message{
				ImageMessage: &waE2E.ImageMessage{ViewOnce: proto.Bool(true)},
			}},
		},
		{
			name: "video flag",
			event: &events.Message{Message: &waE2E.Message{
				VideoMessage: &waE2E.VideoMessage{ViewOnce: proto.Bool(true)},
			}},
		},
		{
			name: "audio flag",
			event: &events.Message{Message: &waE2E.Message{
				AudioMessage: &waE2E.AudioMessage{ViewOnce: proto.Bool(true)},
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if !IsViewOnce(test.event) {
				t.Fatal("expected view-once event to be detected")
			}
		})
	}
}

func testImageEvent(id string, fromMe bool) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("1234567890", types.DefaultUserServer),
				Sender:   types.NewJID("1234567890", types.DefaultUserServer),
				IsFromMe: fromMe,
			},
			ID:        types.MessageID(id),
			Timestamp: time.Now(),
		},
		Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Mimetype:   proto.String("image/jpeg"),
			Caption:    proto.String("caption"),
			FileLength: proto.Uint64(12),
		}},
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}

type fakeDownloader struct {
	content string
	called  atomic.Bool
}

func (d *fakeDownloader) DownloadToFile(_ context.Context, _ whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	d.called.Store(true)
	_, err := io.WriteString(file, d.content)
	if err != nil {
		return errors.New("fake download failed")
	}
	return nil
}

type blockingDownloader struct {
	started chan struct{}
	release chan struct{}
}

func (d *blockingDownloader) DownloadToFile(_ context.Context, _ whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	select {
	case <-d.started:
	default:
		close(d.started)
	}
	<-d.release
	_, err := io.WriteString(file, "fake")
	return err
}

var _ store.MessageStore = (*sqlite.Store)(nil)
