package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const testServiceURL = "https://context-service.example.com"

// fakeOIDC is an issuer with discovery, device authorization, and a scripted token endpoint.
type fakeOIDC struct {
	*httptest.Server
	mu        sync.Mutex
	replies   []map[string]any // device-code token replies, in order
	refreshed []string         // refresh tokens presented
	refresh   map[string]any   // refresh grant reply
	forms     []map[string]string

	deviceForm   map[string]string
	audienceSent bool

	revoked      []string
	revokeStatus int
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	fake := &fakeOIDC{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                        fake.URL,
			"device_authorization_endpoint": fake.URL + "/device",
			"token_endpoint":                fake.URL + "/token",
			"revocation_endpoint":           fake.URL + "/revoke",
		})
	})
	mux.HandleFunc("/device", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fake.mu.Lock()
		fake.deviceForm = map[string]string{"scope": r.Form.Get("scope"), "audience": r.Form.Get("audience")}
		_, fake.audienceSent = r.Form["audience"]
		fake.mu.Unlock()
		if r.Form.Get("client_id") != "contextctl" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code":               "device-123",
			"user_code":                 "ABCD-EFGH",
			"verification_uri":          fake.URL + "/activate",
			"verification_uri_complete": fake.URL + "/activate?user_code=ABCD-EFGH",
			"expires_in":                600,
			"interval":                  5,
		})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.revoked = append(fake.revoked, r.Form.Get("token")+"|"+r.Form.Get("token_type_hint")+"|"+r.Form.Get("client_id"))
		if fake.revokeStatus != 0 {
			w.WriteHeader(fake.revokeStatus)
		}
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		form := map[string]string{}
		for key := range r.Form {
			form[key] = r.Form.Get(key)
		}
		fake.forms = append(fake.forms, form)
		switch r.Form.Get("grant_type") {
		case deviceCodeGrant:
			if r.Form.Get("device_code") != "device-123" || len(fake.replies) == 0 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
				return
			}
			reply := fake.replies[0]
			fake.replies = fake.replies[1:]
			status := http.StatusOK
			if reply["error"] != nil {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, reply)
		case "refresh_token":
			fake.refreshed = append(fake.refreshed, r.Form.Get("refresh_token"))
			status := http.StatusOK
			if fake.refresh["error"] != nil {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, fake.refresh)
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		}
	})
	fake.Server = httptest.NewServer(mux)
	t.Cleanup(fake.Close)
	return fake
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fakeJWT(claims map[string]any) string {
	payload, _ := json.Marshal(claims)
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"none"}`)) + "." + encode(payload) + ".sig"
}

// useTestConfigDir points the token cache at a temporary directory and stubs sleeping and the
// browser. It returns the recorded sleep intervals and opened URLs.
func useTestConfigDir(t *testing.T) (*[]time.Duration, *[]string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("CS_TOKEN", "")
	var sleeps []time.Duration
	var opened []string
	previousSleep, previousOpen := sleepContext, openBrowser
	sleepContext = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	openBrowser = func(target string) error { opened = append(opened, target); return nil }
	t.Cleanup(func() { sleepContext, openBrowser = previousSleep, previousOpen })
	return &sleeps, &opened
}

func TestDeviceLoginPollsUntilApproved(t *testing.T) {
	sleeps, opened := useTestConfigDir(t)
	fake := newFakeOIDC(t)
	access := fakeJWT(map[string]any{"preferred_username": "ada", "aud": []string{"context-service"}})
	fake.replies = []map[string]any{
		{"error": "authorization_pending"},
		{"error": "slow_down"},
		{"error": "authorization_pending"},
		{"access_token": access, "refresh_token": "refresh-1", "expires_in": 300, "token_type": "Bearer"},
	}

	var prompt bytes.Buffer
	cache, err := deviceLogin(context.Background(), &prompt, deviceLoginOptions{Issuer: fake.URL, ClientID: "contextctl", Scope: "openid", Browser: true})
	if err != nil {
		t.Fatal(err)
	}
	if cache.AccessToken != access || cache.RefreshToken != "refresh-1" || cache.Issuer != fake.URL || cache.ClientID != "contextctl" {
		t.Fatalf("unexpected cache: %+v", cache)
	}
	if remaining := time.Until(cache.Expiry); remaining < 290*time.Second || remaining > 300*time.Second {
		t.Fatalf("expiry in %s, want about 300s", remaining)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second}
	if len(*sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", *sleeps, want)
	}
	for i := range want {
		if (*sleeps)[i] != want[i] {
			t.Fatalf("sleeps = %v, want %v", *sleeps, want)
		}
	}
	if len(*opened) != 1 || !strings.HasSuffix((*opened)[0], "/activate?user_code=ABCD-EFGH") {
		t.Fatalf("opened = %v", *opened)
	}
	text := prompt.String()
	if !strings.Contains(text, fake.URL+"/activate") || !strings.Contains(text, "ABCD-EFGH") {
		t.Fatalf("prompt missing URL or code:\n%s", text)
	}
	if strings.Contains(text, access) || strings.Contains(text, "refresh-1") {
		t.Fatalf("prompt printed a token:\n%s", text)
	}
	for _, form := range fake.forms {
		if form["client_id"] != "contextctl" || form["device_code"] != "device-123" {
			t.Fatalf("unexpected token request: %v", form)
		}
	}
}

func TestDeviceLoginSendsScopeAndAudience(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	fake.replies = []map[string]any{{"access_token": "a", "expires_in": 60}}
	t.Setenv("CS_OIDC_AUDIENCE", "https://api.example.com")
	t.Setenv("CS_OIDC_SCOPE", "openid offline_access")
	captureStdout(t, func() {
		if err := run([]string{"login", "--issuer", fake.URL, "--no-browser"}); err != nil {
			t.Fatal(err)
		}
	})
	if fake.deviceForm["audience"] != "https://api.example.com" || fake.deviceForm["scope"] != "openid offline_access" {
		t.Fatalf("device request = %v", fake.deviceForm)
	}

	fake.replies = []map[string]any{{"access_token": "a", "expires_in": 60}}
	if _, err := deviceLogin(context.Background(), &bytes.Buffer{}, deviceLoginOptions{Issuer: fake.URL, ClientID: "contextctl", Scope: "openid"}); err != nil {
		t.Fatal(err)
	}
	if fake.audienceSent {
		t.Fatal("audience sent when none was configured")
	}
}

func TestDeviceLoginNoBrowser(t *testing.T) {
	_, opened := useTestConfigDir(t)
	fake := newFakeOIDC(t)
	fake.replies = []map[string]any{{"access_token": "a", "expires_in": 60}}
	if _, err := deviceLogin(context.Background(), &bytes.Buffer{}, deviceLoginOptions{Issuer: fake.URL, ClientID: "contextctl", Scope: "openid", Browser: false}); err != nil {
		t.Fatal(err)
	}
	if len(*opened) != 0 {
		t.Fatalf("browser opened with --no-browser: %v", *opened)
	}
}

func TestDeviceLoginFailures(t *testing.T) {
	for _, test := range []struct {
		reply map[string]any
		want  string
	}{
		{map[string]any{"error": "access_denied"}, "denied"},
		{map[string]any{"error": "expired_token"}, "expired"},
		{map[string]any{"error": "invalid_client", "error_description": "bad client"}, "bad client"},
	} {
		useTestConfigDir(t)
		fake := newFakeOIDC(t)
		fake.replies = []map[string]any{{"error": "authorization_pending"}, test.reply}
		_, err := deviceLogin(context.Background(), &bytes.Buffer{}, deviceLoginOptions{Issuer: fake.URL, ClientID: "contextctl", Scope: "openid", Browser: false})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%v: error = %v, want %q", test.reply, err, test.want)
		}
	}
}

func TestDeviceLoginRejectsUnknownClient(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	_, err := deviceLogin(context.Background(), &bytes.Buffer{}, deviceLoginOptions{Issuer: fake.URL, ClientID: "other", Scope: "openid", Browser: false})
	if err == nil || !strings.Contains(err.Error(), `client "other"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestDiscoveryRejectsIssuerMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"issuer": "https://elsewhere.example", "token_endpoint": "x"})
	}))
	defer server.Close()
	if _, err := discoverOIDC(context.Background(), server.URL); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoginCommandWritesPrivateCache(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	access := fakeJWT(map[string]any{"preferred_username": "ada"})
	fake.replies = []map[string]any{{"access_token": access, "refresh_token": "refresh-1", "expires_in": 300}}

	output := captureStdout(t, func() {
		if err := run([]string{"login", "--issuer", fake.URL + "/", "--no-browser"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(output, "Signed in as ada") || strings.Contains(output, access) || strings.Contains(output, "refresh-1") {
		t.Fatalf("login output = %q", output)
	}
	path, err := tokenCachePath()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %v, want 0600", info.Mode().Perm())
	}
	cache, err := loadTokenCache()
	if err != nil {
		t.Fatal(err)
	}
	if cache.AccessToken != access || cache.RefreshToken != "refresh-1" || cache.Issuer != fake.URL {
		t.Fatalf("cache = %+v", cache)
	}

	output = captureStdout(t, func() {
		if err := run([]string{"logout"}); err != nil {
			t.Fatal(err)
		}
	})
	if output != "Signed out.\n" {
		t.Fatalf("logout output = %q", output)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache still present: %v", err)
	}
	output = captureStdout(t, func() {
		if err := run([]string{"logout"}); err != nil {
			t.Fatal(err)
		}
	})
	if output != "Not signed in.\n" {
		t.Fatalf("second logout output = %q", output)
	}
}

func TestLoginRequiresIssuer(t *testing.T) {
	useTestConfigDir(t)
	t.Setenv("CS_OIDC_ISSUER", "")
	if err := run([]string{"login"}); err == nil || !strings.Contains(err.Error(), "CS_OIDC_ISSUER") {
		t.Fatalf("error = %v", err)
	}
}

func TestCachedTokenValidWithoutNetwork(t *testing.T) {
	useTestConfigDir(t)
	if _, err := saveTokenCache(tokenCache{
		Issuer: "http://127.0.0.1:1", ClientID: "contextctl",
		AccessToken: "still-good", RefreshToken: "r", Expiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	token, err := cachedToken(context.Background(), testServiceURL)
	if err != nil || token != "still-good" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
}

func TestCachedTokenNotSignedIn(t *testing.T) {
	useTestConfigDir(t)
	token, err := cachedToken(context.Background(), testServiceURL)
	if err != nil || token != "" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
}

func TestCachedTokenRefreshesWhenExpired(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	fake.refresh = map[string]any{"access_token": "fresh", "expires_in": 300}
	if _, err := saveTokenCache(tokenCache{
		Issuer: fake.URL, ClientID: "contextctl",
		AccessToken: "stale", RefreshToken: "refresh-1", Expiry: time.Now().Add(10 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	token, err := cachedToken(context.Background(), testServiceURL)
	if err != nil || token != "fresh" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
	if len(fake.refreshed) != 1 || fake.refreshed[0] != "refresh-1" {
		t.Fatalf("refresh requests = %v", fake.refreshed)
	}
	cache, err := loadTokenCache()
	if err != nil {
		t.Fatal(err)
	}
	if cache.AccessToken != "fresh" || cache.RefreshToken != "refresh-1" || time.Until(cache.Expiry) < 290*time.Second {
		t.Fatalf("cache after refresh = %+v", cache)
	}
	// The refreshed token is now used without another refresh.
	if token, _ := cachedToken(context.Background(), testServiceURL); token != "fresh" || len(fake.refreshed) != 1 {
		t.Fatalf("second call token = %q, refreshes = %d", token, len(fake.refreshed))
	}
}

func TestCachedTokenRefreshFailureAsksToSignIn(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	fake.refresh = map[string]any{"error": "invalid_grant", "error_description": "Session not active"}
	if _, err := saveTokenCache(tokenCache{
		Issuer: fake.URL, ClientID: "contextctl",
		AccessToken: "stale", RefreshToken: "refresh-1", Expiry: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	_, err := cachedToken(context.Background(), testServiceURL)
	if err == nil || !strings.Contains(err.Error(), "contextctl login") || strings.Contains(err.Error(), "refresh-1") {
		t.Fatalf("error = %v", err)
	}
}

func TestCommandsSendCachedTokenAndCSTokenOverrides(t *testing.T) {
	useTestConfigDir(t)
	if _, err := saveTokenCache(tokenCache{
		Issuer: "http://127.0.0.1:1", ClientID: "contextctl",
		AccessToken: "cached-token", Expiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	var authorization, legacy string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization, legacy = r.Header.Get("Authorization"), r.Header.Get("X-SH-Auth")
	}))
	defer server.Close()
	t.Setenv("CS_URL", server.URL)

	captureStdout(t, func() {
		if err := run([]string{"health"}); err != nil {
			t.Fatal(err)
		}
	})
	if authorization != "Bearer cached-token" || legacy != "" {
		t.Fatalf("cached: Authorization = %q, X-SH-Auth = %q", authorization, legacy)
	}

	t.Setenv("CS_TOKEN", "env-token")
	captureStdout(t, func() {
		if err := run([]string{"health"}); err != nil {
			t.Fatal(err)
		}
	})
	if authorization != "" || legacy != "env-token" {
		t.Fatalf("plain CS_TOKEN: Authorization = %q, X-SH-Auth = %q", authorization, legacy)
	}

	envJWT := fakeJWT(map[string]any{"sub": "ada"})
	t.Setenv("CS_TOKEN", envJWT)
	captureStdout(t, func() {
		if err := run([]string{"health"}); err != nil {
			t.Fatal(err)
		}
	})
	if authorization != "Bearer "+envJWT || legacy != envJWT {
		t.Fatalf("JWT CS_TOKEN: Authorization = %q, X-SH-Auth = %q", authorization, legacy)
	}
}

func TestLoginBindsCacheToServiceURL(t *testing.T) {
	useTestConfigDir(t)
	fake := newFakeOIDC(t)
	fake.replies = []map[string]any{{"access_token": "bound", "refresh_token": "r", "expires_in": 300}}
	t.Setenv("CS_URL", testServiceURL+"/")
	captureStdout(t, func() {
		if err := run([]string{"login", "--issuer", fake.URL, "--no-browser"}); err != nil {
			t.Fatal(err)
		}
	})
	cache, err := loadTokenCache()
	if err != nil || cache.ServiceURL != testServiceURL {
		t.Fatalf("cache service URL = %q, err = %v", cache.ServiceURL, err)
	}
	if token, err := cachedToken(context.Background(), testServiceURL+"/"); err != nil || token != "bound" {
		t.Fatalf("same service: token = %q, err = %v", token, err)
	}
	if token, err := cachedToken(context.Background(), "https://other.example.com"); err != nil || token != "" {
		t.Fatalf("other service: token = %q, err = %v", token, err)
	}
}

func TestCachedTokenRefusesPlainHTTP(t *testing.T) {
	useTestConfigDir(t)
	if _, err := saveTokenCache(tokenCache{
		Issuer: "http://127.0.0.1:1", ClientID: "contextctl",
		AccessToken: "secret-access", Expiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	for target, allowed := range map[string]bool{
		"https://cs.example.com": true,
		"http://localhost:8080":  true,
		"http://127.0.0.1:8080":  true,
		"http://[::1]:8080":      true,
		"http://cs.example.com":  false,
		"http://10.0.0.5:8080":   false,
		"ftp://cs.example.com":   false,
	} {
		token, err := cachedToken(context.Background(), target)
		if allowed && (err != nil || token != "secret-access") {
			t.Errorf("%s: token = %q, err = %v", target, token, err)
		}
		if !allowed && (err == nil || token != "" || strings.Contains(err.Error(), "secret-access")) {
			t.Errorf("%s: want refusal, token = %q, err = %v", target, token, err)
		}
	}
}

func TestLogoutRevokesRefreshToken(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		useTestConfigDir(t)
		fake := newFakeOIDC(t)
		fake.revokeStatus = status
		if _, err := saveTokenCache(tokenCache{
			Issuer: fake.URL, ClientID: "contextctl",
			AccessToken: "a", RefreshToken: "refresh-1", Expiry: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		output := captureStdout(t, func() {
			if err := run([]string{"logout"}); err != nil {
				t.Fatal(err)
			}
		})
		if output != "Signed out.\n" {
			t.Fatalf("status %d: logout output = %q", status, output)
		}
		if len(fake.revoked) != 1 || fake.revoked[0] != "refresh-1|refresh_token|contextctl" {
			t.Fatalf("status %d: revocations = %v", status, fake.revoked)
		}
		if _, err := loadTokenCache(); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("status %d: cache still present: %v", status, err)
		}
	}
}

func TestTokenSubjectPrefersUsername(t *testing.T) {
	if got := tokenSubject(fakeJWT(map[string]any{"sub": "1234", "preferred_username": "alice"})); got != "alice" {
		t.Fatalf("got %q", got)
	}
	if got := tokenSubject(fakeJWT(map[string]any{"sub": "1234"})); got != "1234" {
		t.Fatalf("got %q", got)
	}
	if got := tokenSubject("opaque"); got != "" {
		t.Fatalf("got %q", got)
	}
}
