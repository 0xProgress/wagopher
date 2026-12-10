// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	defaultWorkers       = 2
	defaultQueueSize     = 64
	defaultFileLimit     = 25 << 20
	defaultTotalLimit    = 500 << 20
	defaultJobTimeout    = 2 * time.Minute
	defaultRetentionHour = 48
	defaultJanitorPeriod = 10 * time.Minute
	maxMessageBodyBytes  = 4096
)

type Downloader interface {
	DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error
}

type Options struct {
	Workers       int
	QueueSize     int
	MaxFileBytes  int64
	MaxTotalBytes int64
	JobTimeout    time.Duration
	JanitorPeriod time.Duration
	DiskUsage     func(path string) (float64, error)
}

type Service struct {
	ctx        context.Context
	cancel     context.CancelFunc
	accountID  string
	dataDir    string
	mediaDir   string
	tmpDir     string
	settings   store.Store
	repository store.MessageStore
	downloader Downloader
	logger     *slog.Logger
	options    Options
	jobs       chan downloadJob
	diskMu     sync.Mutex
	pressureMu sync.Mutex
	pressured  bool
	workers    sync.WaitGroup
}

type downloadJob struct {
	message  store.CachedMessage
	media    whatsmeow.DownloadableMessage
	mime     string
	fileSize uint64
}

type classifiedMessage struct {
	kind   string
	body   string
	media  whatsmeow.DownloadableMessage
	mime   string
	length uint64
}

// NewService creates a settings-gated cache with bounded media workers.
func NewService(ctx context.Context, dataDir, accountID string, settings store.Store, repository store.MessageStore, downloader Downloader, logger *slog.Logger, options Options) (*Service, error) {
	if dataDir == "" || accountID == "" || settings == nil || repository == nil || downloader == nil {
		return nil, errors.New("cache requires a data directory, account, settings, repository, and downloader")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	options = normalizeOptions(options)
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve cache data directory: %w", err)
	}
	tmpDir := filepath.Join(root, "tmp")
	if err := os.RemoveAll(tmpDir); err != nil {
		return nil, fmt.Errorf("clear temporary directory: %w", err)
	}
	mediaDir := filepath.Join(root, "media")
	for _, directory := range []string{tmpDir, mediaDir} {
		if err := ensurePrivateDirectory(directory); err != nil {
			return nil, fmt.Errorf("prepare cache directory: %w", err)
		}
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	service := &Service{
		ctx:        serviceCtx,
		cancel:     cancel,
		accountID:  accountID,
		dataDir:    root,
		mediaDir:   mediaDir,
		tmpDir:     tmpDir,
		settings:   settings,
		repository: repository,
		downloader: downloader,
		logger:     logger,
		options:    options,
		jobs:       make(chan downloadJob, options.QueueSize),
	}
	if err := service.reconcile(serviceCtx); err != nil {
		cancel()
		return nil, err
	}
	for range options.Workers {
		service.workers.Add(1)
		go service.worker()
	}
	service.workers.Add(1)
	go service.janitor()
	return service, nil
}

// HandleEvent stores eligible incoming messages and enqueues eligible media.
func (s *Service) HandleEvent(event *events.Message) {
	defer func() {
		if recover() != nil {
			s.logger.Error("recovered panic in cache handler")
		}
	}()
	if err := s.handleMessage(event); err != nil {
		s.logger.Debug("message cache operation failed")
	}
}

// Close cancels the janitor and workers and waits for them to exit.
func (s *Service) Close() {
	s.cancel()
	s.workers.Wait()
}

// Wipe removes cached rows and managed media for the current account.
func (s *Service) Wipe(ctx context.Context) (int64, error) {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	messages, err := s.repository.DeleteMessages(ctx, s.accountID)
	if err != nil {
		return 0, fmt.Errorf("delete cached message rows: %w", err)
	}
	var freed int64
	for len(s.jobs) > 0 {
		<-s.jobs
	}
	for _, message := range messages {
		path, managed := s.managedPath(message.MediaPath)
		if !managed {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr == nil {
			if removeErr := os.Remove(path); removeErr == nil {
				freed += info.Size()
			}
		}
	}
	return freed, nil
}

// DashboardStats reports bounded cache and worker metrics for the dashboard.
func (s *Service) DashboardStats(ctx context.Context) map[string]any {
	result := map[string]any{
		"queue_depth": len(s.jobs), "queue_capacity": cap(s.jobs),
		"cache_limit_bytes": s.options.MaxTotalBytes,
	}
	messages, err := s.repository.ListMessages(ctx, s.accountID)
	if err != nil {
		return result
	}
	result["cached_messages"] = len(messages)
	var mediaBytes int64
	for _, message := range messages {
		path, managed := s.managedPath(message.MediaPath)
		if !managed {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			mediaBytes += info.Size()
		}
	}
	result["cache_bytes"] = mediaBytes
	if usage, err := s.options.DiskUsage(s.dataDir); err == nil {
		result["disk_usage_percent"] = usage * 100
	}
	return result
}

func (s *Service) handleMessage(event *events.Message) error {
	if event == nil {
		return nil
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	if event.Info.IsFromMe || event.Info.Chat.IsEmpty() || event.Info.ID == "" {
		return nil
	}
	if event.IsEdit || event.Info.Edit == types.EditAttributeMessageEdit {
		return nil
	}
	message := event.Message
	if message == nil || message.GetProtocolMessage() != nil || message.GetReactionMessage() != nil {
		return nil
	}
	viewOnce := IsViewOnce(event)
	settings, err := s.settings.AllSettings(s.ctx, s.accountID)
	if err != nil {
		return fmt.Errorf("load cache settings: %w", err)
	}
	chatJID := event.Info.Chat.String()
	antiDelete := store.InScope(settings, "antidelete", chatJID, event.Info.IsGroup)
	antiEdit := store.InScope(settings, "antiedit", chatJID, event.Info.IsGroup)
	viewOnce = viewOnce && store.InScope(settings, "antiviewonce", chatJID, event.Info.IsGroup)
	needsCache := antiDelete || antiEdit || viewOnce
	if !needsCache {
		return nil
	}
	classified := classify(message)
	mediaAllowed := store.InScope(settings, "cache_media", chatJID, event.Info.IsGroup)
	if settings["cache_media"] == "viewonce_only" && !viewOnce {
		mediaAllowed = false
	}
	shouldDownload := classified.media != nil && mediaAllowed && (antiDelete || antiEdit || viewOnce)
	if classified.media != nil && !mediaAllowed && !antiEdit {
		return nil
	}
	now := time.Now()
	timestamp := event.Info.Timestamp.Unix()
	if timestamp <= 0 || timestamp > now.Unix() {
		timestamp = now.Unix()
	}
	retentionHours := defaultRetentionHour
	if hours, err := strconv.Atoi(settings["cache_ttl_h"]); err == nil && hours >= 24 && hours <= 168 {
		retentionHours = hours
	}
	senderJID := event.Info.Sender.String()
	if senderJID == "" {
		senderJID = chatJID
	}
	row := store.CachedMessage{
		AccountID: s.accountID,
		ChatJID:   chatJID,
		MessageID: event.Info.ID,
		SenderJID: senderJID,
		FromMe:    event.Info.IsFromMe,
		Timestamp: timestamp,
		Kind:      classified.kind,
		Body:      truncateUTF8(classified.body, maxMessageBodyBytes),
		ViewOnce:  viewOnce,
		ExpiresAt: now.Add(time.Duration(retentionHours) * time.Hour).Unix(),
	}
	evicted, err := s.repository.SaveMessage(s.ctx, row)
	if err != nil {
		return fmt.Errorf("save cached message: %w", err)
	}
	for _, old := range evicted {
		if old.MediaPath != "" {
			s.removeManagedFile(old.MediaPath)
		}
	}
	if shouldDownload {
		if classified.length > uint64(s.options.MaxFileBytes) {
			s.logger.Debug("media cache skipped", "reason", "file size limit")
			return nil
		}
		job := downloadJob{message: row, media: classified.media, mime: classified.mime, fileSize: classified.length}
		select {
		case s.jobs <- job:
		default:
			s.logger.Debug("media cache queue full")
		}
	}
	return nil
}

// IsViewOnce detects the event wrappers and media flags supported by whatsmeow.
func IsViewOnce(event *events.Message) bool {
	if event == nil {
		return false
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	if event.IsViewOnce || event.Message == nil {
		return event.IsViewOnce
	}
	return event.Message.GetImageMessage().GetViewOnce() ||
		event.Message.GetVideoMessage().GetViewOnce() ||
		event.Message.GetAudioMessage().GetViewOnce()
}

func classify(message *waE2E.Message) classifiedMessage {
	switch {
	case message.GetConversation() != "":
		return classifiedMessage{kind: "text", body: message.GetConversation()}
	case message.GetExtendedTextMessage() != nil:
		return classifiedMessage{kind: "text", body: message.GetExtendedTextMessage().GetText()}
	case message.GetImageMessage() != nil:
		media := message.GetImageMessage()
		return classifiedMessage{kind: "image", body: media.GetCaption(), media: media, mime: media.GetMimetype(), length: media.GetFileLength()}
	case message.GetVideoMessage() != nil:
		media := message.GetVideoMessage()
		return classifiedMessage{kind: "video", body: media.GetCaption(), media: media, mime: media.GetMimetype(), length: media.GetFileLength()}
	case message.GetAudioMessage() != nil:
		media := message.GetAudioMessage()
		return classifiedMessage{kind: "audio", media: media, mime: media.GetMimetype(), length: media.GetFileLength()}
	case message.GetDocumentMessage() != nil:
		media := message.GetDocumentMessage()
		return classifiedMessage{kind: "document", body: media.GetCaption(), media: media, mime: media.GetMimetype(), length: media.GetFileLength()}
	case message.GetStickerMessage() != nil:
		media := message.GetStickerMessage()
		return classifiedMessage{kind: "sticker", media: media, mime: media.GetMimetype(), length: media.GetFileLength()}
	default:
		return classifiedMessage{kind: "other"}
	}
}

func normalizeOptions(options Options) Options {
	if options.Workers <= 0 {
		options.Workers = defaultWorkers
	}
	if options.QueueSize <= 0 {
		options.QueueSize = defaultQueueSize
	}
	if options.MaxFileBytes <= 0 {
		options.MaxFileBytes = defaultFileLimit
	}
	if options.MaxTotalBytes <= 0 {
		options.MaxTotalBytes = defaultTotalLimit
	}
	if options.JobTimeout <= 0 {
		options.JobTimeout = defaultJobTimeout
	}
	if options.JanitorPeriod <= 0 {
		options.JanitorPeriod = defaultJanitorPeriod
	}
	if options.DiskUsage == nil {
		options.DiskUsage = diskUsage
	}
	return options
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	end := 0
	for end < len(value) {
		_, size := utf8.DecodeRuneInString(value[end:])
		if end+size > maxBytes {
			break
		}
		end += size
	}
	return value[:end]
}

func accountDirectory(accountID string) string {
	hash := sha256.Sum256([]byte(accountID))
	return hex.EncodeToString(hash[:8])
}

func randomFileID() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate media file ID: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}

func ensurePrivateDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("cache directory is not a real directory")
	}
	return os.Chmod(path, 0o700)
}

func (s *Service) managedPath(path string) (string, bool) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	relative, err := filepath.Rel(s.mediaDir, absolute)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	return absolute, true
}

func (s *Service) removeManagedFile(path string) {
	absolute, ok := s.managedPath(path)
	if !ok {
		return
	}
	if err := os.Remove(absolute); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.Debug("cached media cleanup failed")
	}
}

func (s *Service) reconcile(ctx context.Context) error {
	messages, err := s.repository.ListMessages(ctx, s.accountID)
	if err != nil {
		return fmt.Errorf("list cached messages during reconcile: %w", err)
	}
	known := make(map[string]struct{}, len(messages))
	for _, message := range messages {
		if message.MediaPath == "" {
			continue
		}
		path, ok := s.managedPath(message.MediaPath)
		if !ok {
			if err := s.repository.ClearMediaPath(ctx, message.AccountID, message.ChatJID, message.MessageID); err != nil {
				return fmt.Errorf("clear unmanaged media reference: %w", err)
			}
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			if err := s.repository.ClearMediaPath(ctx, message.AccountID, message.ChatJID, message.MessageID); err != nil {
				return fmt.Errorf("clear missing media reference: %w", err)
			}
			continue
		}
		known[path] = struct{}{}
	}
	err = filepath.WalkDir(s.mediaDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if _, ok := known[path]; !ok {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("remove orphaned media: %w", err)
	}
	return nil
}

func (s *Service) purgeExpired(ctx context.Context) error {
	expired, err := s.repository.DeleteExpiredMessages(ctx, time.Now().Unix())
	if err != nil {
		return err
	}
	for _, message := range expired {
		if message.MediaPath != "" {
			s.removeManagedFile(message.MediaPath)
		}
	}
	return nil
}

func (s *Service) janitor() {
	defer s.workers.Done()
	ticker := time.NewTicker(s.options.JanitorPeriod)
	defer ticker.Stop()
	lastReconcile := time.Now()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.purgeExpired(s.ctx); err != nil {
				s.logger.Debug("cache retention cleanup failed")
			}
			if time.Since(lastReconcile) >= time.Hour {
				if err := s.reconcile(s.ctx); err != nil {
					s.logger.Debug("cache reconciliation failed")
				}
				lastReconcile = time.Now()
			}
		}
	}
}

func (s *Service) trimToFit(ctx context.Context, target store.CachedMessage, newSize int64) error {
	messages, err := s.repository.ListMessages(ctx, s.accountID)
	if err != nil {
		return fmt.Errorf("list media for disk cap: %w", err)
	}
	type mediaFile struct {
		message store.CachedMessage
		path    string
		size    int64
	}
	files := make([]mediaFile, 0, len(messages))
	var total int64
	for _, message := range messages {
		if message.MediaPath == "" || (message.ChatJID == target.ChatJID && message.MessageID == target.MessageID) {
			continue
		}
		path, ok := s.managedPath(message.MediaPath)
		if !ok {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				_ = s.repository.ClearMediaPath(ctx, message.AccountID, message.ChatJID, message.MessageID)
				continue
			}
			return fmt.Errorf("stat cached media: %w", err)
		}
		files = append(files, mediaFile{message: message, path: path, size: info.Size()})
		total += info.Size()
	}
	if newSize > s.options.MaxTotalBytes {
		return errors.New("media cache total limit exceeded")
	}
	if total+newSize <= s.options.MaxTotalBytes {
		return nil
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].message.Timestamp == files[j].message.Timestamp {
			return files[i].message.MessageID < files[j].message.MessageID
		}
		return files[i].message.Timestamp < files[j].message.Timestamp
	})
	for _, file := range files {
		if total+newSize <= s.options.MaxTotalBytes {
			break
		}
		if err := os.Remove(file.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove old cached media: %w", err)
		}
		if err := s.repository.ClearMediaPath(ctx, file.message.AccountID, file.message.ChatJID, file.message.MessageID); err != nil {
			return fmt.Errorf("clear old media reference: %w", err)
		}
		total -= file.size
	}
	if total+newSize > s.options.MaxTotalBytes {
		return errors.New("media cache cannot fit under total disk limit")
	}
	return nil
}

func (s *Service) worker() {
	defer s.workers.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case job := <-s.jobs:
			s.process(job)
		}
	}
}

func (s *Service) process(job downloadJob) {
	ctx, cancel := context.WithTimeout(s.ctx, s.options.JobTimeout)
	defer cancel()
	if job.fileSize > uint64(s.options.MaxFileBytes) {
		return
	}
	usage, err := s.options.DiskUsage(s.dataDir)
	if err != nil || usage >= 0.9 {
		s.pressureMu.Lock()
		if !s.pressured {
			s.logger.Warn("media caching paused because data disk is under pressure")
			s.pressured = true
		}
		s.pressureMu.Unlock()
		return
	}
	s.pressureMu.Lock()
	s.pressured = false
	s.pressureMu.Unlock()
	tmpFile, err := os.CreateTemp(s.tmpDir, "cache-*")
	if err != nil {
		s.logger.Debug("media cache temporary file creation failed")
		return
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	capped := &limitedFile{File: tmpFile, maxBytes: s.options.MaxFileBytes}
	err = s.downloader.DownloadToFile(ctx, job.media, capped)
	if err == nil {
		err = tmpFile.Sync()
	}
	info, statErr := tmpFile.Stat()
	closeErr := tmpFile.Close()
	if err != nil || statErr != nil || closeErr != nil {
		s.logger.Debug("media cache download failed")
		return
	}
	if info.Size() <= 0 || info.Size() > s.options.MaxFileBytes {
		s.logger.Debug("media cache skipped", "reason", "file size limit")
		return
	}
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	existing, found, err := s.repository.GetMessage(ctx, job.message.AccountID, job.message.ChatJID, job.message.MessageID)
	if err != nil || !found {
		s.logger.Debug("media cache row disappeared")
		return
	}
	if existing.MediaPath != "" {
		return
	}
	if err := s.trimToFit(ctx, job.message, info.Size()); err != nil {
		s.logger.Debug("media cache skipped", "reason", "disk cap")
		return
	}
	id, err := randomFileID()
	if err != nil {
		s.logger.Debug("media cache file ID generation failed")
		return
	}
	accountDir := filepath.Join(s.mediaDir, accountDirectory(s.accountID))
	if err := ensurePrivateDirectory(accountDir); err != nil {
		s.logger.Debug("media cache directory creation failed")
		return
	}
	finalPath := filepath.Join(accountDir, id)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		s.logger.Debug("media cache file move failed")
		return
	}
	if err := os.Chmod(finalPath, 0o600); err != nil {
		_ = os.Remove(finalPath)
		s.logger.Debug("media cache file permission update failed")
		return
	}
	if err := s.repository.SetMediaPath(ctx, job.message.AccountID, job.message.ChatJID, job.message.MessageID, finalPath, job.mime); err != nil {
		_ = os.Remove(finalPath)
		s.logger.Debug("media cache index update failed")
	}
}
