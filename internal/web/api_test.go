// SPDX-License-Identifier: AGPL-3.0-only

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/0xProgress/wagopher/internal/store/sqlite"
)

func TestAPIOTPLoginCSRFAndSettings(t *testing.T) {
	ctx := context.Background()
	settings, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	sender := &authTestSender{}
	auth, err := NewAuthManager(AuthOptions{
		AccountID: "owner", OwnerNumber: "2348012345678", Sender: sender,
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(APIOptions{
		Auth: auth, Settings: settings, Numbers: settings, AccountID: "owner",
		OwnerNumber: "2348012345678", CountryCode: "234", Linked: func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	requestCode := httptest.NewRequest(http.MethodPost, "/api/auth/request-code", strings.NewReader(`{"number":"2348012345678"}`))
	requestCode.RemoteAddr = "127.0.0.1:12345"
	requestCodeRecorder := httptest.NewRecorder()
	handler.ServeHTTP(requestCodeRecorder, requestCode)
	if requestCodeRecorder.Code != http.StatusOK ||
		!strings.Contains(requestCodeRecorder.Body.String(), "If this number is authorised") {
		t.Fatalf("request-code response = %d %s", requestCodeRecorder.Code, requestCodeRecorder.Body.String())
	}
	code := regexp.MustCompile(`code: ([0-9]{8}) `).FindStringSubmatch(sender.message)
	if len(code) != 2 {
		t.Fatalf("login code not delivered: %q", sender.message)
	}

	verifyBody, _ := json.Marshal(map[string]string{"number": "2348012345678", "code": code[1]})
	verify := httptest.NewRequest(http.MethodPost, "/api/auth/verify", bytes.NewReader(verifyBody))
	verify.RemoteAddr = "127.0.0.1:12345"
	verifyRecorder := httptest.NewRecorder()
	handler.ServeHTTP(verifyRecorder, verify)
	if verifyRecorder.Code != http.StatusOK {
		t.Fatalf("verify response = %d %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	var verifyResult struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(verifyRecorder.Body.Bytes(), &verifyResult); err != nil || verifyResult.CSRF == "" {
		t.Fatalf("missing CSRF token: %#v %v", verifyResult, err)
	}
	cookies := verifyRecorder.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly ||
		cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Secure {
		t.Fatalf("session cookie attributes = %#v", cookies)
	}

	withoutCSRF := httptest.NewRequest(http.MethodPut, "/api/settings/prefix", strings.NewReader(`{"value":"!"}`))
	withoutCSRF.AddCookie(cookies[0])
	withoutCSRF.RemoteAddr = "127.0.0.1:12345"
	withoutCSRFRecorder := httptest.NewRecorder()
	handler.ServeHTTP(withoutCSRFRecorder, withoutCSRF)
	if withoutCSRFRecorder.Code != http.StatusForbidden {
		t.Fatalf("write without CSRF status = %d", withoutCSRFRecorder.Code)
	}

	withCSRF := httptest.NewRequest(http.MethodPut, "/api/settings/prefix", strings.NewReader(`{"value":"!"}`))
	withCSRF.AddCookie(cookies[0])
	withCSRF.Header.Set("X-CSRF-Token", verifyResult.CSRF)
	withCSRF.RemoteAddr = "127.0.0.1:12345"
	withCSRFRecorder := httptest.NewRecorder()
	handler.ServeHTTP(withCSRFRecorder, withCSRF)
	if withCSRFRecorder.Code != http.StatusOK {
		t.Fatalf("valid CSRF update = %d %s", withCSRFRecorder.Code, withCSRFRecorder.Body.String())
	}
	if value, ok, err := settings.GetSetting(ctx, "owner", "prefix"); err != nil || !ok || value != "!" {
		t.Fatalf("setting did not update: %q %t %v", value, ok, err)
	}

	getStatus := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	getStatus.AddCookie(cookies[0])
	statusRecorder := httptest.NewRecorder()
	handler.ServeHTTP(statusRecorder, getStatus)
	if statusRecorder.Code != http.StatusOK ||
		statusRecorder.Header().Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(statusRecorder.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("status/security headers = %d %#v", statusRecorder.Code, statusRecorder.Header())
	}
}

func TestSetupSessionCanOnlyAccessSetupRoutes(t *testing.T) {
	settings, err := sqlite.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.EnsureDefaults(context.Background(), "owner"); err != nil {
		t.Fatal(err)
	}
	setupToken := strings.Repeat("a", 32)
	auth, err := NewAuthManager(AuthOptions{SetupToken: setupToken, Sender: &authTestSender{}})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(APIOptions{
		Auth: auth, Settings: settings, AccountID: "owner",
		Linked: func() bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	setup := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(`{"token":"`+setupToken+`"}`))
	setupRecorder := httptest.NewRecorder()
	handler.ServeHTTP(setupRecorder, setup)
	if setupRecorder.Code != http.StatusOK {
		t.Fatalf("setup redemption = %d %s", setupRecorder.Code, setupRecorder.Body.String())
	}
	cookie := setupRecorder.Result().Cookies()[0]
	var setupResult struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(setupRecorder.Body.Bytes(), &setupResult); err != nil {
		t.Fatal(err)
	}
	blocked := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	blocked.AddCookie(cookie)
	blockedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(blockedRecorder, blocked)
	if blockedRecorder.Code != http.StatusForbidden {
		t.Fatalf("setup session accessed logs: %d", blockedRecorder.Code)
	}
	allowed := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	allowed.AddCookie(cookie)
	allowedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(allowedRecorder, allowed)
	if allowedRecorder.Code != http.StatusOK {
		t.Fatalf("setup session could not read settings: %d", allowedRecorder.Code)
	}
}

func TestSetupSessionCanCreatePairingQRImageAndCannotUseLoginAPI(t *testing.T) {
	settings, err := sqlite.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	setupToken := strings.Repeat("q", 32)
	auth, err := NewAuthManager(AuthOptions{SetupToken: setupToken, Sender: &authTestSender{}})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(APIOptions{
		Auth: auth, Settings: settings, Linked: func() bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	setupRequest := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(`{"token":"`+setupToken+`"}`))
	setupRecorder := httptest.NewRecorder()
	handler.ServeHTTP(setupRecorder, setupRequest)
	if setupRecorder.Code != http.StatusOK {
		t.Fatalf("setup redemption = %d", setupRecorder.Code)
	}
	cookie := setupRecorder.Result().Cookies()[0]
	var setupResult struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(setupRecorder.Body.Bytes(), &setupResult); err != nil {
		t.Fatal(err)
	}
	qrRequest := httptest.NewRequest(http.MethodPost, "/api/pair/qr-image", strings.NewReader(`{"code":"devfake-test-code"}`))
	qrRequest.AddCookie(cookie)
	qrRequest.Header.Set("X-CSRF-Token", setupResult.CSRF)
	qrRecorder := httptest.NewRecorder()
	handler.ServeHTTP(qrRecorder, qrRequest)
	if qrRecorder.Code != http.StatusOK || qrRecorder.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("QR image response = %d, %s", qrRecorder.Code, qrRecorder.Header().Get("Content-Type"))
	}
	loginRequest := httptest.NewRequest(http.MethodPost, "/api/auth/request-code", strings.NewReader(`{"number":"2348012345678"}`))
	loginRecorder := httptest.NewRecorder()
	handler.ServeHTTP(loginRecorder, loginRequest)
	if loginRecorder.Code != http.StatusNotFound {
		t.Fatalf("login endpoint remained available during setup: %d", loginRecorder.Code)
	}
}

func TestUnauthorizedNumberReceivesSameRequestCodeResponse(t *testing.T) {
	settings, err := sqlite.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	sender := &authTestSender{}
	auth, err := NewAuthManager(AuthOptions{OwnerNumber: "2348012345678", Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(APIOptions{
		Auth: auth, Settings: settings, AccountID: "owner", OwnerNumber: "2348012345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	makeRequest := func(number string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/auth/request-code", strings.NewReader(`{"number":"`+number+`"}`))
		request.RemoteAddr = "127.0.0.1:2222"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	ownerResponse := makeRequest("2348012345678")
	otherResponse := makeRequest("2348012345679")
	if ownerResponse.Code != otherResponse.Code || ownerResponse.Body.String() != otherResponse.Body.String() {
		t.Fatalf("request responses differ: owner=%s other=%s", ownerResponse.Body.String(), otherResponse.Body.String())
	}
	if sender.message == "" {
		t.Fatal("authorized request did not send a code")
	}
}
