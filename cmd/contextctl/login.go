package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultOIDCClientID = "contextctl"
	deviceCodeGrant     = "urn:ietf:params:oauth:grant-type:device_code"
	// tokenExpirySkew refreshes a token shortly before it expires so a request does not race it.
	tokenExpirySkew = 30 * time.Second
)

// Overridable in tests.
var (
	oidcHTTPClient = &http.Client{Timeout: 30 * time.Second}
	openBrowser    = defaultOpenBrowser
	sleepContext   = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	now = time.Now
)

// tokenCache is the signed-in session stored in the user config directory.
type tokenCache struct {
	Issuer       string    `json:"issuer"`
	ClientID     string    `json:"clientId"`
	ServiceURL   string    `json:"serviceUrl,omitempty"` // CS_URL at sign-in; the token is sent only there
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	Expiry       time.Time `json:"expiry"`
}

type oidcDiscovery struct {
	Issuer                      string `json:"issuer"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	RevocationEndpoint          string `json:"revocation_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
}

type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int    `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func loginCommand(args []string) error {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	issuer := flags.String("issuer", os.Getenv("CS_OIDC_ISSUER"), "OIDC issuer URL")
	clientID := flags.String("client-id", envOr("CS_OIDC_CLIENT_ID", defaultOIDCClientID), "OIDC public client ID")
	scope := flags.String("scope", envOr("CS_OIDC_SCOPE", "openid"), "OAuth scopes to request")
	audience := flags.String("audience", os.Getenv("CS_OIDC_AUDIENCE"), "API audience to request (for providers such as Auth0)")
	noBrowser := flags.Bool("no-browser", false, "print the sign-in URL without opening a browser")
	flags.Usage = func() { showHelp([]string{"login"}) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errors.New("login does not accept arguments")
	}
	if strings.TrimSpace(*issuer) == "" {
		return errors.New("an OIDC issuer is required; set CS_OIDC_ISSUER or pass --issuer")
	}
	cache, err := deviceLogin(context.Background(), os.Stderr, deviceLoginOptions{
		Issuer: strings.TrimRight(*issuer, "/"), ClientID: *clientID, Scope: *scope, Audience: *audience,
		Browser: !*noBrowser,
	})
	if err != nil {
		return err
	}
	cache.ServiceURL = normalizeServiceURL(envOr("CS_URL", "http://localhost:8080"))
	path, err := saveTokenCache(cache)
	if err != nil {
		return err
	}
	who := ""
	if name := tokenSubject(cache.AccessToken); name != "" {
		who = " as " + name
	}
	fmt.Printf("Signed in%s. Token cached in %s\n", who, path)
	return nil
}

func logoutCommand(args []string) error {
	if len(args) != 0 {
		showHelp([]string{"logout"})
		if args[0] == "-h" || args[0] == "--help" {
			return nil
		}
		return errors.New("logout does not accept arguments")
	}
	path, err := tokenCachePath()
	if err != nil {
		return err
	}
	if cache, err := loadTokenCache(); err == nil && cache.RefreshToken != "" {
		if err := revokeToken(context.Background(), cache); err != nil {
			fmt.Fprintf(os.Stderr, "contextctl: could not revoke the sign-in at %s: %v\n", cache.Issuer, err)
		}
	}
	if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
		fmt.Println("Not signed in.")
		return nil
	} else if err != nil {
		return err
	}
	fmt.Println("Signed out.")
	return nil
}

type deviceLoginOptions struct {
	Issuer   string
	ClientID string
	Scope    string
	Audience string // sent as the audience parameter, which Auth0 needs to issue a JWT access token
	Browser  bool
}

// deviceLogin runs the OAuth 2.0 device authorization grant (RFC 8628). Prompts go to prompt;
// tokens are never written there.
func deviceLogin(ctx context.Context, prompt io.Writer, options deviceLoginOptions) (tokenCache, error) {
	issuer, clientID := options.Issuer, options.ClientID
	discovery, err := discoverOIDC(ctx, issuer)
	if err != nil {
		return tokenCache{}, err
	}
	if discovery.DeviceAuthorizationEndpoint == "" {
		return tokenCache{}, fmt.Errorf("issuer %s does not support the device authorization grant", issuer)
	}
	form := url.Values{"client_id": {clientID}}
	if options.Scope != "" {
		form.Set("scope", options.Scope)
	}
	if options.Audience != "" {
		form.Set("audience", options.Audience)
	}
	var device deviceAuthorization
	status, err := postForm(ctx, discovery.DeviceAuthorizationEndpoint, form, &device)
	if err != nil {
		return tokenCache{}, err
	}
	if status != http.StatusOK || device.DeviceCode == "" || device.VerificationURI == "" {
		return tokenCache{}, fmt.Errorf("device authorization failed (HTTP %d); check that client %q exists and allows the device grant", status, clientID)
	}

	fmt.Fprintf(prompt, "To sign in, open %s and enter code %s\n", device.VerificationURI, device.UserCode)
	if device.VerificationURIComplete != "" {
		fmt.Fprintf(prompt, "Or open %s\n", device.VerificationURIComplete)
	}
	if options.Browser {
		target := device.VerificationURIComplete
		if target == "" {
			target = device.VerificationURI
		}
		if openBrowser(target) == nil {
			fmt.Fprintln(prompt, "Opened your browser.")
		}
	}
	fmt.Fprintln(prompt, "Waiting for sign-in...")

	interval := time.Duration(device.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := time.Duration(device.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = 10 * time.Minute
	}
	deadline := now().Add(expiresIn)
	for {
		if err := sleepContext(ctx, interval); err != nil {
			return tokenCache{}, err
		}
		if now().After(deadline) {
			return tokenCache{}, errors.New("sign-in code expired; run 'contextctl login' again")
		}
		var token tokenResponse
		status, err := postForm(ctx, discovery.TokenEndpoint, url.Values{
			"grant_type":  {deviceCodeGrant},
			"device_code": {device.DeviceCode},
			"client_id":   {clientID},
		}, &token)
		if err != nil {
			return tokenCache{}, err
		}
		switch token.Error {
		case "":
			if status != http.StatusOK || token.AccessToken == "" {
				return tokenCache{}, fmt.Errorf("token endpoint returned HTTP %d without an access token", status)
			}
			return newTokenCache(issuer, clientID, token, ""), nil
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return tokenCache{}, errors.New("sign-in was denied")
		case "expired_token":
			return tokenCache{}, errors.New("sign-in code expired; run 'contextctl login' again")
		default:
			return tokenCache{}, oauthError("sign-in failed", token)
		}
	}
}

// cachedTokenFor returns a token source for requests to serviceURL.
func cachedTokenFor(serviceURL string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) { return cachedToken(ctx, serviceURL) }
}

// cachedToken returns the signed-in access token for serviceURL, refreshing and re-saving it when
// it has expired. It returns "" when nobody is signed in or the sign-in is for another service, so
// the token is never sent elsewhere. It refuses plain HTTP except to a loopback host.
func cachedToken(ctx context.Context, serviceURL string) (string, error) {
	cache, err := loadTokenCache()
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	target := normalizeServiceURL(serviceURL)
	if cache.ServiceURL != "" && cache.ServiceURL != target {
		return "", nil
	}
	if !secureServiceURL(target) {
		return "", fmt.Errorf("refusing to send the sign-in token over plain HTTP to %s; use https", target)
	}
	if now().Add(tokenExpirySkew).Before(cache.Expiry) {
		return cache.AccessToken, nil
	}
	if cache.RefreshToken == "" {
		return "", errors.New("sign-in expired; run 'contextctl login'")
	}
	refreshed, err := refreshToken(ctx, cache)
	if err != nil {
		return "", fmt.Errorf("refresh sign-in: %w; run 'contextctl login'", err)
	}
	if _, err := saveTokenCache(refreshed); err != nil {
		return "", err
	}
	return refreshed.AccessToken, nil
}

func refreshToken(ctx context.Context, cache tokenCache) (tokenCache, error) {
	discovery, err := discoverOIDC(ctx, cache.Issuer)
	if err != nil {
		return tokenCache{}, err
	}
	var token tokenResponse
	status, err := postForm(ctx, discovery.TokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cache.RefreshToken},
		"client_id":     {cache.ClientID},
	}, &token)
	if err != nil {
		return tokenCache{}, err
	}
	if token.Error != "" {
		return tokenCache{}, oauthError("token refresh failed", token)
	}
	if status != http.StatusOK || token.AccessToken == "" {
		return tokenCache{}, fmt.Errorf("token endpoint returned HTTP %d without an access token", status)
	}
	return newTokenCache(cache.Issuer, cache.ClientID, token, cache.RefreshToken), nil
}

// revokeToken revokes the refresh token (RFC 7009) when the issuer has a revocation endpoint.
func revokeToken(ctx context.Context, cache tokenCache) error {
	discovery, err := discoverOIDC(ctx, cache.Issuer)
	if err != nil {
		return err
	}
	if discovery.RevocationEndpoint == "" {
		return nil
	}
	var reply tokenResponse
	status, err := postForm(ctx, discovery.RevocationEndpoint, url.Values{
		"token":           {cache.RefreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {cache.ClientID},
	}, &reply)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		if reply.Error != "" {
			return oauthError("revocation failed", reply)
		}
		return fmt.Errorf("revocation endpoint returned HTTP %d", status)
	}
	return nil
}

func normalizeServiceURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// secureServiceURL reports whether a bearer token may be sent to raw: https, or http to loopback.
func secureServiceURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch parsed.Scheme {
	case "https":
		return true
	case "http":
		host := parsed.Hostname()
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	default:
		return false
	}
}

func newTokenCache(issuer, clientID string, token tokenResponse, previousRefresh string) tokenCache {
	refresh := token.RefreshToken
	if refresh == "" {
		refresh = previousRefresh
	}
	expiry := now().Add(time.Duration(token.ExpiresIn) * time.Second)
	if token.ExpiresIn <= 0 {
		expiry = now().Add(5 * time.Minute)
		if exp, ok := tokenExpiry(token.AccessToken); ok {
			expiry = exp
		}
	}
	return tokenCache{
		Issuer: issuer, ClientID: clientID,
		AccessToken: token.AccessToken, RefreshToken: refresh, Expiry: expiry,
	}
}

func discoverOIDC(ctx context.Context, issuer string) (oidcDiscovery, error) {
	issuer = strings.TrimRight(issuer, "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return oidcDiscovery{}, err
	}
	response, err := oidcHTTPClient.Do(request)
	if err != nil {
		return oidcDiscovery{}, fmt.Errorf("read OIDC discovery: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("read OIDC discovery for %s: HTTP %d", issuer, response.StatusCode)
	}
	var discovery oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&discovery); err != nil {
		return oidcDiscovery{}, fmt.Errorf("read OIDC discovery: %w", err)
	}
	if strings.TrimRight(discovery.Issuer, "/") != issuer {
		return oidcDiscovery{}, fmt.Errorf("OIDC discovery issuer %q does not match %q", discovery.Issuer, issuer)
	}
	if discovery.TokenEndpoint == "" {
		return oidcDiscovery{}, errors.New("OIDC discovery has no token_endpoint")
	}
	return discovery, nil
}

// postForm posts an OAuth form and decodes the JSON reply, including OAuth error replies.
func postForm(ctx context.Context, endpoint string, form url.Values, output any) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := oidcHTTPClient.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(output)
	if err != nil && !errors.Is(err, io.EOF) && response.StatusCode == http.StatusOK {
		return response.StatusCode, fmt.Errorf("decode %s reply: %w", endpoint, err)
	}
	return response.StatusCode, nil
}

func oauthError(prefix string, token tokenResponse) error {
	if token.ErrorDescription != "" {
		return fmt.Errorf("%s: %s: %s", prefix, token.Error, token.ErrorDescription)
	}
	return fmt.Errorf("%s: %s", prefix, token.Error)
}

func tokenCachePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "contextctl", "token.json"), nil
}

func loadTokenCache() (tokenCache, error) {
	path, err := tokenCachePath()
	if err != nil {
		return tokenCache{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return tokenCache{}, err
	}
	var cache tokenCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return tokenCache{}, fmt.Errorf("read %s: %w; run 'contextctl logout' and sign in again", path, err)
	}
	return cache, nil
}

// saveTokenCache writes the cache readable only by the current user, replacing it atomically.
func saveTokenCache(cache tokenCache) (string, error) {
	path, err := tokenCachePath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".token-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// tokenClaim reads a string claim from a JWT payload without verifying it; the result is only
// used for display.
func tokenClaim(token, claim string) string {
	claims := jwtClaims(token)
	value, _ := claims[claim].(string)
	return value
}

// tokenSubject names the signed-in user for display. Context Service takes the subject from
// the verified token itself ("contextctl whoami" shows what it derived).
func tokenSubject(token string) string {
	if name := tokenClaim(token, "preferred_username"); name != "" {
		return name
	}
	return tokenClaim(token, "sub")
}

func tokenExpiry(token string) (time.Time, bool) {
	exp, ok := jwtClaims(token)["exp"].(float64)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(int64(exp), 0), true
}

func jwtClaims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims
}

func defaultOpenBrowser(target string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", target)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no display")
		}
		command = exec.Command("xdg-open", target)
	}
	return command.Start()
}
