package plugin

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// ExecutionMode tells the router whether this invocation came from an explicit
// user command (e.g., !vv) or a passive/automatic event (e.g., auto-viewonce, antidelete).
type ExecutionMode string

const (
	ModeCommand ExecutionMode = "command"
	ModePassive ExecutionMode = "passive"
)

// ChatScope defines where a plugin is allowed to run automatically or in general.
// Common values: "all", "private", "group", "allowlist", "blocklist".
type ChatScope struct {
	Mode      string   `json:"mode"`       // "all", "private", "group", "allowlist", "blocklist"
	Targets   []string `json:"targets"`    // JIDs (e.g. "23480...@s.whatsapp.net", "12345@lid", or "120363...@g.us")
	AllowCmds bool     `json:"allow_cmds"` // If true, explicit commands work outside passive scope
}

// SettingField describes a configurable option so the Web UI and config store
// can render inputs and apply defaults dynamically per plugin.
type SettingField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Type        string `json:"type"` // "text", "number", "bool"
	Default     any    `json:"default"`
	Description string `json:"description"`
}

// AccountSettings holds per-account preferences passed into command execution.
type AccountSettings struct {
	AccountJID string `json:"account_jid"`
	BotName    string `json:"bot_name"`
	Prefix     string `json:"prefix"`
	OwnerOnly  bool   `json:"owner_only"`
}

// CommandContext carries runtime context into a plugin when invoked.
type CommandContext struct {
	Ctx        context.Context
	AccountJID string
	Client     *whatsmeow.Client
	Event      *events.Message
	Args       []string
	Mode       ExecutionMode
	Account    AccountSettings
	Settings   map[string]any
}

// React sends a reaction emoji to the incoming event message without blocking command flow.
func (c *CommandContext) React(emoji string) {
	if c == nil || c.Client == nil || c.Event == nil || !c.Client.IsConnected() {
		return
	}
	cleanEmoji := strings.TrimSpace(emoji)
	if cleanEmoji == "" {
		return
	}

	chatJID := c.Event.Info.Chat
	senderJID := c.Event.Info.Sender
	msgID := c.Event.Info.ID
	if chatJID.IsEmpty() || msgID == "" {
		return
	}

	baseCtx := c.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	go func() {
		reactCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 5*time.Second)
		defer cancel()
		_, _ = c.Client.SendMessage(reactCtx, chatJID, c.Client.BuildReaction(chatJID, senderJID, msgID, cleanEmoji))
	}()
}

// Plugin defines the standard contract every command/event plugin must implement.
type Plugin interface {
	Name() string
	Description() string
	Category() string
	Usage() string
	DefaultEnabled() bool
	DefaultScope() ChatScope
	Schema() []SettingField
	Execute(c *CommandContext) error
}

type Registry struct {
	mu      sync.RWMutex
	plugins map[string]Plugin
}

var globalRegistry = NewRegistry()

func NewRegistry() *Registry {
	return &Registry{
		plugins: make(map[string]Plugin),
	}
}

// DefaultRegistry returns the process-wide plugin registry populated via init().
func DefaultRegistry() *Registry {
	return globalRegistry
}

// Register adds a plugin to the global registry under its lowercase name.
func Register(p Plugin) {
	globalRegistry.Register(p)
}

func (r *Registry) Register(p Plugin) {
	if p == nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	if name == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.plugins[name] = p
}

// Get retrieves a plugin by command name.
func (r *Registry) Get(name string) (Plugin, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, false
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[key]
	return p, ok
}

// List returns all registered plugins sorted alphabetically by name.
func (r *Registry) List() []Plugin {
	r.mu.RLock()
	out := make([]Plugin, 0, len(r.plugins))
	for _, p := range r.plugins {
		out = append(out, p)
	}
	r.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name()) < strings.ToLower(out[j].Name())
	})
	return out
}

// DefaultMap extracts a fresh map of default setting values from a plugin's schema.
func DefaultMap(p Plugin) map[string]any {
	defaults := make(map[string]any)
	if p == nil {
		return defaults
	}
	for _, field := range p.Schema() {
		if field.Key != "" {
			defaults[field.Key] = field.Default
		}
	}
	return defaults
}

// AllowsChat checks whether a chat/sender JID matches the configured ChatScope.
// When mode is ModeCommand and scope.AllowCmds is true, explicit commands bypass
// passive chat-type or target restrictions.
func AllowsChat(scope ChatScope, mode ExecutionMode, chatJID, senderJID string, isGroup bool) bool {
	if mode == ModeCommand && scope.AllowCmds {
		return true
	}

	switch strings.ToLower(strings.TrimSpace(scope.Mode)) {
	case "", "all":
		return true
	case "private":
		return !isGroup
	case "group":
		return isGroup
	case "allowlist":
		return matchesAnyJID(scope.Targets, chatJID, senderJID)
	case "blocklist":
		return !matchesAnyJID(scope.Targets, chatJID, senderJID)
	default:
		return true
	}
}

func matchesAnyJID(targets []string, chatJID, senderJID string) bool {
	normChat := CanonicalUserJID(chatJID)
	normSender := CanonicalUserJID(senderJID)
	if normChat == "" && normSender == "" {
		return false
	}

	for _, t := range targets {
		target := CanonicalUserJID(t)
		if target == "" {
			continue
		}
		if (normChat != "" && target == normChat) || (normSender != "" && target == normSender) {
			return true
		}
	}
	return false
}
