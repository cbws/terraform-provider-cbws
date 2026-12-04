package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// fakeTransit serves the key read and sign endpoints of one transit key, signing as Vault does.
func fakeTransit(t *testing.T, key *rsa.PrivateKey, created time.Time) *httptest.Server {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "token" {
			http.Error(w, `{"errors":["permission denied"]}`, http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/svc/test/keys/release":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": map[string]interface{}{
				"type":           "rsa-4096",
				"latest_version": 1,
				"keys": map[string]interface{}{
					"1": map[string]interface{}{"creation_time": created, "public_key": publicPEM},
				},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/svc/test/sign/release":
			var req struct {
				Input              string `json:"input"`
				Prehashed          bool   `json:"prehashed"`
				HashAlgorithm      string `json:"hash_algorithm"`
				SignatureAlgorithm string `json:"signature_algorithm"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			hashes := map[string]crypto.Hash{"sha2-256": crypto.SHA256, "sha2-512": crypto.SHA512}
			hash, ok := hashes[req.HashAlgorithm]
			if !req.Prehashed || req.SignatureAlgorithm != "pkcs1v15" || !ok {
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			digest, _ := base64.StdEncoding.DecodeString(req.Input)
			sig, err := rsa.SignPKCS1v15(rand.Reader, key, hash, digest)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": map[string]string{
				"signature": "vault:v1:" + base64.StdEncoding.EncodeToString(sig),
			}})
		default:
			http.NotFound(w, r)
		}
	}))
}

func testKey(t *testing.T) (*transitKey, *rsa.PrivateKey) {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	server := fakeTransit(t, private, time.Date(2026, 12, 4, 10, 0, 0, 123456789, time.UTC))
	t.Cleanup(server.Close)
	v := &vault{addr: server.URL, token: "token", client: server.Client()}
	key, err := readTransitKey(context.Background(), v, "svc/test", "release", 0)
	if err != nil {
		t.Fatal(err)
	}
	return key, private
}

// A detached signature made through transit verifies against the exported public key, which is
// what the registries check.
func TestSignatureVerifiesAgainstPublicKey(t *testing.T) {
	key, _ := testKey(t)
	e, err := entity(key, key.created, "Test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var public bytes.Buffer
	if err := writePublicKey(&public, e); err != nil {
		t.Fatal(err)
	}
	keyring, err := openpgp.ReadArmoredKeyRing(&public)
	if err != nil {
		t.Fatal(err)
	}

	message := []byte("abc  terraform-provider-cbws_1.0.0_linux_amd64.zip\n")
	var sig bytes.Buffer
	if err := detachSign(&sig, e, bytes.NewReader(message)); err != nil {
		t.Fatal(err)
	}
	signer, err := openpgp.CheckDetachedSignature(keyring, bytes.NewReader(message), &sig, nil)
	if err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
	if signer.PrimaryKey.KeyId != e.PrimaryKey.KeyId {
		t.Errorf("signed by %X, want %X", signer.PrimaryKey.KeyId, e.PrimaryKey.KeyId)
	}

	if _, err := openpgp.CheckDetachedSignature(keyring, bytes.NewReader(append(message, 'x')), bytes.NewReader(sig.Bytes()), nil); err == nil {
		t.Error("signature verifies a different message")
	}
}

// The public key and the signatures are built in separate runs, so the key must come out the same
// each time: its fingerprint includes the creation time, which must be whole seconds.
func TestPublicKeyIsReproducible(t *testing.T) {
	key, _ := testKey(t)
	if key.created.Nanosecond() != 0 {
		t.Errorf("creation time %v is not truncated to seconds", key.created)
	}
	var first, second bytes.Buffer
	for _, out := range []*bytes.Buffer{&first, &second} {
		e, err := entity(key, key.created, "Test", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := writePublicKey(out, e); err != nil {
			t.Fatal(err)
		}
	}
	if first.String() != second.String() {
		t.Error("two builds of the public key differ")
	}
}

func TestSignerHashes(t *testing.T) {
	key, private := testKey(t)
	for _, hash := range []crypto.Hash{crypto.SHA256, crypto.SHA512} {
		var digest []byte
		switch hash {
		case crypto.SHA256:
			d := sha256.Sum256([]byte("x"))
			digest = d[:]
		case crypto.SHA512:
			d := sha512.Sum512([]byte("x"))
			digest = d[:]
		}
		sig, err := key.Sign(nil, digest, hash)
		if err != nil {
			t.Fatalf("%v: %v", hash, err)
		}
		if err := rsa.VerifyPKCS1v15(&private.PublicKey, hash, digest, sig); err != nil {
			t.Errorf("%v: %v", hash, err)
		}
	}
	if _, err := key.Sign(nil, make([]byte, 20), crypto.SHA1); err == nil {
		t.Error("SHA-1 was accepted")
	}
}
