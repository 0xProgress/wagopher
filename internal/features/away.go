// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	awayQueueSize = 64
	maxAwayText   = 1000
)

// AwayMessenger is the WhatsApp surface required by the away handler.
type AwayMessenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	OwnJID() types.JID
}

// AwayOptions configures the bounded response queue and randomized delay.
type AwayOptions struct {
	QueueSize int
	Delay     func() time.Duration
}

// AwayHandler sends scheduled, cooldown-limited away replies.
type AwayHandler struct {
	ctx       context.Context
	cancel    context.CancelFunc
	accountID string
	settings  store.Store
	cooldowns store.AwayStore
	messenger AwayMessenger
	logger    *slog.Logger
	options   AwayOptions
	jobs      chan awayJob
	worker    sync.WaitGroup
}

type awayJob struct {
	chat    types.JID
	isGroup bool
}

// NewAwayHandler creates a bounded asynchronous away-message worker.
func NewAwayHandler(ctx context.Context, accountID string, settings store.Store, cooldowns store.AwayStore, messenger AwayMessenger, logger *slog.Logger, options AwayOptions) (*AwayHandler, error) {
	if accountID == "" || settings == nil || cooldowns == nil || messenger == nil {
		return nil, errors.New("away handler requires an account, stores, and messenger")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if options.QueueSize <= 0 {
		options.QueueSize = awayQueueSize
	}
	if options.Delay == nil {
		options.Delay = randomAwayDelay
	}
	workerCtx, cancel := context.WithCancel(ctx)
	handler := &AwayHandler{
		ctx:       workerCtx,
		cancel:    cancel,
		accountID: accountID,
		settings:  settings,
		cooldowns: cooldowns,
		messenger: messenger,
		logger:    logger,
		options:   options,
		jobs:      make(chan awayJob, options.QueueSize),
	}
	handler.worker.Add(1)
	go handler.runWorker()
	return handler, nil
}

// HandleEvent enqueues eligible private or explicitly enabled group messages.
func (h *AwayHandler) HandleEvent(event *events.Message) {
	defer func() {
		if recover() != nil {
			h.logger.Error("recovered panic in away handler")
		}
	}()
	if event == nil {
		return
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	owner := h.messenger.OwnJID().ToNonAD()
	if event.Message == nil || event.IsEdit || event.Info.Edit != types.EditAttributeEmpty ||
		event.Message.GetReactionMessage() != nil || event.Message.GetProtocolMessage() != nil ||
		event.Info.IsFromMe || event.Info.Chat.IsEmpty() ||
		event.Info.Chat.ToNonAD() == owner || event.Info.Sender.ToNonAD() == owner || event.Info.IsIncomingBroadcast() ||
		event.Info.Chat == types.StatusBroadcastJID || event.Info.Chat.Server == types.NewsletterServer ||
		event.Info.Chat.IsBot() || event.Info.Sender.IsBot() {
		return
	}
	if event.Info.IsGroup {
		if event.Info.Chat.Server != types.GroupServer {
			return
		}
	} else if event.Info.Chat.Server != types.DefaultUserServer &&
		event.Info.Chat.Server != types.HiddenUserServer && event.Info.Chat.Server != types.LegacyUserServer {
		return
	}
	settings, err := h.settings.AllSettings(h.ctx, h.accountID)
	if err != nil || !store.InScope(settings, "away", event.Info.Chat.String(), event.Info.IsGroup) {
		return
	}
	active, err := withinAwaySchedule(time.Now(), settings["away_schedule"], settings["timezone"])
	if err != nil || !active {
		return
	}
	select {
	case h.jobs <- awayJob{chat: event.Info.Chat, isGroup: event.Info.IsGroup}:
	default:
		h.logger.Debug("away response queue full")
	}
}

// Close cancels pending away responses and waits for the worker to stop.
func (h *AwayHandler) Close() {
	h.cancel()
	h.worker.Wait()
}

// WithinAwaySchedule checks whether local wall-clock time falls in a configured window.
func WithinAwaySchedule(now time.Time, schedule, timezone string) (bool, error) {
	return withinAwaySchedule(now, schedule, timezone)
}

func withinAwaySchedule(now time.Time, schedule, timezone string) (bool, error) {
	if schedule == "" {
		return true, nil
	}
	parts := strings.Split(schedule, "-")
	if len(parts) != 2 {
		return false, errors.New("away schedule is invalid")
	}
	start, err := time.Parse("15:04", parts[0])
	if err != nil {
		return false, fmt.Errorf("parse away schedule start: %w", err)
	}
	end, err := time.Parse("15:04", parts[1])
	if err != nil {
		return false, fmt.Errorf("parse away schedule end: %w", err)
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return false, fmt.Errorf("load away timezone: %w", err)
	}
	local := now.In(location)
	currentMinute := local.Hour()*60 + local.Minute()
	startMinute := start.Hour()*60 + start.Minute()
	endMinute := end.Hour()*60 + end.Minute()
	if startMinute == endMinute {
		return true, nil
	}
	if startMinute < endMinute {
		return currentMinute >= startMinute && currentMinute < endMinute, nil
	}
	return currentMinute >= startMinute || currentMinute < endMinute, nil
}

func (h *AwayHandler) runWorker() {
	defer h.worker.Done()
	for {
		select {
		case <-h.ctx.Done():
			return
		case job := <-h.jobs:
			h.process(job)
		}
	}
}

func (h *AwayHandler) process(job awayJob) {
	delay := h.options.Delay()
	if delay < 0 || delay > 3*time.Second {
		delay = 3 * time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-h.ctx.Done():
		return
	case <-timer.C:
	}
	settings, err := h.settings.AllSettings(h.ctx, h.accountID)
	if err != nil || !store.InScope(settings, "away", job.chat.String(), job.isGroup) {
		return
	}
	active, err := withinAwaySchedule(time.Now(), settings["away_schedule"], settings["timezone"])
	if err != nil || !active {
		return
	}
	cooldownHours, err := time.ParseDuration(settings["away_cooldown_h"] + "h")
	if err != nil || cooldownHours <= 0 {
		return
	}
	allowed, err := h.cooldowns.CanSendAway(h.ctx, h.accountID, job.chat.String(), time.Now().Unix(), int64(cooldownHours.Seconds()))
	if err != nil {
		h.logger.Debug("away cooldown check failed")
		return
	}
	if !allowed {
		return
	}
	text := settings["away_text"]
	if text == "" {
		text = "I'm away right now…"
	}
	if len([]rune(text)) > maxAwayText {
		text = truncateUTF8(text, maxAwayText)
	}
	ctx, cancel := context.WithTimeout(h.ctx, 15*time.Second)
	defer cancel()
	if err := h.messenger.SendText(ctx, job.chat, text); err != nil {
		h.logger.Debug("away reply send failed")
	}
}

func randomAwayDelay() time.Duration {
	return time.Second + time.Duration(rand.Intn(2001))*time.Millisecond
}
