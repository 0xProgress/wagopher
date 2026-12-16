package plugins

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"github.com/0xProgress/wagopher/internal/plugin"
)

const botVersion = "v0.1.0"

func init() {
	plugin.Register(&menuPlugin{})
	plugin.Register(&helpPlugin{})
}

type menuPlugin struct{}

func (p *menuPlugin) Name() string         { return "menu" }
func (p *menuPlugin) Description() string  { return "List commands by category" }
func (p *menuPlugin) Category() string     { return "general" }
func (p *menuPlugin) Usage() string        { return "menu" }
func (p *menuPlugin) DefaultEnabled() bool { return true }

func (p *menuPlugin) DefaultScope() plugin.ChatScope {
	return plugin.ChatScope{
		Mode:      "all",
		Targets:   nil,
		AllowCmds: true,
	}
}

func (p *menuPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "version",
			Label:       "Version Label",
			Type:        "text",
			Default:     botVersion,
			Description: "Version tag shown in the menu header.",
		},
		{
			Key:         "show_descriptions",
			Label:       "Show short descriptions",
			Type:        "bool",
			Default:     true,
			Description: "Include a one-line summary beside each command.",
		},
	}
}

func (p *menuPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand {
		return nil
	}
	showDesc := true
	if v, ok := c.Settings["show_descriptions"].(bool); ok {
		showDesc = v
	}
	version := botVersion
	if v, ok := c.Settings["version"].(string); ok && strings.TrimSpace(v) != "" {
		version = strings.TrimSpace(v)
	}
	return replyText(c, renderFullMenu(c, version, showDesc))
}

type helpPlugin struct{}

func (p *helpPlugin) Name() string         { return "help" }
func (p *helpPlugin) Description() string  { return "Show usage for a command" }
func (p *helpPlugin) Category() string     { return "general" }
func (p *helpPlugin) Usage() string        { return "help <command>" }
func (p *helpPlugin) DefaultEnabled() bool { return true }

func (p *helpPlugin) DefaultScope() plugin.ChatScope {
	return plugin.ChatScope{
		Mode:      "all",
		Targets:   nil,
		AllowCmds: true,
	}
}

func (p *helpPlugin) Schema() []plugin.SettingField {
	return nil
}

func (p *helpPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand {
		return nil
	}

	prefix := effectivePrefix(c)
	if len(c.Args) == 0 || strings.TrimSpace(c.Args[0]) == "" {
		return replyText(c, renderFullMenu(c, botVersion, true))
	}

	query := strings.ToLower(strings.TrimSpace(c.Args[0]))
	query = strings.TrimPrefix(query, prefix)

	target, ok := plugin.DefaultRegistry().Get(query)
	if !ok {
		return replyText(c, fmt.Sprintf("Unknown command `%s`. Use `%smenu` to list commands.", query, prefix))
	}

	usage := strings.TrimSpace(target.Usage())
	if usage == "" {
		usage = target.Name()
	}
	if !strings.HasPrefix(usage, prefix) {
		usage = prefix + usage
	}

	category := strings.TrimSpace(target.Category())
	if category == "" {
		category = "general"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "*%s%s* · `%s`\n", prefix, target.Name(), strings.ToLower(category))
	fmt.Fprintf(&b, "> %s\n\n", target.Description())
	fmt.Fprintf(&b, "*Usage*\n• `%s`", usage)

	if schema := target.Schema(); len(schema) > 0 {
		b.WriteString("\n\n*Settings*")
		for _, field := range schema {
			fmt.Fprintf(&b, "\n• `%s` (`%s`): %s", field.Key, field.Type, field.Description)
		}
	}

	return replyText(c, b.String())
}

func renderFullMenu(c *plugin.CommandContext, version string, showDesc bool) string {
	prefix := effectivePrefix(c)
	botName := "WAGOPHER"
	mode := "public"
	status := "offline"

	if c != nil {
		if name := strings.TrimSpace(c.Account.BotName); name != "" {
			botName = name
		}
		if c.Account.OwnerOnly {
			mode = "owner-only"
		}
		if c.Client != nil && c.Client.IsConnected() {
			status = "online"
		}
	}

	all := plugin.DefaultRegistry().List()
	grouped := make(map[string][]plugin.Plugin)
	for _, plg := range all {
		cat := strings.ToLower(strings.TrimSpace(plg.Category()))
		if cat == "" {
			cat = "general"
		}
		grouped[cat] = append(grouped[cat], plg)
	}

	categories := make([]string, 0, len(grouped))
	for cat := range grouped {
		categories = append(categories, cat)
	}
	sort.Slice(categories, func(i, j int) bool {
		if categories[i] == "general" {
			return true
		}
		if categories[j] == "general" {
			return false
		}
		return categories[i] < categories[j]
	})

	var b strings.Builder
	fmt.Fprintf(&b, "*%s* · `%s`\n", strings.ToUpper(botName), version)
	fmt.Fprintf(&b, "> Prefix: `%s` | Mode: `%s` | Status: `%s`\n", prefix, mode, status)

	for _, cat := range categories {
		fmt.Fprintf(&b, "\n*%s*\n", strings.ToUpper(cat))
		for _, plg := range grouped[cat] {
			desc := strings.TrimSpace(plg.Description())
			if showDesc && desc != "" {
				fmt.Fprintf(&b, "• `%s%s`: %s\n", prefix, plg.Name(), desc)
			} else {
				fmt.Fprintf(&b, "• `%s%s`\n", prefix, plg.Name())
			}
		}
	}

	fmt.Fprintf(&b, "\n_Tip: Use `%shelp <command>` for examples._", prefix)
	return b.String()
}

func effectivePrefix(c *plugin.CommandContext) string {
	if c != nil && strings.TrimSpace(c.Account.Prefix) != "" {
		return c.Account.Prefix
	}
	return "!"
}

func replyText(c *plugin.CommandContext, text string) error {
	if c == nil || c.Client == nil || c.Event == nil {
		return nil
	}
	sender := c.Event.Info.Sender.ToNonAD().String()
	return sendQuotedText(
		c.Ctx,
		c.Client,
		c.Event.Info.Chat,
		sender,
		c.Event.Info.ID,
		c.Event.Message,
		text,
	)
}

func sendQuotedText(
	ctx context.Context,
	client *whatsmeow.Client,
	chat types.JID,
	sender, stanzaID string,
	quoted *waE2E.Message,
	text string,
) error {
	if client == nil || chat.IsEmpty() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ctxInfo := &waE2E.ContextInfo{
		StanzaID:      new(stanzaID),
		QuotedMessage: quoted,
	}
	if strings.TrimSpace(sender) != "" {
		ctxInfo.Participant = new(sender)
	}

	msg := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        new(text),
			ContextInfo: ctxInfo,
		},
	}

	_, err := client.SendMessage(ctx, chat, msg)
	return err
}
