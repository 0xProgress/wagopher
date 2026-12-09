// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
)

const (
	downloadQueueSize = 2
	downloadMaxBytes  = 50 << 20
	downloadTimeout   = 90 * time.Second
)

var errDownloadQueueFull = errors.New("download queue is full")

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001:10::/28"),
}

// DownloadMessenger is the bounded WhatsApp surface used by the downloader.
type DownloadMessenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	SendMediaFile(ctx context.Context, chat types.JID, path, mimetype, filename string) error
}

// IPResolver resolves hosts for SSRF validation and pinned outbound dialing.
type IPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// DownloaderOptions allows bounded tests and deterministic tool lookup.
type DownloaderOptions struct {
	QueueSize  int
	JobTimeout time.Duration
	MaxBytes   int64
	ToolPath   string
	Resolver   IPResolver
	Dial       func(context.Context, string, string) (net.Conn, error)
	RunCommand func(context.Context, string, ...string) error
}

// DownloaderService downloads media with SSRF-safe networking and one worker.
type DownloaderService struct {
	ctx       context.Context
	cancel    context.CancelFunc
	dataDir   string
	messenger DownloadMessenger
	logger    *slog.Logger
	options   DownloaderOptions
	jobs      chan downloadJob
	worker    sync.WaitGroup
}

type downloadJob struct {
	chat  types.JID
	url   string
	audio bool
}

// NewDownloaderService starts the single bounded downloader worker.
func NewDownloaderService(ctx context.Context, dataDir string, messenger DownloadMessenger, logger *slog.Logger, options DownloaderOptions) (*DownloaderService, error) {
	if dataDir == "" || messenger == nil {
		return nil, errors.New("downloader requires a data directory and messenger")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if options.QueueSize <= 0 {
		options.QueueSize = downloadQueueSize
	}
	if options.JobTimeout <= 0 {
		options.JobTimeout = downloadTimeout
	}
	if options.MaxBytes <= 0 || options.MaxBytes > downloadMaxBytes {
		options.MaxBytes = downloadMaxBytes
	}
	if options.Resolver == nil {
		options.Resolver = net.DefaultResolver
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve download data directory: %w", err)
	}
	tmpDir := filepath.Join(root, "tmp")
	if err := ensureStickerTempDir(tmpDir); err != nil {
		return nil, fmt.Errorf("prepare download temp directory: %w", err)
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	service := &DownloaderService{
		ctx: serviceCtx, cancel: cancel, dataDir: root, messenger: messenger,
		logger: logger, options: options, jobs: make(chan downloadJob, options.QueueSize),
	}
	service.worker.Add(1)
	go service.run()
	return service, nil
}

// Queue validates a URL's shape and adds a bounded download job.
func (s *DownloaderService) Queue(ctx context.Context, chat types.JID, rawURL string, audio bool) error {
	if chat.IsEmpty() {
		return errors.New("download destination is invalid")
	}
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil || parsed.User != nil || parsed.Opaque != "" ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return errors.New("download URL is invalid")
	}
	if port := parsed.Port(); port != "" {
		if (parsed.Scheme == "http" && port != "80") || (parsed.Scheme == "https" && port != "443") {
			return errors.New("download URL port is not allowed")
		}
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && !isPublicIP(ip) {
		return errors.New("download destination is not public")
	}
	job := downloadJob{chat: chat, url: parsed.String(), audio: audio}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("downloader is closed")
	case s.jobs <- job:
		return nil
	default:
		return errDownloadQueueFull
	}
}

// Close cancels the worker and any active network or subprocess operation.
func (s *DownloaderService) Close() {
	s.cancel()
	s.worker.Wait()
}

func (s *DownloaderService) run() {
	defer s.worker.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case job := <-s.jobs:
			s.processSafely(job)
		}
	}
}

func (s *DownloaderService) processSafely(job downloadJob) {
	defer func() {
		if recover() != nil {
			s.logger.Error("recovered panic in downloader worker")
			s.notify(job.chat, "I couldn't download that media.")
		}
	}()
	ctx, cancel := context.WithTimeout(s.ctx, s.options.JobTimeout)
	defer cancel()
	if err := s.process(ctx, job); err != nil {
		s.logger.Debug("download job failed")
		s.notify(job.chat, "I couldn't download that link. Check that it is public and try again.")
	}
}

func (s *DownloaderService) process(ctx context.Context, job downloadJob) error {
	parsed, err := url.Parse(job.url)
	if err != nil {
		return err
	}
	if err := validateDownloadURL(ctx, parsed, s.options.Resolver); err != nil {
		return err
	}
	tmpDir := filepath.Join(s.dataDir, "tmp")
	jobDir, err := os.MkdirTemp(tmpDir, "download-*")
	if err != nil {
		return fmt.Errorf("create download job directory: %w", err)
	}
	defer os.RemoveAll(jobDir)
	client := newSafeHTTPClient(s.options.Resolver, s.options.Dial)
	if !job.audio {
		directMIME, direct := s.probeDirect(ctx, client, parsed)
		if direct {
			path, mimetype, err := s.downloadDirect(ctx, client, parsed, jobDir, directMIME)
			if err != nil {
				return err
			}
			return s.messenger.SendMediaFile(ctx, job.chat, path, mimetype, "download")
		}
	}
	return s.downloadWithYTDLP(ctx, job, jobDir)
}

func (s *DownloaderService) probeDirect(ctx context.Context, client *http.Client, target *url.URL) (string, bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, target.String(), nil)
	if err != nil {
		return "", false
	}
	response, err := client.Do(request)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 || response.ContentLength > s.options.MaxBytes {
		return "", false
	}
	contentType := strings.TrimSpace(strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0])
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = mime.TypeByExtension(strings.ToLower(filepath.Ext(target.Path)))
	}
	parsedMIME, _, err := mime.ParseMediaType(contentType)
	if err != nil || !isDownloadMIME(parsedMIME) {
		return "", false
	}
	return parsedMIME, true
}

func (s *DownloaderService) downloadDirect(ctx context.Context, client *http.Client, target *url.URL, directory, mimetype string) (string, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", "", fmt.Errorf("create direct download request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("download direct media: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > s.options.MaxBytes {
		return "", "", errors.New("direct download response is invalid")
	}
	file, err := os.CreateTemp(directory, "media-*")
	if err != nil {
		return "", "", fmt.Errorf("create direct download file: %w", err)
	}
	path := file.Name()
	defer file.Close()
	written, err := io.Copy(file, io.LimitReader(response.Body, s.options.MaxBytes+1))
	if err != nil || written <= 0 || written > s.options.MaxBytes {
		_ = os.Remove(path)
		if err != nil {
			return "", "", fmt.Errorf("write direct download: %w", err)
		}
		return "", "", errors.New("direct download exceeds size limit")
	}
	if responseType := strings.TrimSpace(strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0]); responseType != "" {
		if parsed, _, parseErr := mime.ParseMediaType(responseType); parseErr == nil && isDownloadMIME(parsed) {
			mimetype = parsed
		}
	}
	return path, mimetype, nil
}

func (s *DownloaderService) downloadWithYTDLP(ctx context.Context, job downloadJob, directory string) error {
	tool := s.options.ToolPath
	var err error
	if tool == "" {
		tool, err = findExternalTool("yt-dlp")
		if err != nil {
			return err
		}
	}
	proxyURL, stopProxy, err := startSafeProxy(s.options.Resolver, s.options.Dial)
	if err != nil {
		return fmt.Errorf("start safe downloader proxy: %w", err)
	}
	defer stopProxy()
	outputTemplate := filepath.Join(directory, "media.%(ext)s")
	args := []string{
		"--ignore-config", "--no-playlist", "--no-progress", "--no-part",
		"--concurrent-fragments", "1",
		"--no-write-info-json", "--no-write-thumbnail", "--no-write-subs",
		"--max-filesize", fmt.Sprintf("%d", s.options.MaxBytes),
		"--match-filter", "duration <= 600", "--proxy", proxyURL,
		"--output", outputTemplate,
	}
	if job.audio {
		args = append(args, "-x", "--audio-format", "mp3")
	} else {
		args = append(args, "--format", "best[ext=mp4]/best")
	}
	args = append(args, "--", job.url)
	runner := s.options.RunCommand
	if runner == nil {
		runner = runDownloaderTool
	}
	if err := runner(ctx, tool, args...); err != nil {
		return fmt.Errorf("run yt-dlp: %w", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read downloaded files: %w", err)
	}
	var selected string
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".part") || strings.HasSuffix(entry.Name(), ".ytdl") {
			continue
		}
		if selected != "" {
			return errors.New("yt-dlp produced multiple files")
		}
		selected = filepath.Join(directory, entry.Name())
	}
	if selected == "" {
		return errors.New("yt-dlp produced no media file")
	}
	info, err := os.Lstat(selected)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() ||
		info.Size() <= 0 || info.Size() > s.options.MaxBytes {
		return errors.New("downloaded media exceeds size limits")
	}
	mimetype := mime.TypeByExtension(strings.ToLower(filepath.Ext(selected)))
	if parsed, _, err := mime.ParseMediaType(mimetype); err == nil {
		mimetype = parsed
	}
	if mimetype == "" {
		mimetype = "application/octet-stream"
	}
	return s.messenger.SendMediaFile(ctx, job.chat, selected, mimetype, "download")
}

func runDownloaderTool(ctx context.Context, tool string, args ...string) error {
	command := exec.CommandContext(ctx, tool, args...)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	command.Env = make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || strings.EqualFold(key, "HTTP_PROXY") || strings.EqualFold(key, "HTTPS_PROXY") ||
			strings.EqualFold(key, "ALL_PROXY") || strings.EqualFold(key, "NO_PROXY") {
			continue
		}
		command.Env = append(command.Env, entry)
	}
	command.Env = append(command.Env, "NO_PROXY=", "no_proxy=")
	if err := command.Run(); err != nil {
		return fmt.Errorf("run downloader tool: %w", err)
	}
	return nil
}

func (s *DownloaderService) notify(chat types.JID, text string) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	if err := s.messenger.SendText(ctx, chat, text); err != nil {
		s.logger.Debug("download status notification failed")
	}
}

func isDownloadMIME(value string) bool {
	return strings.HasPrefix(value, "image/") || strings.HasPrefix(value, "video/") ||
		strings.HasPrefix(value, "audio/") || strings.HasPrefix(value, "application/")
}

func validateDownloadURL(ctx context.Context, target *url.URL, resolver IPResolver) error {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if target == nil || (target.Scheme != "https" && target.Scheme != "http") ||
		target.Hostname() == "" || target.User != nil {
		return errors.New("download URL is invalid")
	}
	if port := target.Port(); port != "" {
		if (target.Scheme == "http" && port != "80") || (target.Scheme == "https" && port != "443") {
			return errors.New("download URL port is not allowed")
		}
	}
	host := target.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return errors.New("download destination is not public")
		}
		return nil
	}
	addresses, err := resolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return errors.New("download host could not be resolved")
	}
	for _, address := range addresses {
		if !isPublicIP(address.IP) {
			return errors.New("download destination is not public")
		}
	}
	return nil
}

func isPublicIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsUnspecified() && !ip.IsMulticast()
}

func newSafeHTTPClient(resolver IPResolver, customDial func(context.Context, string, string) (net.Conn, error)) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if customDial != nil {
				return customDial(ctx, network, address)
			}
			return safeDial(ctx, network, address, resolver)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many download redirects")
			}
			if err := validateDownloadURL(request.Context(), request.URL, resolver); err != nil {
				return err
			}
			return nil
		},
	}
}

func safeDial(ctx context.Context, network, address string, resolver IPResolver) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("download destination is invalid")
	}
	var addresses []net.IPAddr
	if ip := net.ParseIP(host); ip != nil {
		addresses = []net.IPAddr{{IP: ip}}
	} else {
		addresses, err = resolver.LookupIPAddr(ctx, host)
		if err != nil || len(addresses) == 0 {
			return nil, errors.New("download host could not be resolved")
		}
	}
	for _, address := range addresses {
		if !isPublicIP(address.IP) {
			return nil, errors.New("download destination is not public")
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var lastErr error
	for _, address := range addresses {
		connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(address.IP.String(), port))
		if err == nil {
			return connection, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no public download address")
	}
	return nil, fmt.Errorf("dial public download address: %w", lastErr)
}

func startSafeProxy(resolver IPResolver, customDial func(context.Context, string, string) (net.Conn, error)) (string, func(), error) {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	transportClient := newSafeHTTPClient(resolver, customDial)
	server := &http.Server{
		Handler:           safeProxyHandler{resolver: resolver, dial: customDial, client: transportClient},
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() { _ = server.Serve(listener) }()
	closeProxy := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		_ = listener.Close()
	}
	return "http://" + listener.Addr().String(), closeProxy, nil
}

type safeProxyHandler struct {
	resolver IPResolver
	dial     func(context.Context, string, string) (net.Conn, error)
	client   *http.Client
}

func (p safeProxyHandler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	remoteHost, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil || !net.ParseIP(remoteHost).IsLoopback() {
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	if request.Method == http.MethodConnect {
		p.connect(writer, request)
		return
	}
	target := request.URL
	if !target.IsAbs() {
		http.Error(writer, "invalid target", http.StatusBadRequest)
		return
	}
	if err := validateDownloadURL(request.Context(), target, p.resolver); err != nil {
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	clone := request.Clone(request.Context())
	clone.RequestURI = ""
	clone.Header.Del("Proxy-Connection")
	response, err := p.client.Do(clone)
	if err != nil {
		http.Error(writer, "upstream unavailable", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for key, values := range response.Header {
		for _, value := range values {
			writer.Header().Add(key, value)
		}
	}
	writer.WriteHeader(response.StatusCode)
	_, _ = io.Copy(writer, io.LimitReader(response.Body, downloadMaxBytes+1))
}

func (p safeProxyHandler) connect(writer http.ResponseWriter, request *http.Request) {
	host, port, err := net.SplitHostPort(request.Host)
	if err != nil || (port != "443" && port != "80") {
		http.Error(writer, "invalid target", http.StatusBadRequest)
		return
	}
	target := &url.URL{Scheme: "https", Host: request.Host}
	if port == "80" {
		target.Scheme = "http"
	}
	if err := validateDownloadURL(request.Context(), target, p.resolver); err != nil {
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	dial := p.dial
	if dial == nil {
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			return safeDial(ctx, network, address, p.resolver)
		}
	}
	upstream, err := dial(request.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		http.Error(writer, "upstream unavailable", http.StatusBadGateway)
		return
	}
	hijacker, ok := writer.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(writer, "proxy unavailable", http.StatusInternalServerError)
		return
	}
	client, buffer, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	_, _ = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	_ = buffer.Flush()
	go func() {
		_, _ = io.Copy(upstream, buffer)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	_ = upstream.Close()
}
