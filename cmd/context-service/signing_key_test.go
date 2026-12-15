package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadUploadSigningKey(t *testing.T) {
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "key.pem")
	bad := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(good, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"empty path": "", "missing file": filepath.Join(dir, "absent.pem")} {
		got, err := loadUploadSigningKey(path)
		if got != nil || err != nil {
			t.Errorf("%s: key = %v, err = %v; want nil, nil (generated key)", name, got != nil, err)
		}
	}
	got, err := loadUploadSigningKey(good)
	if err != nil || got == nil || !got.Equal(key) {
		t.Fatalf("good key: equal = %v, err = %v", got != nil && got.Equal(key), err)
	}
	if _, err := loadUploadSigningKey(bad); err == nil {
		t.Error("bad key: no error")
	}
	if _, err := loadUploadSigningKey(dir); err == nil {
		t.Error("directory: no error")
	}
}
