// SPDX-License-Identifier: AGPL-3.0-only

package web

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type authTestSender struct {
	to      types.JID
	message string
}

func (s *authTestSender) SendText(_ context.Context, to types.JID, message string) error {
	s.to, s.message = to, message
	return nil
}

func TestPrepareSetupTokenPersistsOnlyHash(t *testing.T) {
	token, path, err := PrepareSetupToken(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < 24 {
		t.Fatalf("generated token too short: %d", len(token))
	}
	hash, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(hash) == token || len(hash) != 64 {
		t.Fatalf("persisted setup value is not a SHA-256 hash: %q", hash)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("setup hash permissions = %o", info.Mode().Perm())
	}
}

func TestSetupTokenHashCanBeLoadedWithoutPlaintext(t *testing.T) {
	dir := t.TempDir()
	token, path, err := PrepareSetupToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	hash, loadedPath, err := LoadSetupTokenHash(dir)
	if err != nil || loadedPath != path {
		t.Fatalf("load setup hash = %q, %v", loadedPath, err)
	}
	manager, err := NewAuthManager(AuthOptions{
		SetupTokenHash: hash, HasSetupHash: true, SetupTokenPath: path, Sender: &authTestSender{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !manager.HasValidSetupToken(token) {
		t.Fatal("loaded setup hash did not validate the token")
	}
	if _, _, _, err := manager.RedeemSetupToken(token, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("setup hash remained after redemption: %v", err)
	}
}

func TestLoginCodeIsSingleUseAndCreatesSession(t *testing.T) {
	sender := &authTestSender{}
	manager, err := NewAuthManager(AuthOptions{
		OwnerNumber: "2348012345678", ProjectName: "wagopher", Sender: sender,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.RequestCode(context.Background(), "127.0.0.1", "2348012345678"); err != nil {
		t.Fatal(err)
	}
	if sender.to.String() != "2348012345678@s.whatsapp.net" {
		t.Fatalf("code recipient = %s", sender.to)
	}
	match := regexp.MustCompile(`code: ([0-9]{8}) `).FindStringSubmatch(sender.message)
	if len(match) != 2 {
		t.Fatalf("message did not contain an 8-digit code: %q", sender.message)
	}
	rawToken, csrf, expires, err := manager.VerifyCode("2348012345678", match[1], false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rawToken) < 40 || csrf == "" || !expires.After(time.Now()) {
		t.Fatalf("invalid session result: token=%d csrf=%t expires=%v", len(rawToken), csrf != "", expires)
	}
	if _, _, valid, setup := manager.Session(rawToken); !valid || setup {
		t.Fatalf("regular session status valid=%t setup=%t", valid, setup)
	}
	if _, _, _, err := manager.VerifyCode("2348012345678", match[1], false); err == nil {
		t.Fatal("login code was accepted more than once")
	}
}

func TestConsoleRecoveryCodeIsSingleUseAndTenMinutes(t *testing.T) {
	manager, err := NewAuthManager(AuthOptions{
		OwnerNumber: "2348012345678", Sender: &authTestSender{},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, expires, err := manager.IssueRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9]{8}$`).MatchString(code) || time.Until(expires) > 10*time.Minute {
		t.Fatalf("recovery code or expiry invalid: %q, %s", code, expires)
	}
	if _, _, _, err := manager.VerifyCode("2348012345678", code, false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := manager.VerifyCode("2348012345678", code, false); err == nil {
		t.Fatal("recovery code was accepted more than once")
	}
}

func TestWrongCodeAttemptsInvalidateChallenge(t *testing.T) {
	sender := &authTestSender{}
	manager, err := NewAuthManager(AuthOptions{OwnerNumber: "2348012345678", Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = manager.RequestCode(context.Background(), "127.0.0.1", "2348012345678")
	for attempt := 0; attempt < maxCodeAttempts; attempt++ {
		if _, _, _, err := manager.VerifyCode("2348012345678", "00000000", false); err == nil {
			t.Fatalf("wrong code attempt %d unexpectedly succeeded", attempt+1)
		}
	}
	if len(manager.codes) != 0 {
		t.Fatal("challenge remained after maximum wrong attempts")
	}
}

func TestUnauthorizedLoginHasGenericResponseAndNoMessage(t *testing.T) {
	sender := &authTestSender{}
	manager, err := NewAuthManager(AuthOptions{OwnerNumber: "2348012345678", Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	_, err = manager.RequestCode(context.Background(), "127.0.0.1", "2348012345679")
	if err != nil {
		t.Fatal(err)
	}
	if sender.message != "" {
		t.Fatal("login code sent to an unauthorized number")
	}
}

func TestSetupTokenRedeemIsSingleUseAndSessionCanPromote(t *testing.T) {
	token, path, err := PrepareSetupToken(t.TempDir(), strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewAuthManager(AuthOptions{
		SetupToken: token, SetupTokenPath: path, Sender: &authTestSender{},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _, err := manager.RedeemSetupToken(token, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, valid, setup := manager.Session(raw); !valid || !setup {
		t.Fatalf("setup session status valid=%t setup=%t", valid, setup)
	}
	manager.PromoteSetupSessions()
	if _, _, valid, setup := manager.Session(raw); !valid || setup {
		t.Fatalf("promoted session status valid=%t setup=%t", valid, setup)
	}
	if _, _, _, err := manager.RedeemSetupToken(token, false); err == nil {
		t.Fatal("setup token was accepted more than once")
	}
	manager.InvalidateSetupToken()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("setup hash still exists after invalidation: %v", err)
	}
}

func TestAuthRateLimitsCodeRequests(t *testing.T) {
	sender := &authTestSender{}
	manager, err := NewAuthManager(AuthOptions{OwnerNumber: "2348012345678", Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := manager.RequestCode(context.Background(), "127.0.0.1", "2348012345678"); err != nil {
			t.Fatal(err)
		}
	}
	retry, err := manager.RequestCode(context.Background(), "127.0.0.1", "2348012345678")
	if err != nil || retry < 14*time.Minute || retry > 15*time.Minute {
		t.Fatalf("rate limit retry = %v, %v", retry, err)
	}
}

func TestSetupTokenFileStaysUnderDataDirectory(t *testing.T) {
	root := t.TempDir()
	_, path, err := PrepareSetupToken(root, filepath.Base(root)+strings.Repeat("x", 24))
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(relative, "..") {
		t.Fatalf("setup token hash escaped data directory: %q, %v", relative, err)
	}
}
