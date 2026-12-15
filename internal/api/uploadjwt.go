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
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"time"
)

// Upload tokens are ES256 JWTs so a gateway can check them against
// /.well-known/jwks.json before a request reaches the service. The service
// still checks each token against the capability it issued (one-time, scoped).
const (
	UploadTokenIssuer   = "context-service"
	UploadTokenAudience = "context-service-upload"
)

type uploadSigner struct {
	key *ecdsa.PrivateKey
	kid string
}

// ParseUploadSigningKey reads a P-256 private key in PEM form (PKCS#8 or SEC 1 "EC PRIVATE KEY").
func ParseUploadSigningKey(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("upload signing key: no PEM block")
	}
	var parsed any
	var err error
	switch block.Type {
	case "PRIVATE KEY":
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		parsed, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		return nil, fmt.Errorf("upload signing key: unsupported PEM type %q", block.Type)
	}
	if err != nil {
		return nil, fmt.Errorf("upload signing key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("upload signing key: must be an ECDSA P-256 key")
	}
	return key, nil
}

func newUploadSigner(key *ecdsa.PrivateKey) (*uploadSigner, error) {
	if key == nil {
		generated, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		key = generated
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return &uploadSigner{key: key, kid: base64.RawURLEncoding.EncodeToString(sum[:12])}, nil
}

func (s *uploadSigner) sign(id string, issuedAt, expiresAt time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": s.kid})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iss": UploadTokenIssuer, "aud": UploadTokenAudience, "sub": "upload:" + id, "jti": id,
		"iat": issuedAt.Unix(), "exp": expiresAt.Unix(),
	})
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64) // JWS ES256: R || S, each 32 bytes
	r.FillBytes(signature[:32])
	sv.FillBytes(signature[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

type jsonWebKey struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

func (s *uploadSigner) jwks() map[string][]jsonWebKey {
	coordinate := func(v *big.Int) string {
		b := make([]byte, 32)
		v.FillBytes(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return map[string][]jsonWebKey{"keys": {{
		Kty: "EC", Crv: "P-256", X: coordinate(s.key.X), Y: coordinate(s.key.Y),
		Use: "sig", Alg: "ES256", Kid: s.kid,
	}}}
}

func (h *handler) uploadJWKS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, h.signer.jwks())
}
