package api

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fetchJWKS(t *testing.T, handler http.Handler) jsonWebKey {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("jwks status = %d", response.Code)
	}
	var set struct{ Keys []jsonWebKey }
	if err := json.Unmarshal(response.Body.Bytes(), &set); err != nil {
		t.Fatal(err)
	}
	if len(set.Keys) != 1 {
		t.Fatalf("jwks keys = %d", len(set.Keys))
	}
	return set.Keys[0]
}

// verifyES256 checks a compact JWS against a JWK the way a gateway would and returns its claims.
func verifyES256(t *testing.T, token string, key jsonWebKey) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	decode := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var header map[string]string
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "ES256" || header["kid"] != key.Kid {
		t.Fatalf("header = %v, jwk kid = %s", header, key.Kid)
	}
	public := ecdsa.PublicKey{Curve: elliptic.P256(),
		X: new(big.Int).SetBytes(decode(key.X)), Y: new(big.Int).SetBytes(decode(key.Y))}
	signature := decode(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(signature) != 64 || !ecdsa.Verify(&public, digest[:],
		new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("signature does not verify against the JWKS key")
	}
	var claims map[string]any
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestUploadTokenIsES256JWTVerifiableWithJWKS(t *testing.T) {
	handler := NewHandler(&fakeManager{}, Options{ControlPlaneToken: "moca-secret"})
	capability := issueUpload(t, handler)
	claims := verifyES256(t, capability.Token, fetchJWKS(t, handler))

	id := strings.TrimPrefix(capability.UploadURL, "/v1/uploads/")
	if claims["iss"] != UploadTokenIssuer || claims["aud"] != UploadTokenAudience ||
		claims["sub"] != "upload:"+id || claims["jti"] != id {
		t.Fatalf("claims = %v", claims)
	}
	exp, iat := int64(claims["exp"].(float64)), int64(claims["iat"].(float64))
	if exp != capability.ExpiresAt.Unix() || time.Duration(exp-iat)*time.Second != uploadCapabilityTTL {
		t.Fatalf("exp = %d, iat = %d, expiresAt = %s", exp, iat, capability.ExpiresAt)
	}
}

func TestUploadTokenForOneCapabilityDoesNotOpenAnother(t *testing.T) {
	handler := NewHandler(&fakeManager{}, Options{ControlPlaneToken: "moca-secret"})
	first, second := issueUpload(t, handler), issueUpload(t, handler)
	upload := httptest.NewRequest(http.MethodPut, second.UploadURL, strings.NewReader("bundle"))
	upload.Header.Set("Authorization", "Bearer "+first.Token)
	upload.Header.Set("Content-Type", contextBundleType)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, upload)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("cross-capability upload status = %d", response.Code)
	}
}

func TestConfiguredUploadSigningKeyIsStable(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseUploadSigningKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	a := fetchJWKS(t, NewHandler(&fakeManager{}, Options{UploadSigningKey: parsed}))
	b := fetchJWKS(t, NewHandler(&fakeManager{}, Options{UploadSigningKey: parsed}))
	if a != b {
		t.Fatalf("same key gave different JWKs: %+v vs %+v", a, b)
	}
	if a.Kty != "EC" || a.Crv != "P-256" || a.Alg != "ES256" || a.Use != "sig" {
		t.Fatalf("jwk = %+v", a)
	}

	ec, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseUploadSigningKey(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ec})); err != nil {
		t.Fatalf("SEC 1 key: %v", err)
	}
}

func TestParseUploadSigningKeyRejectsOtherKeys(t *testing.T) {
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(p384)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"not PEM":     []byte("nope"),
		"P-384":       pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		"wrong type":  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"bad payload": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")}),
	} {
		if _, err := ParseUploadSigningKey(data); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func testSigner(t *testing.T) *uploadSigner {
	t.Helper()
	signer, err := newUploadSigner(nil)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}
