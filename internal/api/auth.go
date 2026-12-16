package api

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
)

// Authenticator turns a request into a verified subject. Public /v1 routes (except the
// capability upload) refuse a request it does not accept.
type Authenticator interface {
	Authenticate(r *http.Request) (contextresource.Subject, bool)
}

// AuthConfig configures how Context Service verifies public callers.
type AuthConfig struct {
	// OIDC verification of bearer JWTs. Issuer and at least one audience enable it.
	Issuer       string
	Audiences    []string
	JWKSURL      string // optional; discovered from the issuer when empty
	SubjectClaim string // default "sub"
	// DemoTokens maps static bearer tokens to subjects. Demo only: these tokens never expire.
	DemoTokens map[string]contextresource.Subject
	HTTPClient *http.Client
	Now        func() time.Time
}

// TokenAuthenticator accepts OIDC bearer JWTs and, when configured, static demo tokens.
type TokenAuthenticator struct {
	oidc *oidcVerifier
	demo map[[32]byte]contextresource.Subject
}

func NewTokenAuthenticator(config AuthConfig) (*TokenAuthenticator, error) {
	a := &TokenAuthenticator{demo: map[[32]byte]contextresource.Subject{}}
	issuer := strings.TrimSpace(config.Issuer)
	audiences := nonEmpty(config.Audiences)
	switch {
	case issuer != "" && len(audiences) == 0:
		return nil, errors.New("OIDC issuer is set but no audience; set CS_OIDC_AUDIENCE")
	case issuer == "" && len(audiences) > 0:
		return nil, errors.New("OIDC audience is set but no issuer; set CS_OIDC_ISSUER")
	case issuer != "":
		for _, audience := range audiences {
			if audience == UploadTokenAudience {
				return nil, errors.New("OIDC audience must not be the upload token audience")
			}
		}
		verifier, err := newOIDCVerifier(config, issuer, audiences)
		if err != nil {
			return nil, err
		}
		a.oidc = verifier
	}
	for token, subject := range config.DemoTokens {
		if len(token) < 16 {
			return nil, fmt.Errorf("demo token for %s:%s is shorter than 16 characters", subject.Kind, subject.Name)
		}
		if !validCallerSubject(subject) {
			return nil, fmt.Errorf("demo token subject %s:%s is not allowed", subject.Kind, subject.Name)
		}
		a.demo[sha256.Sum256([]byte(token))] = subject
	}
	return a, nil
}

// Enabled reports whether any caller can authenticate.
func (a *TokenAuthenticator) Enabled() bool { return a != nil && (a.oidc != nil || len(a.demo) > 0) }

func (a *TokenAuthenticator) Authenticate(r *http.Request) (contextresource.Subject, bool) {
	if a == nil {
		return contextresource.Subject{}, false
	}
	token, hasBearer := bearerToken(r)
	if len(a.demo) > 0 {
		// contextctl sends a non-JWT CS_TOKEN as X-SH-Auth only, so accept the demo token there too.
		for _, candidate := range []string{token, strings.TrimSpace(r.Header.Get("X-SH-Auth"))} {
			if candidate == "" {
				continue
			}
			sum := sha256.Sum256([]byte(candidate))
			for known, subject := range a.demo {
				if subtle.ConstantTimeCompare(sum[:], known[:]) == 1 {
					return subject, true
				}
			}
		}
	}
	if a.oidc != nil && hasBearer {
		subject, err := a.oidc.verify(r.Context(), token)
		if err == nil {
			return subject, true
		}
	}
	return contextresource.Subject{}, false
}

// ParseDemoTokens reads "kind:name=token" entries separated by commas or whitespace.
func ParseDemoTokens(value string) (map[string]contextresource.Subject, error) {
	tokens := map[string]contextresource.Subject{}
	for _, entry := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' || r == '\r' }) {
		subjectText, token, found := strings.Cut(entry, "=")
		kind, name, ok := strings.Cut(subjectText, ":")
		if !found || !ok || token == "" {
			return nil, fmt.Errorf("demo token entry %q must be kind:name=token", redactEntry(entry))
		}
		if _, duplicate := tokens[token]; duplicate {
			return nil, errors.New("demo tokens must be unique")
		}
		tokens[token] = contextresource.Subject{Kind: kind, Name: name}
	}
	return tokens, nil
}

func redactEntry(entry string) string {
	subject, _, _ := strings.Cut(entry, "=")
	return subject + "=…"
}

type subjectKey struct{}

// authenticated wraps a public route: the caller must be the control plane (with a delegated
// X-Context-Subject) or present a credential the authenticator accepts. X-Context-Subject from
// any other caller is ignored.
func (h *handler) authenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var subject contextresource.Subject
		if h.uploads.authorizeControlPlane(r) {
			delegated, ok := h.authorizeControlPlaneSubject(w, r)
			if !ok {
				return
			}
			subject = delegated
		} else if verified, ok := h.auth.Authenticate(r); ok {
			subject = verified
		} else {
			w.Header().Set("WWW-Authenticate", `Bearer realm="context-service"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "a valid bearer token is required")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), subjectKey{}, subject)))
	}
}

func (h *handler) whoami(w http.ResponseWriter, r *http.Request) {
	subject := requestSubject(r)
	writeJSON(w, http.StatusOK, map[string]string{"subject": subject.Kind + ":" + subject.Name, "kind": subject.Kind, "name": subject.Name})
}

// validCallerSubject rejects subjects reserved for the service itself or for legacy
// unauthenticated data.
func validCallerSubject(subject contextresource.Subject) bool {
	return validSubject(subject) &&
		!(subject.Kind == "service" && subject.Name == "context-service-admin") &&
		!(subject.Kind == "user" && subject.Name == "anonymous")
}

func nonEmpty(values []string) []string {
	var out []string
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

const (
	jwtClockSkew        = time.Minute
	jwksRefreshInterval = time.Hour
	jwksMinRefetch      = time.Minute
	jwksFailureBackoff  = 5 * time.Second
	jwksFetchTimeout    = 10 * time.Second
)

type oidcVerifier struct {
	issuer       string
	audiences    []string
	jwksURL      string
	subjectClaim string
	client       *http.Client
	now          func() time.Time

	// mu guards the fields below and is never held during network I/O.
	mu        sync.Mutex
	keys      map[string]crypto.PublicKey
	fetchedAt time.Time  // last successful fetch
	triedAt   time.Time  // last fetch attempt
	lastErr   error      // result of the last attempt
	inflight  *jwksFetch // the refresh in progress, shared by every caller that needs it
}

type jwksFetch struct{ done chan struct{} }

func newOIDCVerifier(config AuthConfig, issuer string, audiences []string) (*oidcVerifier, error) {
	if err := requireSecureURL(issuer); err != nil {
		return nil, fmt.Errorf("OIDC issuer: %w", err)
	}
	if config.JWKSURL != "" {
		if err := requireSecureURL(config.JWKSURL); err != nil {
			return nil, fmt.Errorf("OIDC JWKS URL: %w", err)
		}
	}
	v := &oidcVerifier{
		issuer: issuer, audiences: audiences, jwksURL: config.JWKSURL,
		subjectClaim: strings.TrimSpace(config.SubjectClaim), client: config.HTTPClient, now: config.Now,
	}
	if v.subjectClaim == "" {
		v.subjectClaim = "sub"
	}
	if v.client == nil {
		v.client = &http.Client{Timeout: 10 * time.Second}
	}
	if v.now == nil {
		v.now = time.Now
	}
	return v, nil
}

// requireSecureURL allows plain HTTP only to loopback addresses.
func requireSecureURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid URL %q", raw)
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" {
		host := parsed.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return fmt.Errorf("%q must use https", raw)
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

func (v *oidcVerifier) verify(ctx context.Context, token string) (contextresource.Subject, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return contextresource.Subject{}, errors.New("not a JWT")
	}
	var header jwtHeader
	if err := decodeSegment(parts[0], &header); err != nil {
		return contextresource.Subject{}, err
	}
	if header.Alg != "RS256" && header.Alg != "ES256" {
		return contextresource.Subject{}, fmt.Errorf("unsupported alg %q", header.Alg)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return contextresource.Subject{}, errors.New("invalid signature encoding")
	}
	key, err := v.key(ctx, header.Kid)
	if err != nil {
		return contextresource.Subject{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	switch pub := key.(type) {
	case *rsa.PublicKey:
		if header.Alg != "RS256" || rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], signature) != nil {
			return contextresource.Subject{}, errors.New("invalid signature")
		}
	case *ecdsa.PublicKey:
		if header.Alg != "ES256" || len(signature) != 64 ||
			!ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
			return contextresource.Subject{}, errors.New("invalid signature")
		}
	default:
		return contextresource.Subject{}, errors.New("unsupported key")
	}
	var claims map[string]any
	if err := decodeSegment(parts[1], &claims); err != nil {
		return contextresource.Subject{}, err
	}
	return v.checkClaims(claims)
}

func (v *oidcVerifier) checkClaims(claims map[string]any) (contextresource.Subject, error) {
	if issuer, _ := claims["iss"].(string); issuer != v.issuer {
		return contextresource.Subject{}, errors.New("issuer mismatch")
	}
	if !audienceMatches(claims["aud"], v.audiences) {
		return contextresource.Subject{}, errors.New("audience mismatch")
	}
	now := v.now()
	exp, ok := claims["exp"].(float64)
	if !ok || !time.Unix(int64(exp), 0).Add(jwtClockSkew).After(now) {
		return contextresource.Subject{}, errors.New("token expired or has no exp")
	}
	if nbf, ok := claims["nbf"].(float64); ok && time.Unix(int64(nbf), 0).After(now.Add(jwtClockSkew)) {
		return contextresource.Subject{}, errors.New("token not yet valid")
	}
	name, _ := claims[v.subjectClaim].(string)
	subject := contextresource.Subject{Kind: "user", Name: strings.TrimSpace(name)}
	if !validCallerSubject(subject) {
		return contextresource.Subject{}, fmt.Errorf("token has no usable %s claim", v.subjectClaim)
	}
	return subject, nil
}

func audienceMatches(value any, accepted []string) bool {
	var audiences []string
	switch typed := value.(type) {
	case string:
		audiences = []string{typed}
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				audiences = append(audiences, text)
			}
		}
	}
	for _, audience := range audiences {
		for _, want := range accepted {
			if audience == want {
				return true
			}
		}
	}
	return false
}

func decodeSegment(segment string, output any) error {
	data, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return errors.New("invalid JWT encoding")
	}
	if err := json.Unmarshal(data, output); err != nil {
		return errors.New("invalid JWT JSON")
	}
	return nil
}

// key returns the signing key for kid. The JWKS is refreshed hourly and on an unknown kid, at
// most once a minute after a successful fetch (so bad tokens cannot hammer the issuer) and once
// every few seconds after a failed one. Concurrent callers share one fetch, which runs detached
// from any request: a caller that gives up only stops waiting for it.
func (v *oidcVerifier) key(ctx context.Context, kid string) (crypto.PublicKey, error) {
	v.mu.Lock()
	now := v.now()
	key, known := v.lookup(kid)
	fresh := !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) <= jwksRefreshInterval
	if known && fresh {
		v.mu.Unlock()
		return key, nil
	}
	fetch := v.inflight
	if fetch == nil && v.mayFetch(now) {
		fetch = &jwksFetch{done: make(chan struct{})}
		v.inflight, v.triedAt = fetch, now
		go v.refresh(fetch)
	}
	v.mu.Unlock()
	if known {
		return key, nil // stale but still published; the refresh runs in the background
	}
	if fetch == nil {
		return nil, errors.New("unknown signing key")
	}
	select {
	case <-fetch.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	v.mu.Lock()
	key, known = v.lookup(kid)
	v.mu.Unlock()
	if !known {
		return nil, errors.New("unknown signing key")
	}
	return key, nil
}

func (v *oidcVerifier) mayFetch(now time.Time) bool {
	if v.triedAt.IsZero() {
		return true
	}
	wait := jwksMinRefetch
	if v.lastErr != nil {
		wait = jwksFailureBackoff
	}
	return now.Sub(v.triedAt) >= wait
}

func (v *oidcVerifier) refresh(fetch *jwksFetch) {
	ctx, cancel := context.WithTimeout(context.Background(), jwksFetchTimeout)
	keys, err := v.fetchKeys(ctx)
	cancel()
	if err != nil {
		log.Printf("OIDC: refresh signing keys: %v", err)
	}
	v.mu.Lock()
	if err == nil {
		v.keys, v.fetchedAt = keys, v.now()
	}
	v.lastErr, v.inflight = err, nil
	v.mu.Unlock()
	close(fetch.done)
}

// lookup finds kid; an empty kid matches only when the JWKS has exactly one key.
func (v *oidcVerifier) lookup(kid string) (crypto.PublicKey, bool) {
	if kid == "" && len(v.keys) == 1 {
		for _, key := range v.keys {
			return key, true
		}
	}
	key, ok := v.keys[kid]
	return key, ok
}

func (v *oidcVerifier) fetchKeys(ctx context.Context) (map[string]crypto.PublicKey, error) {
	jwksURL := v.jwksURL
	if jwksURL == "" {
		var discovery struct {
			Issuer  string `json:"issuer"`
			JWKSURI string `json:"jwks_uri"`
		}
		if err := v.getJSON(ctx, strings.TrimRight(v.issuer, "/")+"/.well-known/openid-configuration", &discovery); err != nil {
			return nil, err
		}
		if discovery.Issuer != v.issuer {
			return nil, fmt.Errorf("discovery issuer %q does not match %q", discovery.Issuer, v.issuer)
		}
		if err := requireSecureURL(discovery.JWKSURI); err != nil {
			return nil, fmt.Errorf("jwks_uri: %w", err)
		}
		jwksURL = discovery.JWKSURI
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, jwksURL, &set); err != nil {
		return nil, err
	}
	keys := map[string]crypto.PublicKey{}
	for _, jwk := range set.Keys {
		if jwk.Use != "" && jwk.Use != "sig" {
			continue
		}
		switch jwk.Kty {
		case "RSA":
			n, errN := base64.RawURLEncoding.DecodeString(jwk.N)
			e, errE := base64.RawURLEncoding.DecodeString(jwk.E)
			if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
				continue
			}
			key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
			if key.N.BitLen() < 2048 {
				continue
			}
			keys[jwk.Kid] = key
		case "EC":
			if jwk.Crv != "P-256" {
				continue
			}
			x, errX := base64.RawURLEncoding.DecodeString(jwk.X)
			y, errY := base64.RawURLEncoding.DecodeString(jwk.Y)
			if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
				continue
			}
			// ecdh validates that the point is on the curve.
			if _, err := ecdh.P256().NewPublicKey(append(append([]byte{4}, x...), y...)); err != nil {
				continue
			}
			keys[jwk.Kid] = &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS has no usable signing keys")
	}
	return keys, nil
}

func (v *oidcVerifier) getJSON(ctx context.Context, target string, output any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	response, err := v.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", target, response.Status)
	}
	return json.NewDecoder(http.MaxBytesReader(nil, response.Body, 1<<20)).Decode(output)
}
