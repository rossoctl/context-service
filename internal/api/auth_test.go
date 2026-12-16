package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossoctl/context-service/internal/contextresource"
)

const testAudience = "context-service"

type testIdP struct {
	server   *httptest.Server
	rsaKey   *rsa.PrivateKey
	ecKey    *ecdsa.PrivateKey
	jwksHits atomic.Int32
	// jwksGate, when set, holds each JWKS response until the channel is closed.
	jwksGate atomic.Pointer[chan struct{}]
}

func newTestIdP(t *testing.T) *testIdP {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idp := &testIdP{rsaKey: rsaKey, ecKey: ecKey}
	b64 := base64.RawURLEncoding.EncodeToString
	coordinate := func(v *big.Int) string { b := make([]byte, 32); v.FillBytes(b); return b64(b) }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": idp.server.URL, "jwks_uri": idp.server.URL + "/jwks"})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		idp.jwksHits.Add(1)
		if gate := idp.jwksGate.Load(); gate != nil {
			<-*gate
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "rsa1", "use": "sig", "alg": "RS256", "n": b64(rsaKey.N.Bytes()), "e": b64(big.NewInt(int64(rsaKey.E)).Bytes())},
			{"kty": "EC", "kid": "ec1", "use": "sig", "alg": "ES256", "crv": "P-256", "x": coordinate(ecKey.X), "y": coordinate(ecKey.Y)},
		}})
	})
	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)
	return idp
}

func (idp *testIdP) claims(subject string) map[string]any {
	now := time.Now()
	return map[string]any{"iss": idp.server.URL, "aud": testAudience, "sub": subject, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
}

func (idp *testIdP) sign(t *testing.T, alg, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": alg, "typ": "JWT", "kid": kid})
	payload, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	var signature []byte
	switch alg {
	case "RS256":
		var err error
		if signature, err = rsa.SignPKCS1v15(rand.Reader, idp.rsaKey, crypto.SHA256, digest[:]); err != nil {
			t.Fatal(err)
		}
	case "ES256":
		r, s, err := ecdsa.Sign(rand.Reader, idp.ecKey, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		signature = make([]byte, 64)
		r.FillBytes(signature[:32])
		s.FillBytes(signature[32:])
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func newAuthHandler(t *testing.T, idp *testIdP, manager *fakeManager) http.Handler {
	t.Helper()
	auth, err := NewTokenAuthenticator(AuthConfig{
		Issuer: idp.server.URL, Audiences: []string{testAudience},
		DemoTokens: map[string]contextresource.Subject{"demo-token-for-bob-0123": {Kind: "agent", Name: "bob"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(manager, Options{ControlPlaneToken: "moca-secret", Authenticator: auth})
}

func serve(handler http.Handler, method, path string, headers map[string]string, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func whoami(t *testing.T, handler http.Handler, headers map[string]string) (int, string) {
	t.Helper()
	response := serve(handler, http.MethodGet, "/v1/whoami", headers, "")
	var body struct {
		Subject string `json:"subject"`
	}
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	return response.Code, body.Subject
}

var publicRoutes = []struct{ method, path string }{
	{http.MethodGet, "/v1/whoami"},
	{http.MethodGet, "/v1/storage-classes"},
	{http.MethodPost, "/v1/contexts"},
	{http.MethodGet, "/v1/namespaces/team1/contexts"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research"},
	{http.MethodDelete, "/v1/namespaces/team1/contexts/research"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/revisions"},
	{http.MethodPost, "/v1/namespaces/team1/contexts/research/revisions"},
	{http.MethodPost, "/v1/namespaces/team1/contexts/research/snapshots"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/snapshots"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/snapshots/s1"},
	{http.MethodPost, "/v1/namespaces/team1/contexts/research/clones"},
	{http.MethodPost, "/v1/namespaces/team1/contexts/research/restore"},
	{http.MethodPut, "/v1/namespaces/team1/contexts/research/retention"},
	{http.MethodPost, "/v1/namespaces/team1/contexts/research/gc"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/capabilities"},
	{http.MethodPut, "/v1/namespaces/team1/contexts/research/query-index"},
	{http.MethodPost, "/v1/namespaces/team1/query"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/grants"},
	{http.MethodPut, "/v1/namespaces/team1/contexts/research/grants"},
	{http.MethodDelete, "/v1/namespaces/team1/contexts/research/grants"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/consumers"},
	{http.MethodPut, "/v1/namespaces/team1/contexts/research/consumers"},
	{http.MethodDelete, "/v1/namespaces/team1/contexts/research/consumers"},
	{http.MethodGet, "/v1/namespaces/team1/contexts/research/audit"},
}

// A caller that reaches the Service directly (bypassing any gateway) with only a subject
// header, or with no credential at all, is refused on every public route.
func TestPublicRoutesRejectDirectCallsWithoutCredentials(t *testing.T) {
	idp := newTestIdP(t)
	manager := &fakeManager{}
	handlers := map[string]http.Handler{
		"oidc":           newAuthHandler(t, idp, manager),
		"unconfigured":   NewHandler(manager, Options{ControlPlaneToken: "moca-secret"}),
		"no options set": NewHandler(manager),
	}
	for name, handler := range handlers {
		for _, route := range publicRoutes {
			for _, headers := range []map[string]string{
				nil,
				{"X-Context-Subject": "user:alice"},
				{"X-Context-Subject": "service:context-service-admin", "X-SH-Auth": "anything"},
				{"Authorization": "Bearer not-a-jwt", "X-Context-Subject": "user:alice"},
			} {
				response := serve(handler, route.method, route.path, headers, "{}")
				if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
					t.Errorf("%s: %s %s with %v = %d", name, route.method, route.path, headers, response.Code)
				}
			}
		}
	}
	if manager.createdContext.Name != "" || manager.deleteCalled {
		t.Fatal("an unauthenticated request reached the manager")
	}
}

func TestUnauthenticatedRoutesStayOpen(t *testing.T) {
	handler := newAuthHandler(t, newTestIdP(t), &fakeManager{})
	for _, path := range []string{"/healthz", "/.well-known/jwks.json"} {
		if response := serve(handler, http.MethodGet, path, nil, ""); response.Code != http.StatusOK {
			t.Errorf("GET %s = %d", path, response.Code)
		}
	}
}

func TestOIDCTokenSetsSubjectAndForgedHeaderIsIgnored(t *testing.T) {
	idp := newTestIdP(t)
	manager := &fakeManager{}
	handler := newAuthHandler(t, idp, manager)
	for _, alg := range []string{"RS256", "ES256"} {
		kid := map[string]string{"RS256": "rsa1", "ES256": "ec1"}[alg]
		token := idp.sign(t, alg, kid, idp.claims("alice"))
		code, subject := whoami(t, handler, map[string]string{"Authorization": "Bearer " + token, "X-Context-Subject": "user:mallory"})
		if code != http.StatusOK || subject != "user:alice" {
			t.Fatalf("%s: whoami = %d %q", alg, code, subject)
		}
	}

	token := idp.sign(t, "RS256", "rsa1", idp.claims("alice"))
	body := `{"name":"research","namespace":"team1","type":"state","storage":{"backend":"pvc","size":"1Gi","accessMode":"ReadWriteOnce"}}`
	response := serve(handler, http.MethodPost, "/v1/contexts", map[string]string{
		"Authorization": "Bearer " + token, "X-Context-Subject": "agent:victim", "Content-Type": "application/json",
	}, body)
	if response.Code != http.StatusCreated || manager.createdContext.Owner != (contextresource.Subject{Kind: "user", Name: "alice"}) {
		t.Fatalf("create = %d, owner = %+v", response.Code, manager.createdContext.Owner)
	}
}

func TestOIDCRejectsBadTokens(t *testing.T) {
	idp := newTestIdP(t)
	other := newTestIdP(t)
	handler := newAuthHandler(t, idp, &fakeManager{})
	with := func(change func(map[string]any)) map[string]any {
		claims := idp.claims("alice")
		change(claims)
		return claims
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, _ := json.Marshal(idp.claims("alice"))
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
	valid := idp.sign(t, "RS256", "rsa1", idp.claims("alice"))
	parts := strings.Split(valid, ".")
	tampered, _ := json.Marshal(idp.claims("mallory"))

	for name, token := range map[string]string{
		"alg none":         unsigned,
		"other issuer key": other.sign(t, "RS256", "rsa1", idp.claims("alice")),
		"wrong issuer":     idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { c["iss"] = other.server.URL })),
		"wrong audience":   idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { c["aud"] = "something-else" })),
		"expired":          idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() })),
		"no exp":           idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { delete(c, "exp") })),
		"not yet valid":    idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { c["nbf"] = time.Now().Add(time.Hour).Unix() })),
		"no subject":       idp.sign(t, "RS256", "rsa1", with(func(c map[string]any) { delete(c, "sub") })),
		"anonymous":        idp.sign(t, "RS256", "rsa1", idp.claims("anonymous")),
		"unknown kid":      idp.sign(t, "RS256", "missing", idp.claims("alice")),
		"alg/key mismatch": idp.sign(t, "ES256", "rsa1", idp.claims("alice")),
		"tampered claims":  parts[0] + "." + base64.RawURLEncoding.EncodeToString(tampered) + "." + parts[2],
	} {
		if code, _ := whoami(t, handler, map[string]string{"Authorization": "Bearer " + token}); code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d", name, code)
		}
	}
	if hits := idp.jwksHits.Load(); hits > 2 {
		t.Errorf("JWKS fetched %d times; unknown kids must not refetch on every request", hits)
	}
}

func TestOIDCAudienceListAndSubjectClaim(t *testing.T) {
	idp := newTestIdP(t)
	auth, err := NewTokenAuthenticator(AuthConfig{Issuer: idp.server.URL, Audiences: []string{"other", testAudience}, SubjectClaim: "preferred_username"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(&fakeManager{}, Options{Authenticator: auth})
	claims := idp.claims("1234-uuid")
	claims["aud"] = []string{"account", testAudience}
	claims["preferred_username"] = "alice"
	if code, subject := whoami(t, handler, map[string]string{"Authorization": "Bearer " + idp.sign(t, "ES256", "ec1", claims)}); code != http.StatusOK || subject != "user:alice" {
		t.Fatalf("whoami = %d %q", code, subject)
	}
}

// An upload capability opens only its own PUT /v1/uploads/{id}; it is not a credential for
// any other public or trusted route.
func TestUploadTokenIsRejectedBeyondItsUpload(t *testing.T) {
	manager := &fakeManager{}
	handler := newAuthHandler(t, newTestIdP(t), manager)
	capability := issueUpload(t, handler)
	bearer := map[string]string{"Authorization": "Bearer " + capability.Token}
	for _, route := range publicRoutes {
		if response := serve(handler, route.method, route.path, bearer, "{}"); response.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with upload token = %d", route.method, route.path, response.Code)
		}
	}
	for _, path := range []string{"/v1/namespaces/team1/contexts/research/upload-capabilities", "/internal/v1/contexts", "/internal/v1/namespaces/team1/contexts/research/freeze"} {
		response := serve(handler, http.MethodPost, path, map[string]string{"Authorization": "Bearer " + capability.Token, "X-Context-Subject": "user:alice"}, "{}")
		if response.Code != http.StatusUnauthorized {
			t.Errorf("POST %s with upload token = %d", path, response.Code)
		}
	}
	upload := serve(handler, http.MethodPut, capability.UploadURL, map[string]string{"Authorization": "Bearer " + capability.Token, "Content-Type": contextBundleType}, "bundle")
	if upload.Code != http.StatusCreated || !bytes.Equal(manager.uploadedBundle, []byte("bundle")) {
		t.Fatalf("upload = %d %s", upload.Code, upload.Body.String())
	}
}

func TestControlPlaneDelegatesSubjectOnPublicRoutes(t *testing.T) {
	handler := newAuthHandler(t, newTestIdP(t), &fakeManager{})
	if code, subject := whoami(t, handler, map[string]string{"Authorization": "Bearer moca-secret", "X-Context-Subject": "agent:researcher"}); code != http.StatusOK || subject != "agent:researcher" {
		t.Fatalf("whoami = %d %q", code, subject)
	}
	for _, subject := range []string{"", "user:anonymous", "service:context-service-admin", "bogus"} {
		if code, _ := whoami(t, handler, map[string]string{"Authorization": "Bearer moca-secret", "X-Context-Subject": subject}); code != http.StatusBadRequest {
			t.Errorf("control plane as %q = %d", subject, code)
		}
	}
}

func TestDemoTokens(t *testing.T) {
	handler := newAuthHandler(t, newTestIdP(t), &fakeManager{})
	for _, headers := range []map[string]string{
		{"Authorization": "Bearer demo-token-for-bob-0123", "X-Context-Subject": "user:alice"},
		{"X-SH-Auth": "demo-token-for-bob-0123"},
	} {
		if code, subject := whoami(t, handler, headers); code != http.StatusOK || subject != "agent:bob" {
			t.Fatalf("whoami %v = %d %q", headers, code, subject)
		}
	}

	tokens, err := ParseDemoTokens("user:owner=aaaaaaaaaaaaaaaa, agent:reader=bbbbbbbbbbbbbbbb\nagent:writer=cccccccccccccccc")
	if err != nil || len(tokens) != 3 || tokens["bbbbbbbbbbbbbbbb"] != (contextresource.Subject{Kind: "agent", Name: "reader"}) {
		t.Fatalf("tokens = %v, err = %v", tokens, err)
	}
	for _, bad := range []string{"owner=aaaaaaaaaaaaaaaa", "user:owner", "user:a=x,user:b=x"} {
		if _, err := ParseDemoTokens(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	for name, config := range map[string]AuthConfig{
		"short token":     {DemoTokens: map[string]contextresource.Subject{"short": {Kind: "user", Name: "a"}}},
		"admin subject":   {DemoTokens: map[string]contextresource.Subject{"long-enough-token-1": {Kind: "service", Name: "context-service-admin"}}},
		"issuer only":     {Issuer: "https://idp.example.com"},
		"audience only":   {Audiences: []string{"x"}},
		"plain http":      {Issuer: "http://idp.example.com", Audiences: []string{"x"}},
		"upload audience": {Issuer: "https://idp.example.com", Audiences: []string{UploadTokenAudience}},
	} {
		if _, err := NewTokenAuthenticator(config); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// holdJWKS makes the IdP hold JWKS responses until release is called (or the test ends, so a
// failing test does not hang in server shutdown).
func holdJWKS(t *testing.T, idp *testIdP) (release func()) {
	gate := make(chan struct{})
	idp.jwksGate.Store(&gate)
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

func newTestVerifier(t *testing.T, idp *testIdP) *oidcVerifier {
	t.Helper()
	v, err := newOIDCVerifier(AuthConfig{}, idp.server.URL, []string{testAudience})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A caller that gives up while the JWKS is loading neither fails the shared fetch nor blocks
// other callers, and the keys it fetched are cached for everyone.
func TestJWKSFetchSurvivesCancelledCaller(t *testing.T) {
	idp := newTestIdP(t)
	release := holdJWKS(t, idp)
	v := newTestVerifier(t, idp)
	token := idp.sign(t, "ES256", "ec1", idp.claims("alice"))

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() { _, err := v.verify(ctx, token); cancelled <- err }()
	for idp.jwksHits.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-cancelled:
		if err == nil {
			t.Fatal("cancelled caller succeeded before the keys arrived")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled caller kept waiting for the fetch")
	}

	// The lock is free while the fetch is still blocked: another caller can enter and wait on it.
	waiting := make(chan error, 1)
	go func() { _, err := v.verify(context.Background(), token); waiting <- err }()
	time.Sleep(20 * time.Millisecond)
	release()
	if err := <-waiting; err != nil {
		t.Fatalf("second caller: %v", err)
	}
	if _, err := v.verify(context.Background(), idp.sign(t, "RS256", "rsa1", idp.claims("bob"))); err != nil {
		t.Fatalf("after fetch: %v", err)
	}
	if hits := idp.jwksHits.Load(); hits != 1 {
		t.Fatalf("JWKS fetched %d times, want 1", hits)
	}
}

func TestJWKSFetchIsSharedByConcurrentCallers(t *testing.T) {
	idp := newTestIdP(t)
	release := holdJWKS(t, idp)
	v := newTestVerifier(t, idp)
	token := idp.sign(t, "RS256", "rsa1", idp.claims("alice"))

	const callers = 20
	var started, finished sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		started.Add(1)
		finished.Add(1)
		go func() {
			defer finished.Done()
			started.Done()
			_, err := v.verify(context.Background(), token)
			errs <- err
		}()
	}
	started.Wait()
	time.Sleep(20 * time.Millisecond)
	release()
	finished.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if hits := idp.jwksHits.Load(); hits != 1 {
		t.Fatalf("JWKS fetched %d times by %d callers, want 1", hits, callers)
	}
}

// After a failed fetch the verifier retries after a short backoff, not the one-minute limit for
// unknown key IDs.
func TestJWKSRetriesSoonAfterFailure(t *testing.T) {
	idp := newTestIdP(t)
	v := newTestVerifier(t, idp)
	now := time.Now()
	v.now = func() time.Time { return now }
	token := idp.sign(t, "RS256", "rsa1", idp.claims("alice"))

	healthy := v.jwksURL
	v.jwksURL = idp.server.URL + "/missing"
	if _, err := v.verify(context.Background(), token); err == nil {
		t.Fatal("verify succeeded with no JWKS")
	}
	v.jwksURL = healthy
	if _, err := v.verify(context.Background(), token); err == nil {
		t.Fatal("refetched inside the failure backoff")
	}
	now = now.Add(jwksFailureBackoff)
	if _, err := v.verify(context.Background(), token); err != nil {
		t.Fatalf("after backoff: %v", err)
	}
	// A successful fetch keeps the one-minute limit for unknown key IDs.
	hits := idp.jwksHits.Load()
	now = now.Add(jwksFailureBackoff)
	if _, err := v.verify(context.Background(), idp.sign(t, "RS256", "unknown", idp.claims("alice"))); err == nil {
		t.Fatal("unknown kid accepted")
	}
	if idp.jwksHits.Load() != hits {
		t.Fatal("unknown kid refetched inside the one-minute limit")
	}
}
