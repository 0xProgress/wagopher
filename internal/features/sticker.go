// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	stickerQueueSize = 4
	stickerMaxInput  = 10 << 20
	stickerMaxOutput = 2 << 20
	imageMaxOutput   = 5 << 20
	statusMaxInput   = 25 << 20
)

var (
	errStickerQueueFull = errors.New("media conversion queue is full")
	errUnsupportedMedia = errors.New("quoted media is unsupported")
)

// StickerMessenger is the bounded WhatsApp surface used by media conversions.
type StickerMessenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error
	SendStickerFile(ctx context.Context, chat types.JID, path string, animated bool) error
	SendImageFile(ctx context.Context, chat types.JID, path string) error
	SendMediaFile(ctx context.Context, chat types.JID, path, mimetype, filename string) error
	OwnJID() types.JID
}

// StickerOptions controls the queue and allows deterministic runner tests.
type StickerOptions struct {
	QueueSize  int
	JobTimeout time.Duration
	FFmpegPath string
	RunCommand func(context.Context, string, ...string) error
}

// StickerService runs image conversions in one bounded worker.
type StickerService struct {
	ctx       context.Context
	cancel    context.CancelFunc
	dataDir   string
	messenger StickerMessenger
	logger    *slog.Logger
	options   StickerOptions
	jobs      chan stickerJob
	worker    sync.WaitGroup
}

type stickerJob struct {
	chat      types.JID
	media     whatsmeow.DownloadableMessage
	kind      string
	operation string
	mimetype  string
	filename  string
	text      string
}

// NewStickerService creates the single-worker sticker conversion queue.
func NewStickerService(ctx context.Context, dataDir string, messenger StickerMessenger, logger *slog.Logger, options StickerOptions) (*StickerService, error) {
	if dataDir == "" || messenger == nil {
		return nil, errors.New("sticker service requires a data directory and messenger")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if options.QueueSize <= 0 {
		options.QueueSize = stickerQueueSize
	}
	if options.JobTimeout <= 0 {
		options.JobTimeout = 60 * time.Second
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sticker data directory: %w", err)
	}
	tmpDir := filepath.Join(root, "tmp")
	if err := ensureStickerTempDir(tmpDir); err != nil {
		return nil, fmt.Errorf("prepare sticker temp directory: %w", err)
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	service := &StickerService{
		ctx:       serviceCtx,
		cancel:    cancel,
		dataDir:   root,
		messenger: messenger,
		logger:    logger,
		options:   options,
		jobs:      make(chan stickerJob, options.QueueSize),
	}
	service.worker.Add(1)
	go service.run()
	return service, nil
}

// QueueSticker adds a reply-to-image/video conversion without blocking the event handler.
func (s *StickerService) QueueSticker(ctx context.Context, chat types.JID, event *events.Message) error {
	job, err := quotedStickerJob(chat, event, "sticker")
	if err != nil {
		return err
	}
	return s.enqueue(ctx, job)
}

// QueueToImage adds a reply-to-sticker conversion without blocking the event handler.
func (s *StickerService) QueueToImage(ctx context.Context, chat types.JID, event *events.Message) error {
	job, err := quotedStickerJob(chat, event, "toimg")
	if err != nil {
		return err
	}
	return s.enqueue(ctx, job)
}

// QueueSaveStatus queues media or text from a quoted WhatsApp status to the owner's self-chat.
func (s *StickerService) QueueSaveStatus(ctx context.Context, event *events.Message, owner types.JID) error {
	job, err := quotedStatusJob(event, owner)
	if err != nil {
		return err
	}
	return s.enqueue(ctx, job)
}

func (s *StickerService) enqueue(ctx context.Context, job stickerJob) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("sticker service is closed")
	case s.jobs <- job:
		return nil
	default:
		return errStickerQueueFull
	}
}

func (s *StickerService) Close() {
	s.cancel()
	s.worker.Wait()
}

func quotedStickerJob(chat types.JID, event *events.Message, operation string) (stickerJob, error) {
	if chat.IsEmpty() || event == nil {
		return stickerJob{}, errUnsupportedMedia
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	var contextInfo *waE2E.ContextInfo
	if event.Message != nil {
		contextInfo = event.Message.GetExtendedTextMessage().GetContextInfo()
		if contextInfo == nil && event.Message.GetImageMessage() != nil {
			contextInfo = event.Message.GetImageMessage().GetContextInfo()
		}
	}
	if contextInfo == nil || contextInfo.GetQuotedMessage() == nil {
		return stickerJob{}, errUnsupportedMedia
	}
	quoted := contextInfo.GetQuotedMessage()
	job := stickerJob{chat: chat, operation: operation}
	switch {
	case operation == "sticker" && quoted.GetImageMessage() != nil:
		job.kind = "image"
		job.media = quoted.GetImageMessage()
		if quoted.GetImageMessage().GetFileLength() > stickerMaxInput {
			return stickerJob{}, errUnsupportedMedia
		}
	case operation == "sticker" && quoted.GetVideoMessage() != nil:
		job.kind = "video"
		job.media = quoted.GetVideoMessage()
		if quoted.GetVideoMessage().GetFileLength() > stickerMaxInput {
			return stickerJob{}, errUnsupportedMedia
		}
	case operation == "toimg" && quoted.GetStickerMessage() != nil:
		job.kind = "sticker"
		job.media = quoted.GetStickerMessage()
		if quoted.GetStickerMessage().GetFileLength() > stickerMaxInput {
			return stickerJob{}, errUnsupportedMedia
		}
	default:
		return stickerJob{}, errUnsupportedMedia
	}
	return job, nil
}

func (s *StickerService) run() {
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

func (s *StickerService) processSafely(job stickerJob) {
	defer func() {
		if recover() != nil {
			s.logger.Error("recovered panic in media conversion worker")
			if job.operation == "save" {
				s.sendText(job.chat, "I couldn't save that status.")
			} else {
				s.sendText(job.chat, "I couldn't convert that media.")
			}
		}
	}()
	ctx, cancel := context.WithTimeout(s.ctx, s.options.JobTimeout)
	defer cancel()
	if err := s.process(ctx, job); err != nil {
		s.logger.Debug("media conversion failed")
		if job.operation == "save" {
			s.sendText(job.chat, "I couldn't save that status.")
		} else {
			s.sendText(job.chat, "I couldn't convert that media. Check that ffmpeg is available and try again.")
		}
	}
}

func (s *StickerService) process(ctx context.Context, job stickerJob) error {
	tmpDir := filepath.Join(s.dataDir, "tmp")
	if err := ensureStickerTempDir(tmpDir); err != nil {
		return err
	}
	if job.operation == "save" {
		if job.media == nil {
			if job.text == "" {
				return errUnsupportedMedia
			}
			return s.messenger.SendText(ctx, job.chat, job.text)
		}
		input, err := os.CreateTemp(tmpDir, "status-input-*")
		if err != nil {
			return err
		}
		inputPath := input.Name()
		defer func() {
			_ = input.Close()
			_ = os.Remove(inputPath)
		}()
		capped := &stickerLimitedFile{File: input, maxBytes: statusMaxInput}
		if err := s.messenger.DownloadToFile(ctx, job.media, capped); err != nil {
			return err
		}
		info, err := input.Stat()
		if err != nil || info.Size() == 0 || info.Size() > statusMaxInput {
			return errors.New("downloaded status exceeds limits")
		}
		return s.messenger.SendMediaFile(ctx, job.chat, inputPath, job.mimetype, job.filename)
	}
	input, err := os.CreateTemp(tmpDir, "sticker-input-*")
	if err != nil {
		return err
	}
	inputPath := input.Name()
	defer func() {
		_ = input.Close()
		_ = os.Remove(inputPath)
	}()
	capped := &stickerLimitedFile{File: input, maxBytes: stickerMaxInput}
	if err := s.messenger.DownloadToFile(ctx, job.media, capped); err != nil {
		return err
	}
	info, err := input.Stat()
	if err != nil || info.Size() == 0 || info.Size() > stickerMaxInput {
		return errors.New("downloaded media exceeds limits")
	}
	output, err := os.CreateTemp(tmpDir, "sticker-output-*")
	if err != nil {
		return err
	}
	outputPath := output.Name()
	if err := output.Close(); err != nil {
		_ = os.Remove(outputPath)
		return err
	}
	defer os.Remove(outputPath)

	tool := s.options.FFmpegPath
	runner := s.options.RunCommand
	if runner == nil {
		if tool == "" {
			tool, err = findExternalTool("ffmpeg")
			if err != nil {
				return err
			}
		}
		runner = runExternalTool
	} else if tool == "" {
		tool = "ffmpeg"
	}
	args, maxOutput, animated, err := conversionArgs(job, inputPath, outputPath)
	if err != nil {
		return err
	}
	if err := runner(ctx, tool, args...); err != nil {
		return err
	}
	outputInfo, err := os.Lstat(outputPath)
	if err != nil || outputInfo.Mode()&os.ModeSymlink != 0 || !outputInfo.Mode().IsRegular() ||
		outputInfo.Size() <= 0 || outputInfo.Size() > maxOutput {
		return errors.New("converted media exceeds limits")
	}
	if job.operation == "sticker" {
		return s.messenger.SendStickerFile(ctx, job.chat, outputPath, animated)
	}
	return s.messenger.SendImageFile(ctx, job.chat, outputPath)
}

func quotedStatusJob(event *events.Message, owner types.JID) (stickerJob, error) {
	if event == nil || owner.IsEmpty() {
		return stickerJob{}, errUnsupportedMedia
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	message := event.Message
	if message == nil {
		return stickerJob{}, errUnsupportedMedia
	}
	contextInfo := message.GetExtendedTextMessage().GetContextInfo()
	if contextInfo == nil && message.GetImageMessage() != nil {
		contextInfo = message.GetImageMessage().GetContextInfo()
	}
	if contextInfo == nil || contextInfo.GetRemoteJID() != types.StatusBroadcastJID.String() {
		return stickerJob{}, errUnsupportedMedia
	}
	quoted := contextInfo.GetQuotedMessage()
	if quoted == nil {
		return stickerJob{}, errUnsupportedMedia
	}
	job := stickerJob{chat: owner, operation: "save", filename: "saved-status"}
	switch {
	case quoted.GetImageMessage() != nil:
		job.kind, job.media = "image", quoted.GetImageMessage()
		job.mimetype = quoted.GetImageMessage().GetMimetype()
	case quoted.GetVideoMessage() != nil:
		job.kind, job.media = "video", quoted.GetVideoMessage()
		job.mimetype = quoted.GetVideoMessage().GetMimetype()
	case quoted.GetAudioMessage() != nil:
		job.kind, job.media = "audio", quoted.GetAudioMessage()
		job.mimetype = quoted.GetAudioMessage().GetMimetype()
	case quoted.GetConversation() != "":
		job.text = quoted.GetConversation()
	case quoted.GetExtendedTextMessage() != nil:
		job.text = quoted.GetExtendedTextMessage().GetText()
	default:
		return stickerJob{}, errUnsupportedMedia
	}
	if job.media != nil {
		fileLength := uint64(0)
		switch media := job.media.(type) {
		case *waE2E.ImageMessage:
			fileLength = media.GetFileLength()
		case *waE2E.VideoMessage:
			fileLength = media.GetFileLength()
		case *waE2E.AudioMessage:
			fileLength = media.GetFileLength()
		}
		if fileLength > statusMaxInput || !strings.HasPrefix(job.mimetype, job.kind+"/") {
			return stickerJob{}, errUnsupportedMedia
		}
	}
	if job.text == "" && job.media == nil {
		return stickerJob{}, errUnsupportedMedia
	}
	return job, nil
}

func conversionArgs(job stickerJob, input, output string) ([]string, int64, bool, error) {
	base := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-threads", "1", "-i", input}
	switch job.operation {
	case "sticker":
		filter := "scale=512:512:force_original_aspect_ratio=decrease,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=0x00000000"
		switch job.kind {
		case "image":
			return append(base, "-vf", filter, "-frames:v", "1", "-vcodec", "libwebp", "-lossless", "1", "-fs", fmt.Sprint(stickerMaxOutput), "-f", "webp", output), stickerMaxOutput, false, nil
		case "video":
			return append(base, "-t", "6", "-vf", "fps=15,"+filter, "-loop", "0", "-an", "-vcodec", "libwebp", "-q:v", "50", "-fs", fmt.Sprint(stickerMaxOutput), "-f", "webp", output), stickerMaxOutput, true, nil
		}
	case "toimg":
		if job.kind == "sticker" {
			return append(base, "-frames:v", "1", "-vcodec", "png", "-fs", fmt.Sprint(imageMaxOutput), "-f", "image2", output), imageMaxOutput, false, nil
		}
	}
	return nil, 0, false, errUnsupportedMedia
}

func findExternalTool(name string) (string, error) {
	candidates := []string{filepath.Join(".", "bin", name)}
	if filepath.Ext(name) == "" {
		candidates = append(candidates, filepath.Join(".", "bin", name+".exe"))
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s is unavailable", name)
	}
	return path, nil
}

func runExternalTool(ctx context.Context, tool string, args ...string) error {
	command := exec.CommandContext(ctx, tool, args...)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return fmt.Errorf("run external media tool: %w", err)
	}
	return nil
}

func (s *StickerService) sendText(chat types.JID, text string) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	if err := s.messenger.SendText(ctx, chat, text); err != nil {
		s.logger.Debug("media conversion notification failed")
	}
}

func ensureStickerTempDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("temporary path is not a real directory")
	}
	return os.Chmod(path, 0o700)
}

type stickerLimitedFile struct {
	whatsmeow.File
	maxBytes int64
}

func (file *stickerLimitedFile) Write(data []byte) (int, error) {
	position, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if position < 0 || int64(len(data)) > file.maxBytes-position {
		return 0, errors.New("sticker input size limit exceeded")
	}
	return file.File.Write(data)
}

func (file *stickerLimitedFile) WriteAt(data []byte, offset int64) (int, error) {
	if offset < 0 || offset > file.maxBytes || int64(len(data)) > file.maxBytes-offset {
		return 0, errors.New("sticker input size limit exceeded")
	}
	return file.File.WriteAt(data, offset)
}

func (file *stickerLimitedFile) Truncate(size int64) error {
	if size < 0 || size > file.maxBytes {
		return errors.New("sticker input size limit exceeded")
	}
	return file.File.Truncate(size)
}

var _ whatsmeow.File = (*stickerLimitedFile)(nil)
