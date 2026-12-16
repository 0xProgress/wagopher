package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"rsc.io/qr"

	"github.com/0xProgress/wagopher/internal/plugin"
)

func init() {
	plugin.Register(&calcPlugin{})
	plugin.Register(&currencyPlugin{})
	plugin.Register(&timePlugin{})
	plugin.Register(&qrPlugin{})
	plugin.Register(&remindPlugin{})
}

func defaultUtilityScope() plugin.ChatScope {
	return plugin.ChatScope{
		Mode:      "all",
		Targets:   nil,
		AllowCmds: true,
	}
}

func settingInt(settings map[string]any, key string, fallback, minVal, maxVal int) int {
	val := fallback
	if settings != nil {
		switch v := settings[key].(type) {
		case int:
			val = v
		case int64:
			val = int(v)
		case float64:
			val = int(v)
		}
	}
	if val < minVal {
		val = minVal
	}
	if val > maxVal {
		val = maxVal
	}
	return val
}

// --- calc ---

type calcPlugin struct{}

func (p *calcPlugin) Name() string                   { return "calc" }
func (p *calcPlugin) Description() string            { return "Evaluate math expressions" }
func (p *calcPlugin) Category() string               { return "utilities" }
func (p *calcPlugin) Usage() string                  { return "calc <expression>" }
func (p *calcPlugin) DefaultEnabled() bool           { return true }
func (p *calcPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *calcPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "precision",
			Label:       "Decimal precision",
			Type:        "number",
			Default:     6,
			Description: "Maximum decimal places shown for non-integer results (0-12).",
		},
	}
}

func (p *calcPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand {
		return nil
	}
	expr := strings.TrimSpace(strings.Join(c.Args, " "))
	if expr == "" {
		prefix := effectivePrefix(c)
		return replyText(c, fmt.Sprintf("Usage: `%s%s`\nExample: `%scalc (12 + 8) * 3 / 2`", prefix, p.Usage(), prefix))
	}

	val, err := evalMathExpr(expr)
	if err != nil {
		return replyText(c, fmt.Sprintf("Math error: %v", err))
	}
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return replyText(c, "Math error: result is undefined or infinite.")
	}

	precision := settingInt(c.Settings, "precision", 6, 0, 12)
	formatted := formatCalcResult(val, precision)
	return replyText(c, fmt.Sprintf("*Expr:* `%s`\n*Result:* `%s`", expr, formatted))
}

func formatCalcResult(val float64, precision int) string {
	if math.Abs(val-math.Round(val)) < 1e-12 && math.Abs(val) < 1e15 {
		return fmt.Sprintf("%.0f", math.Round(val))
	}
	format := fmt.Sprintf("%%.%df", precision)
	out := fmt.Sprintf(format, val)
	out = strings.TrimRight(out, "0")
	out = strings.TrimRight(out, ".")
	if out == "" || out == "-0" {
		return "0"
	}
	return out
}

// Recursive-descent parser supporting +, -, *, /, ^, %, and parentheses.
type calcParser struct {
	input string
	pos   int
}

func evalMathExpr(expr string) (float64, error) {
	p := &calcParser{input: expr}
	res, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	if p.pos < len(p.input) {
		return 0, fmt.Errorf("unexpected character %q", p.input[p.pos])
	}
	return res, nil
}

func (p *calcParser) skipSpaces() {
	for p.pos < len(p.input) && unicode.IsSpace(rune(p.input[p.pos])) {
		p.pos++
	}
}

func (p *calcParser) parseExpr() (float64, error) {
	left, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		p.skipSpaces()
		if p.pos >= len(p.input) {
			break
		}
		op := p.input[p.pos]
		if op != '+' && op != '-' {
			break
		}
		p.pos++
		right, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
	}
	return left, nil
}

func (p *calcParser) parseTerm() (float64, error) {
	left, err := p.parsePower()
	if err != nil {
		return 0, err
	}
	for {
		p.skipSpaces()
		if p.pos >= len(p.input) {
			break
		}
		op := p.input[p.pos]
		if op != '*' && op != '/' && op != '%' {
			break
		}
		p.pos++
		right, err := p.parsePower()
		if err != nil {
			return 0, err
		}
		switch op {
		case '*':
			left *= right
		case '/':
			if right == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			left /= right
		case '%':
			if right == 0 {
				return 0, fmt.Errorf("modulo by zero")
			}
			left = math.Mod(left, right)
		}
	}
	return left, nil
}

func (p *calcParser) parsePower() (float64, error) {
	base, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	if p.pos < len(p.input) && p.input[p.pos] == '^' {
		p.pos++
		exp, err := p.parsePower()
		if err != nil {
			return 0, err
		}
		return math.Pow(base, exp), nil
	}
	return base, nil
}

func (p *calcParser) parseUnary() (float64, error) {
	p.skipSpaces()
	if p.pos < len(p.input) {
		switch p.input[p.pos] {
		case '+':
			p.pos++
			return p.parseUnary()
		case '-':
			p.pos++
			v, err := p.parseUnary()
			return -v, err
		}
	}
	return p.parsePrimary()
}

func (p *calcParser) parsePrimary() (float64, error) {
	p.skipSpaces()
	if p.pos >= len(p.input) {
		return 0, fmt.Errorf("unexpected end of expression")
	}

	if p.input[p.pos] == '(' {
		p.pos++
		val, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		p.skipSpaces()
		if p.pos >= len(p.input) || p.input[p.pos] != ')' {
			return 0, fmt.Errorf("missing closing parenthesis")
		}
		p.pos++
		return val, nil
	}

	start := p.pos
	hasDot := false
	for p.pos < len(p.input) {
		ch := p.input[p.pos]
		if ch >= '0' && ch <= '9' {
			p.pos++
		} else if ch == '.' && !hasDot {
			hasDot = true
			p.pos++
		} else if ch == '_' {
			p.pos++
		} else {
			break
		}
	}

	numStr := strings.ReplaceAll(p.input[start:p.pos], "_", "")
	if numStr == "" || numStr == "." {
		return 0, fmt.Errorf("expected number at position %d", start)
	}

	var val float64
	if _, err := fmt.Sscanf(numStr, "%f", &val); err != nil {
		return 0, fmt.Errorf("invalid number %q", numStr)
	}
	return val, nil
}

// --- currency ---

type currencyPlugin struct{}

func (p *currencyPlugin) Name() string                   { return "currency" }
func (p *currencyPlugin) Description() string            { return "Convert currencies" }
func (p *currencyPlugin) Category() string               { return "utilities" }
func (p *currencyPlugin) Usage() string                  { return "currency <amount> <FROM> <TO>" }
func (p *currencyPlugin) DefaultEnabled() bool           { return true }
func (p *currencyPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *currencyPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "default_target",
			Label:       "Default target currency",
			Type:        "text",
			Default:     "NGN",
			Description: "Target currency code when only <amount> <FROM> is given.",
		},
	}
}

type erAPIResponse struct {
	Result string             `json:"result"`
	Rates  map[string]float64 `json:"rates"`
}

func (p *currencyPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand {
		return nil
	}

	prefix := effectivePrefix(c)
	defaultTo := "NGN"
	if v, ok := c.Settings["default_target"].(string); ok && strings.TrimSpace(v) != "" {
		defaultTo = strings.ToUpper(strings.TrimSpace(v))
	}

	if len(c.Args) < 2 {
		return replyText(c, fmt.Sprintf("Usage: `%s%s`\nExample: `%scurrency 100 USD NGN`", prefix, p.Usage(), prefix))
	}

	amountStr := strings.ReplaceAll(strings.TrimSpace(c.Args[0]), ",", "")
	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount <= 0 {
		return replyText(c, "Enter a valid positive amount.")
	}

	fromCode := strings.ToUpper(strings.TrimSpace(c.Args[1]))
	toCode := defaultTo
	if len(c.Args) >= 3 && strings.TrimSpace(c.Args[2]) != "" {
		toCode = strings.ToUpper(strings.TrimSpace(c.Args[2]))
	}

	if fromCode == toCode {
		return replyText(c, fmt.Sprintf("*%s %s* = *%s %s*", formatCalcResult(amount, 4), fromCode, formatCalcResult(amount, 4), toCode))
	}

	rate, err := fetchExchangeRate(c, fromCode, toCode)
	if err != nil {
		return replyText(c, fmt.Sprintf("Currency lookup failed: %v", err))
	}

	converted := amount * rate
	return replyText(c, fmt.Sprintf(
		"*%.2f %s* → *%.2f %s*\n> Rate: `1 %s = %.4f %s`",
		amount, fromCode, converted, toCode, fromCode, rate, toCode,
	))
}

func fetchExchangeRate(c *plugin.CommandContext, from, to string) (float64, error) {
	url := fmt.Sprintf("https://open.er-api.com/v6/latest/%s", from)
	ctx := c.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var payload erAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, err
	}
	if payload.Result != "success" {
		return 0, fmt.Errorf("unsupported base currency %s", from)
	}

	rate, ok := payload.Rates[to]
	if !ok {
		return 0, fmt.Errorf("unsupported target currency %s", to)
	}
	return rate, nil
}

// --- time ---

type timePlugin struct{}

func (p *timePlugin) Name() string                   { return "time" }
func (p *timePlugin) Description() string            { return "Show time by city or timezone" }
func (p *timePlugin) Category() string               { return "utilities" }
func (p *timePlugin) Usage() string                  { return "time [city|timezone]" }
func (p *timePlugin) DefaultEnabled() bool           { return true }
func (p *timePlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *timePlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "default_zone",
			Label:       "Default timezone",
			Type:        "text",
			Default:     "Africa/Lagos",
			Description: "IANA timezone or city name used when no argument is given.",
		},
	}
}

var cityZoneAliases = map[string]string{
	"lagos":        "Africa/Lagos",
	"abuja":        "Africa/Lagos",
	"nigeria":      "Africa/Lagos",
	"wat":          "Africa/Lagos",
	"johannesburg": "Africa/Johannesburg",
	"joburg":       "Africa/Johannesburg",
	"capetown":     "Africa/Johannesburg",
	"cape town":    "Africa/Johannesburg",
	"south africa": "Africa/Johannesburg",
	"sast":         "Africa/Johannesburg",
	"london":       "Europe/London",
	"gmt":          "Europe/London",
	"utc":          "UTC",
	"new york":     "America/New_York",
	"nyc":          "America/New_York",
	"est":          "America/New_York",
	"los angeles":  "America/Los_Angeles",
	"la":           "America/Los_Angeles",
	"pst":          "America/Los_Angeles",
	"berlin":       "Europe/Berlin",
	"paris":        "Europe/Paris",
	"dubai":        "Asia/Dubai",
	"tokyo":        "Asia/Tokyo",
}

func (p *timePlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand {
		return nil
	}

	prefix := effectivePrefix(c)
	query := strings.TrimSpace(strings.Join(c.Args, " "))
	if query == "" {
		if v, ok := c.Settings["default_zone"].(string); ok && strings.TrimSpace(v) != "" {
			query = strings.TrimSpace(v)
		} else {
			query = "Africa/Lagos"
		}
	}

	loc, label, err := resolveTimeZone(query)
	if err != nil {
		return replyText(c, fmt.Sprintf("Unknown city or timezone `%s`.\nExample: `%stime Lagos` or `%stime Africa/Johannesburg`", query, prefix, prefix))
	}

	now := time.Now().In(loc)
	zoneAbbr, offsetSec := now.Zone()
	offsetHours := float64(offsetSec) / 3600.0
	sign := "+"
	if offsetHours < 0 {
		sign = ""
	}

	return replyText(c, fmt.Sprintf(
		"*%s*\n• Time: `%s`\n• Date: `%s`\n• Zone: `%s (%s%.1f UTC)`",
		label,
		now.Format("15:04:05 (03:04:05 PM)"),
		now.Format("Mon, 02 Jan 2006"),
		zoneAbbr,
		sign,
		offsetHours,
	))
}

func titleWords(s string) string {
	parts := strings.Fields(s)
	for i, part := range parts {
		runes := []rune(part)
		if len(runes) > 0 {
			runes[0] = unicode.ToUpper(runes[0])
			parts[i] = string(runes)
		}
	}
	return strings.Join(parts, " ")
}

func resolveTimeZone(input string) (*time.Location, string, error) {
	trimmed := strings.TrimSpace(input)
	lower := strings.ToLower(trimmed)

	if alias, ok := cityZoneAliases[lower]; ok {
		loc, err := time.LoadLocation(alias)
		if err == nil {
			return loc, fmt.Sprintf("%s · %s", titleWords(lower), alias), nil
		}
	}

	if loc, err := time.LoadLocation(trimmed); err == nil {
		return loc, loc.String(), nil
	}

	// Support fixed UTC/GMT offsets like UTC+1, UTC-5, GMT+2.
	for _, prefix := range []string{"utc", "gmt"} {
		if strings.HasPrefix(lower, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(lower, prefix))
			if rest == "" || rest == "+0" || rest == "-0" {
				return time.UTC, "UTC", nil
			}
			var hours int
			if _, err := fmt.Sscanf(rest, "%d", &hours); err == nil && hours >= -14 && hours <= 14 {
				return time.FixedZone(strings.ToUpper(trimmed), hours*3600), strings.ToUpper(trimmed), nil
			}
		}
	}

	return nil, "", fmt.Errorf("unknown timezone %q", input)
}

// --- qr ---

type qrPlugin struct{}

func (p *qrPlugin) Name() string                   { return "qr" }
func (p *qrPlugin) Description() string            { return "Generate a QR code" }
func (p *qrPlugin) Category() string               { return "utilities" }
func (p *qrPlugin) Usage() string                  { return "qr <text|url>" }
func (p *qrPlugin) DefaultEnabled() bool           { return true }
func (p *qrPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *qrPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "scale",
			Label:       "Module pixel size",
			Type:        "number",
			Default:     8,
			Description: "Pixel size per QR module (4-16).",
		},
	}
}

func (p *qrPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	prefix := effectivePrefix(c)
	payload := strings.TrimSpace(strings.Join(c.Args, " "))
	if payload == "" {
		return replyText(c, fmt.Sprintf("Usage: `%s%s`\nExample: `%sqr https://example.com`", prefix, p.Usage(), prefix))
	}
	if len(payload) > 1200 {
		return replyText(c, "Input is too long for a QR code (max 1200 characters).")
	}

	scale := settingInt(c.Settings, "scale", 8, 4, 16)

	code, err := qr.Encode(payload, qr.M)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to encode QR code: %v", err))
	}

	pngBytes, err := renderQRPNG(code, scale, 4)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to render QR PNG: %v", err))
	}

	up, err := c.Client.Upload(c.Ctx, pngBytes, whatsmeow.MediaImage)
	if err != nil {
		return replyText(c, fmt.Sprintf("Failed to upload QR image: %v", err))
	}

	caption := fmt.Sprintf("*QR Code*\n> `%s`", truncateText(payload, 140))
	sender := c.Event.Info.Sender.ToNonAD().String()

	msg := &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{
			Caption:       new(caption),
			Mimetype:      new("image/png"),
			URL:           new(up.URL),
			DirectPath:    new(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    new(uint64(len(pngBytes))),
			ContextInfo: &waE2E.ContextInfo{
				StanzaID:      new(c.Event.Info.ID),
				Participant:   new(sender),
				QuotedMessage: c.Event.Message,
			},
		},
	}

	_, err = c.Client.SendMessage(c.Ctx, c.Event.Info.Chat, msg)
	return err
}

func renderQRPNG(code *qr.Code, scale, quietModules int) ([]byte, error) {
	n := code.Size
	totalModules := n + quietModules*2
	size := totalModules * scale

	img := image.NewRGBA(image.Rect(0, 0, size, size))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 15, G: 18, B: 24, A: 255}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetRGBA(x, y, white)
		}
	}

	for my := 0; my < n; my++ {
		for mx := 0; mx < n; mx++ {
			if code.Black(mx, my) {
				px0 := (mx + quietModules) * scale
				py0 := (my + quietModules) * scale
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						img.SetRGBA(px0+dx, py0+dy, black)
					}
				}
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func truncateText(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

// --- remind ---

type remindPlugin struct{}

func (p *remindPlugin) Name() string                   { return "remind" }
func (p *remindPlugin) Description() string            { return "Schedule a reminder" }
func (p *remindPlugin) Category() string               { return "utilities" }
func (p *remindPlugin) Usage() string                  { return "remind <duration> <message>" }
func (p *remindPlugin) DefaultEnabled() bool           { return true }
func (p *remindPlugin) DefaultScope() plugin.ChatScope { return defaultUtilityScope() }

func (p *remindPlugin) Schema() []plugin.SettingField {
	return []plugin.SettingField{
		{
			Key:         "max_minutes",
			Label:       "Maximum reminder duration (minutes)",
			Type:        "number",
			Default:     1440,
			Description: "Upper limit for scheduled reminder durations in minutes (default 24h).",
		},
	}
}

func (p *remindPlugin) Execute(c *plugin.CommandContext) error {
	if c == nil || c.Mode != plugin.ModeCommand || c.Client == nil || c.Event == nil {
		return nil
	}

	prefix := effectivePrefix(c)
	if len(c.Args) < 2 {
		return replyText(c, fmt.Sprintf("Usage: `%s%s`\nExample: `%sremind 10m Check build`", prefix, p.Usage(), prefix))
	}

	dur, err := parseReminderDuration(c.Args[0])
	if err != nil || dur <= 0 {
		return replyText(c, "Invalid duration. Use formats like `30s`, `10m`, `2h`, or `1d`.")
	}

	maxMin := settingInt(c.Settings, "max_minutes", 1440, 1, 10080)
	if maxMin > 0 && dur > time.Duration(maxMin)*time.Minute {
		return replyText(c, fmt.Sprintf("Duration exceeds max limit of %d minutes.", maxMin))
	}

	message := strings.TrimSpace(strings.Join(c.Args[1:], " "))
	targetAt := time.Now().Add(dur)

	if err := replyText(c, fmt.Sprintf("Reminder set for *%s* (`%s`): %s", dur.Round(time.Second), targetAt.Format("15:04:05"), message)); err != nil {
		return err
	}

	// Copy needed fields and detach from c.Ctx because manager.go cancels c.Ctx when Execute returns.
	client := c.Client
	chatJID := c.Event.Info.Chat
	senderStr := c.Event.Info.Sender.ToNonAD().String()
	stanzaID := c.Event.Info.ID
	quotedMsg := c.Event.Message

	go func() {
		timer := time.NewTimer(dur)
		defer timer.Stop()

		<-timer.C

		sendCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = sendQuotedText(sendCtx, client, chatJID, senderStr, stanzaID, quotedMsg, fmt.Sprintf("*Reminder:* %s", message))
	}()

	return nil
}

func parseReminderDuration(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if numStr, ok := strings.CutSuffix(s, "d"); ok {
		var days float64
		if _, err := fmt.Sscanf(numStr, "%f", &days); err == nil && days > 0 {
			return time.Duration(days * float64(24*time.Hour)), nil
		}
	}
	return time.ParseDuration(s)
}
