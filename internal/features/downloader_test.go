// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type staticResolver []net.IPAddr

func (r staticResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr(r), nil
}

type sequenceResolver struct {
	mu      sync.Mutex
	results [][]net.IPAddr
	calls   int
}

func (r *sequenceResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := r.calls
	r.calls++
	if index >= len(r.results) {
		index = len(r.results) - 1
	}
	return r.results[index], nil
}

func TestDownloadURLBlocksPrivateTargetsAndNonHTTPPorts(t *testing.T) {
	publicResolver := staticResolver{{IP: net.ParseIP("93.184.216.34")}}
	privateResolver := staticResolver{{IP: net.ParseIP("10.0.0.2")}}
	tests := []struct {
		name     string
		raw      string
		resolver IPResolver
		wantErr  bool
	}{
		{"public", "https://example.org/file.mp4", publicResolver, false},
		{"private resolution", "https://example.org/file.mp4", privateResolver, true},
		{"carrier metadata range", "https://example.org/file.mp4", staticResolver{{IP: net.ParseIP("100.100.100.200")}}, true},
		{"loopback literal", "http://127.0.0.1/file.mp4", publicResolver, true},
		{"IPv6 loopback literal", "http://[::1]/file.mp4", publicResolver, true},
		{"metadata literal", "http://169.254.169.254/latest", publicResolver, true},
		{"unsupported scheme", "file:///etc/passwd", publicResolver, true},
		{"nonstandard port", "https://example.org:8080/file.mp4", publicResolver, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target, err := url.Parse(test.raw)
			if err != nil {
				t.Fatal(err)
			}
			err = validateDownloadURL(context.Background(), target, test.resolver)
			if (err != nil) != test.wantErr {
				t.Fatalf("validateDownloadURL() error = %v; wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestYTDLPUsesSafeProxyAndArgumentSeparator(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "not a direct file", http.StatusMethodNotAllowed)
	}))
	defer server.Close()
	listener, err := net.ResolveTCPAddr("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	messenger := &downloadRecorder{sent: make(chan []byte, 1)}
	var captured []string
	service, err := NewDownloaderService(context.Background(), t.TempDir(), messenger, quietLogger(), DownloaderOptions{
		Resolver: staticResolver{{IP: net.ParseIP("93.184.216.34")}},
		ToolPath: "test-yt-dlp",
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, listener.String())
		},
		RunCommand: func(_ context.Context, _ string, args ...string) error {
			captured = append([]string(nil), args...)
			for index, arg := range args {
				if arg == "--output" && index+1 < len(args) {
					path := strings.TrimSuffix(args[index+1], "%(ext)s") + "mp4"
					return os.WriteFile(path, []byte("downloaded"), 0o600)
				}
			}
			return errors.New("output option missing")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	chat := types.NewJID("123", types.DefaultUserServer)
	target := "http://downloads.example/watch"
	if err := service.Queue(context.Background(), chat, target, false); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-messenger.sent:
		if string(data) != "downloaded" {
			t.Fatalf("yt-dlp output = %q", data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("yt-dlp fallback did not finish")
	}
	separator, targetIndex := -1, -1
	for index, arg := range captured {
		if arg == "--" {
			separator = index
		}
		if arg == target {
			targetIndex = index
		}
	}
	if separator < 0 || targetIndex <= separator {
		t.Fatalf("yt-dlp did not isolate the URL argument: %#v", captured)
	}
	if !containsArgument(captured, "--proxy") || !containsArgument(captured, "--max-filesize") {
		t.Fatalf("yt-dlp security limits missing: %#v", captured)
	}
}

func containsArgument(args []string, value string) bool {
	for _, arg := range args {
		if arg == value {
			return true
		}
	}
	return false
}

func TestSafeDialRejectsPrivateDNSBeforeConnecting(t *testing.T) {
	_, err := safeDial(context.Background(), "tcp", "example.org:443", staticResolver{{IP: net.ParseIP("::1")}})
	if err == nil {
		t.Fatal("expected private DNS result to be blocked")
	}
}

func TestRedirectValidationRejectsPrivateAddress(t *testing.T) {
	target, err := url.Parse("https://redirect.example/file.mp4")
	if err != nil {
		t.Fatal(err)
	}
	client := newSafeHTTPClient(staticResolver{{IP: net.ParseIP("10.0.0.4")}}, nil)
	request := &http.Request{URL: target}
	if err := client.CheckRedirect(request, nil); err == nil {
		t.Fatal("expected redirect to a private DNS address to be rejected")
	}
}

func TestSafeDialRejectsDNSRebindingAfterInitialValidation(t *testing.T) {
	resolver := &sequenceResolver{results: [][]net.IPAddr{
		{{IP: net.ParseIP("93.184.216.34")}},
		{{IP: net.ParseIP("10.0.0.8")}},
	}}
	target, err := url.Parse("https://changing.example/file.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateDownloadURL(context.Background(), target, resolver); err != nil {
		t.Fatalf("initial public resolution failed: %v", err)
	}
	if _, err := safeDial(context.Background(), "tcp", "changing.example:443", resolver); err == nil {
		t.Fatal("expected rebinding to a private address to be rejected")
	}
}

func TestDownloaderStreamsDirectMediaToMessenger(t *testing.T) {
	payload := []byte("bounded test video")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("Content-Length", "18")
		if request.Method == http.MethodGet {
			_, _ = writer.Write(payload)
		}
	}))
	defer server.Close()
	listener, err := net.ResolveTCPAddr("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	messenger := &downloadRecorder{sent: make(chan []byte, 1)}
	service, err := NewDownloaderService(context.Background(), t.TempDir(), messenger, quietLogger(), DownloaderOptions{
		Resolver: staticResolver{{IP: net.ParseIP("93.184.216.34")}},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, listener.String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	chat := types.NewJID("123", types.DefaultUserServer)
	if err := service.Queue(context.Background(), chat, "http://downloads.example/video.mp4", false); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-messenger.sent:
		if string(data) != string(payload) || messenger.mime != "video/mp4" || messenger.chat != chat {
			t.Fatalf("sent media = %q, %q, %s", data, messenger.mime, messenger.chat)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("direct media download did not finish")
	}
}

func TestDownloaderQueueRejectsMalformedURL(t *testing.T) {
	service, err := NewDownloaderService(context.Background(), t.TempDir(), &downloadRecorder{}, quietLogger(), DownloaderOptions{QueueSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.Queue(context.Background(), types.NewJID("123", types.DefaultUserServer), "http://127.0.0.1/file", false); err == nil {
		t.Fatal("expected private IP literal to be rejected before queueing")
	}
	if err := service.Queue(context.Background(), types.NewJID("123", types.DefaultUserServer), "file:///etc/passwd", false); err == nil {
		t.Fatal("expected invalid scheme to be rejected")
	}
}

type downloadRecorder struct {
	sent chan []byte
	mime string
	chat types.JID
}

func (r *downloadRecorder) SendText(context.Context, types.JID, string) error { return nil }
func (r *downloadRecorder) SendMediaFile(_ context.Context, chat types.JID, path, mimetype, _ string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	r.mime, r.chat = mimetype, chat
	if r.sent != nil {
		r.sent <- data
	}
	return nil
}

func TestDownloaderTempDirectoryIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmp")
	if err := ensureStickerTempDir(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("temp directory permissions = %o", info.Mode().Perm())
	}
}
