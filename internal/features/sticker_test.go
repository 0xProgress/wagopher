// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestStickerServiceConvertsQuotedImageAndVideo(t *testing.T) {
	for _, test := range []struct {
		name     string
		quoted   *waE2E.Message
		animated bool
		wantArg  string
	}{
		{
			name: "image", quoted: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileLength: proto.Uint64(5)}},
			wantArg: "scale=512:512",
		},
		{
			name: "video", quoted: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{FileLength: proto.Uint64(5)}},
			animated: true, wantArg: "fps=15",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &fakeStickerMessenger{input: []byte("media")}
			service, err := NewStickerService(context.Background(), t.TempDir(), repository, quietLogger(), StickerOptions{
				RunCommand: func(_ context.Context, _ string, args ...string) error {
					if !strings.Contains(strings.Join(args, " "), test.wantArg) {
						t.Errorf("ffmpeg arguments %#v do not contain %q", args, test.wantArg)
					}
					return os.WriteFile(args[len(args)-1], []byte("converted"), 0o600)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()

			if err := service.QueueSticker(context.Background(), testChatJID(), quotedStickerEvent(test.quoted)); err != nil {
				t.Fatal(err)
			}
			waitPrivacy(t, func() bool {
				texts, stickers, _ := repository.snapshot()
				return len(stickers) == 1 || len(texts) != 0
			})
			texts, stickers, _ := repository.snapshot()
			if len(texts) != 0 || len(stickers) != 1 || stickers[0].animated != test.animated ||
				string(stickers[0].contents) != "converted" {
				t.Fatalf("conversion results: texts=%#v stickers=%#v", texts, stickers)
			}
		})
	}
}

func TestStickerServiceConvertsQuotedStickerToFirstFrame(t *testing.T) {
	messenger := &fakeStickerMessenger{input: []byte("webp")}
	service, err := NewStickerService(context.Background(), t.TempDir(), messenger, quietLogger(), StickerOptions{
		RunCommand: func(_ context.Context, _ string, args ...string) error {
			if !strings.Contains(strings.Join(args, " "), "-frames:v 1") {
				t.Errorf("ffmpeg arguments %#v do not select one frame", args)
			}
			return os.WriteFile(args[len(args)-1], []byte("png"), 0o600)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	quoted := &waE2E.Message{StickerMessage: &waE2E.StickerMessage{FileLength: proto.Uint64(4)}}
	if err := service.QueueToImage(context.Background(), testChatJID(), quotedStickerEvent(quoted)); err != nil {
		t.Fatal(err)
	}
	waitPrivacy(t, func() bool {
		_, _, images := messenger.snapshot()
		return len(images) == 1
	})
	_, _, images := messenger.snapshot()
	if len(images) != 1 || string(images[0]) != "png" {
		t.Fatalf("converted images = %#v", images)
	}
}

func TestStickerServiceSavesQuotedStatusToOwnerChat(t *testing.T) {
	messenger := &fakeStickerMessenger{input: []byte("status")}
	service, err := NewStickerService(context.Background(), t.TempDir(), messenger, quietLogger(), StickerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	quoted := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		FileLength: proto.Uint64(6), Mimetype: proto.String("image/jpeg"),
	}}
	event := &events.Message{Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("/save"),
		ContextInfo: &waE2E.ContextInfo{
			RemoteJID:     proto.String(types.StatusBroadcastJID.String()),
			QuotedMessage: quoted,
		},
	}}}
	owner := types.NewJID("owner", types.DefaultUserServer)
	if err := service.QueueSaveStatus(context.Background(), event, owner); err != nil {
		t.Fatal(err)
	}
	waitPrivacy(t, func() bool {
		_, _, images := messenger.snapshot()
		return len(images) == 1
	})
	_, _, images := messenger.snapshot()
	if len(images) != 1 || string(images[0]) != "status" || messenger.savedTo != owner {
		t.Fatalf("status save output = %#v to %s, want status to %s", images, messenger.savedTo, owner)
	}
}

func TestStickerServiceRejectsUnsupportedAndOversizedQuotedMedia(t *testing.T) {
	service, err := NewStickerService(context.Background(), t.TempDir(), &fakeStickerMessenger{}, quietLogger(), StickerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.QueueSticker(context.Background(), testChatJID(), nil); !errors.Is(err, errUnsupportedMedia) {
		t.Fatalf("missing quote error = %v", err)
	}
	oversized := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileLength: proto.Uint64(stickerMaxInput + 1)}}
	if err := service.QueueSticker(context.Background(), testChatJID(), quotedStickerEvent(oversized)); !errors.Is(err, errUnsupportedMedia) {
		t.Fatalf("oversized quote error = %v", err)
	}
}

func TestStickerServiceQueueIsBoundedAndCloseCancelsWorker(t *testing.T) {
	started := make(chan struct{})
	messenger := &fakeStickerMessenger{input: []byte("image")}
	service, err := NewStickerService(context.Background(), t.TempDir(), messenger, quietLogger(), StickerOptions{
		QueueSize: 1,
		RunCommand: func(ctx context.Context, _ string, _ ...string) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	event := quotedStickerEvent(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{FileLength: proto.Uint64(5)}})
	if err := service.QueueSticker(context.Background(), testChatJID(), event); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("conversion worker did not start")
	}
	if err := service.QueueSticker(context.Background(), testChatJID(), event); err != nil {
		t.Fatal(err)
	}
	if err := service.QueueSticker(context.Background(), testChatJID(), event); !errors.Is(err, errStickerQueueFull) {
		t.Fatalf("full queue error = %v", err)
	}
	closed := make(chan struct{})
	go func() {
		service.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel the active conversion")
	}
}

func quotedStickerEvent(quoted *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: testChatJID()}},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String("/sticker"),
			ContextInfo: &waE2E.ContextInfo{QuotedMessage: quoted},
		}},
	}
}

func testChatJID() types.JID {
	return types.NewJID("1234567890", types.DefaultUserServer)
}

type fakeStickerMessenger struct {
	mu       sync.Mutex
	input    []byte
	texts    []string
	stickers []struct {
		contents []byte
		animated bool
	}
	images  [][]byte
	savedTo types.JID
}

func (m *fakeStickerMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.mu.Lock()
	m.texts = append(m.texts, text)
	m.mu.Unlock()
	return nil
}

func (m *fakeStickerMessenger) DownloadToFile(_ context.Context, _ whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	_, err := file.Write(m.input)
	return err
}

func (m *fakeStickerMessenger) SendStickerFile(_ context.Context, _ types.JID, path string, animated bool) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.stickers = append(m.stickers, struct {
		contents []byte
		animated bool
	}{contents: contents, animated: animated})
	m.mu.Unlock()
	return nil
}

func (m *fakeStickerMessenger) SendImageFile(_ context.Context, _ types.JID, path string) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.images = append(m.images, contents)
	m.mu.Unlock()
	return nil
}

func (m *fakeStickerMessenger) SendMediaFile(_ context.Context, chat types.JID, path, _, _ string) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.images = append(m.images, contents)
	m.savedTo = chat
	m.mu.Unlock()
	return nil
}

func (*fakeStickerMessenger) OwnJID() types.JID {
	return types.NewJID("owner", types.DefaultUserServer)
}

func (m *fakeStickerMessenger) snapshot() ([]string, []struct {
	contents []byte
	animated bool
}, [][]byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	texts := append([]string(nil), m.texts...)
	stickers := append([]struct {
		contents []byte
		animated bool
	}(nil), m.stickers...)
	images := append([][]byte(nil), m.images...)
	return texts, stickers, images
}
