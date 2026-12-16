package plugins

import (
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/0xProgress/wagopher/internal/plugin"
)

func init() {
	plugin.Register(&PingPlugin{})
}

type PingPlugin struct{}

func (p *PingPlugin) Name() string {
	return "ping"
}

func (p *PingPlugin) Description() string {
	return "Checks bot responsiveness(ms)."
}

func (p *PingPlugin) Category() string {
	return "utility"
}

func (p *PingPlugin) Usage() string {
	return "<prefix>ping [custom text]"
}

func (p *PingPlugin) DefaultEnabled() bool {
	return true
}

func (p *PingPlugin) DefaultScope() plugin.ChatScope {
	return plugin.ChatScope{
		Mode:      "all",
		Targets:   nil,
		AllowCmds: true,
	}
}

func (p *PingPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "reply_text",
			Label:       "Reply Text",
			Type:        "text",
			Default:     "Pong!",
			Description: "Base text sent back when ping is invoked.",
		},
		{
			Key:         "show_latency",
			Label:       "Include Latency",
			Type:        "bool",
			Default:     true,
			Description: "Appends elapsed execution time in milliseconds.",
		},
	}
}

func (p *PingPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Client == nil || c.Event == nil || c.Event.Info.Chat.IsEmpty() {
		return fmt.Errorf("ping: invalid command context")
	}

	start := time.Now()

	baseReply := "Pong!"
	if val, ok := c.Settings["reply_text"].(string); ok && strings.TrimSpace(val) != "" {
		baseReply = strings.TrimSpace(val)
	}
	if len(c.Args) > 0 {
		baseReply = strings.Join(c.Args, " ")
	}

	showLatency := true
	if val, ok := c.Settings["show_latency"].(bool); ok {
		showLatency = val
	}

	botName := strings.TrimSpace(c.Account.BotName)
	if botName == "" {
		botName = "Wagopher"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "*%s · Ping*\n", botName)
	fmt.Fprintf(&b, "> %s\n", baseReply)
	if showLatency {
		ms := max(time.Since(start).Milliseconds(), 1)
		fmt.Fprintf(&b, "_Latency:_ `%dms`", ms)
	}

	reply := b.String()
	_, err := c.Client.SendMessage(c.Ctx, c.Event.Info.Chat, &waE2E.Message{
		Conversation: new(reply),
	})
	return err
}
