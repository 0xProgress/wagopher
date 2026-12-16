package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const MaxSafeDownloadBytes int64 = 16 * 1024 * 1024

func CanonicalUserJID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if jid, err := types.ParseJID(s); err == nil && !jid.IsEmpty() {
		return jid.ToNonAD().String()
	}
	return s
}

func ResolveIdentitySet(ctx context.Context, client *whatsmeow.Client, rawJID string, altJID string) map[string]struct{} {
	out := make(map[string]struct{}, 4)
	add := func(val string) {
		c := CanonicalUserJID(val)
		if c != "" {
			out[c] = struct{}{}
		}
	}

	add(rawJID)
	add(altJID)

	if ctx == nil {
		ctx = context.Background()
	}

	for _, cand := range []string{rawJID, altJID} {
		jid, err := types.ParseJID(strings.TrimSpace(cand))
		if err != nil || jid.IsEmpty() || client == nil || client.Store == nil || client.Store.LIDs == nil {
			continue
		}
		nonAD := jid.ToNonAD()
		switch nonAD.Server {
		case types.HiddenUserServer:
			if pn, pnErr := client.Store.LIDs.GetPNForLID(ctx, nonAD); pnErr == nil && !pn.IsEmpty() {
				add(pn.ToNonAD().String())
			}
		case types.DefaultUserServer:
			if lid, lidErr := client.Store.LIDs.GetLIDForPN(ctx, nonAD); lidErr == nil && !lid.IsEmpty() {
				add(lid.ToNonAD().String())
			}
		}
	}

	return out
}

func MatchesAnyIdentity(set map[string]struct{}, candidates ...string) bool {
	if len(set) == 0 {
		return false
	}
	for _, c := range candidates {
		norm := CanonicalUserJID(c)
		if norm == "" {
			continue
		}
		if _, ok := set[norm]; ok {
			return true
		}
	}
	return false
}

func IsSelfChat(ctx context.Context, client *whatsmeow.Client, msg *events.Message) bool {
	if msg == nil || client == nil || client.Store == nil {
		return false
	}

	var primaryJID string
	if client.Store.ID != nil && !client.Store.ID.IsEmpty() {
		primaryJID = client.Store.ID.ToNonAD().String()
	}

	var lidJID string
	if !client.Store.LID.IsEmpty() {
		lidJID = client.Store.LID.ToNonAD().String()
	}

	selfSet := ResolveIdentitySet(ctx, client, primaryJID, lidJID)
	if lidJID != "" {
		selfSet[lidJID] = struct{}{}
	}
	return MatchesAnyIdentity(selfSet, msg.Info.Chat.ToNonAD().String())
}

func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

func ValidateSafeURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("only http and https schemes are allowed")
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return nil, errors.New("blocked host")
	}
	if ip := net.ParseIP(host); ip != nil && IsBlockedIP(ip) {
		return nil, errors.New("blocked ip address")
	}
	return u, nil
}

func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if ip := net.ParseIP(host); ip != nil {
				if IsBlockedIP(ip) {
					return nil, errors.New("blocked destination ip")
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("resolve host failed: %w", err)
			}
			for _, ipAddr := range ips {
				if !IsBlockedIP(ipAddr.IP) {
					return dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				}
			}
			return nil, errors.New("all resolved addresses are blocked")
		},
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errors.New("too many redirects")
			}
			if _, err := ValidateSafeURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

func ReadLimitedBytes(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxSafeDownloadBytes
	}
	lr := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds %d byte limit", maxBytes)
	}
	return data, nil
}

func SafeChatError(userFacing string, err error) string {
	if err == nil {
		return userFacing
	}
	return userFacing
}

// ExtractStrictViewOnce returns the inner message only when explicitly wrapped
// as a view-once message. Standard non-view-once media returns nil.
func ExtractStrictViewOnce(msg *events.Message) *waE2E.Message {
	if msg == nil || msg.Message == nil {
		return nil
	}
	m := msg.Message
	if vo := m.GetViewOnceMessage(); vo != nil && vo.GetMessage() != nil {
		return vo.GetMessage()
	}
	if vo2 := m.GetViewOnceMessageV2(); vo2 != nil && vo2.GetMessage() != nil {
		return vo2.GetMessage()
	}
	if vo2Ext := m.GetViewOnceMessageV2Extension(); vo2Ext != nil && vo2Ext.GetMessage() != nil {
		return vo2Ext.GetMessage()
	}
	return nil
}

// ShouldForwardViewOnceOnReaction enforces an explicit trigger emoji rather than
// forwarding cached media on arbitrary reactions.
func ShouldForwardViewOnceOnReaction(reactionText string, triggerEmoji string) bool {
	clean := strings.TrimSpace(reactionText)
	if triggerEmoji == "" {
		triggerEmoji = "📥"
	}
	return clean != "" && clean == triggerEmoji
}
