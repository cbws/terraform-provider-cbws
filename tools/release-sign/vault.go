package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// vault is the part of the Vault HTTP API the tool uses: a JWT login and a transit key.
type vault struct {
	addr   string
	token  string
	client *http.Client
}

func (v *vault) do(ctx context.Context, method, path string, body, out interface{}) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(v.addr, "/")+"/v1/"+path, reader)
	if err != nil {
		return err
	}
	if v.token != "" {
		req.Header.Set("X-Vault-Token", v.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, out)
}

// login exchanges a JWT, such as a GitLab ID token, for a Vault token on the JWT auth method
// mounted at path.
func (v *vault) login(ctx context.Context, path, role, jwt string) error {
	var resp struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := v.do(ctx, http.MethodPost, path+"/login", map[string]string{"role": role, "jwt": jwt}, &resp); err != nil {
		return fmt.Errorf("logging in to Vault as %s: %w", role, err)
	}
	if resp.Auth.ClientToken == "" {
		return fmt.Errorf("logging in to Vault as %s: no token in the response", role)
	}
	v.token = resp.Auth.ClientToken
	return nil
}

// transitKey is one version of an RSA transit key. It implements crypto.Signer, signing in Vault, so
// the private key never leaves it.
type transitKey struct {
	vault   *vault
	mount   string
	name    string
	version int
	created time.Time
	public  *rsa.PublicKey
	ctx     context.Context
}

// readTransitKey reads the public half of a version of the transit key name in mount. Version 0
// means the latest.
func readTransitKey(ctx context.Context, v *vault, mount, name string, version int) (*transitKey, error) {
	var resp struct {
		Data struct {
			Type          string `json:"type"`
			LatestVersion int    `json:"latest_version"`
			Keys          map[string]struct {
				CreationTime time.Time `json:"creation_time"`
				PublicKey    string    `json:"public_key"`
			} `json:"keys"`
		} `json:"data"`
	}
	if err := v.do(ctx, http.MethodGet, mount+"/keys/"+name, nil, &resp); err != nil {
		return nil, fmt.Errorf("reading the transit key: %w", err)
	}
	if !strings.HasPrefix(resp.Data.Type, "rsa-") {
		return nil, fmt.Errorf("transit key %s/%s is %s; only RSA keys are supported", mount, name, resp.Data.Type)
	}
	if version == 0 {
		version = resp.Data.LatestVersion
	}
	key, ok := resp.Data.Keys[strconv.Itoa(version)]
	if !ok {
		return nil, fmt.Errorf("transit key %s/%s has no version %d", mount, name, version)
	}
	block, _ := pem.Decode([]byte(key.PublicKey))
	if block == nil {
		return nil, fmt.Errorf("transit key %s/%s version %d: public key is not PEM", mount, name, version)
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("transit key %s/%s version %d: %w", mount, name, version, err)
	}
	public, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("transit key %s/%s version %d: public key is %T, not RSA", mount, name, version, parsed)
	}
	return &transitKey{
		vault:   v,
		mount:   mount,
		name:    name,
		version: version,
		// OpenPGP stores the creation time in seconds, and it is part of the key's fingerprint.
		created: key.CreationTime.Truncate(time.Second),
		public:  public,
		ctx:     ctx,
	}, nil
}

func (k *transitKey) Public() crypto.PublicKey {
	return k.public
}

var transitHashes = map[crypto.Hash]string{
	crypto.SHA256: "sha2-256",
	crypto.SHA384: "sha2-384",
	crypto.SHA512: "sha2-512",
}

// Sign signs digest with RSASSA-PKCS1-v1_5, which is the RSA signature OpenPGP uses. The hash algorithm
// goes in the body rather than the path, so a policy on <mount>/sign/<name> covers it.
func (k *transitKey) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	hash, ok := transitHashes[opts.HashFunc()]
	if !ok {
		return nil, fmt.Errorf("hash %v is not supported", opts.HashFunc())
	}
	var resp struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	err := k.vault.do(k.ctx, http.MethodPost, k.mount+"/sign/"+k.name, map[string]interface{}{
		"input":               base64.StdEncoding.EncodeToString(digest),
		"prehashed":           true,
		"hash_algorithm":      hash,
		"signature_algorithm": "pkcs1v15",
		"key_version":         k.version,
	}, &resp)
	if err != nil {
		return nil, fmt.Errorf("signing with the transit key: %w", err)
	}
	prefix := fmt.Sprintf("vault:v%d:", k.version)
	if !strings.HasPrefix(resp.Data.Signature, prefix) {
		return nil, fmt.Errorf("transit signature is not from version %d", k.version)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(resp.Data.Signature, prefix))
	if err != nil {
		return nil, fmt.Errorf("decoding the transit signature: %w", err)
	}
	// A signature that does not verify would only be caught by the registry, after the release.
	if err := rsa.VerifyPKCS1v15(k.public, opts.HashFunc(), digest, sig); err != nil {
		return nil, fmt.Errorf("transit signature does not verify: %w", err)
	}
	return sig, nil
}
