package cbws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	serviceaccount "go.cbws.cloud/sdk/oauth2/service-account"
)

// TestConfigCredentialsOutliveTheConfigureCall fetches a token from a key file
// after the context LoadAndValidate ran on has ended, as every API call after
// ConfigureProvider does. The token source fetches on the context it was built
// with, so a request's context would fail these fetches and a nil one makes the
// SDK panic.
func TestConfigCredentialsOutliveTheConfigureCall(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"t","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(endpoint.Close)
	t.Setenv(serviceaccount.TokenURLEnvVar, endpoint.URL)

	config := &Config{Credentials: testFakeCredentialsPath, Project: "my-gce-project"}

	ctx, cancel := context.WithCancel(context.Background())
	if err := config.LoadAndValidate(ctx); err != nil {
		t.Fatalf("LoadAndValidate: %v", err)
	}
	cancel()

	token, err := config.tokenSource.Token()
	if err != nil {
		t.Fatalf("token after the configure call ended: %v", err)
	}
	if token.AccessToken != "t" {
		t.Errorf("got token %q, want the endpoint's", token.AccessToken)
	}
}

// TestConfigCredentialsFromExternalAccount configures the provider with a
// workload identity configuration instead of a key, inline as well as by
// path, and checks that its token comes from exchanging the subject token the
// configuration points at.
func TestConfigCredentialsFromExternalAccount(t *testing.T) {
	const audience = "projects/my-project/workloadIdentityPools/ci/providers/gitlab"

	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse STS request: %v", err)
		}
		if got := r.PostForm.Get("subject_token"); got != "subject" {
			t.Errorf("got subject token %q, want the file's", got)
		}
		if got := r.PostForm.Get("audience"); got != audience {
			t.Errorf("got audience %q, want %q", got, audience)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"federated","token_type":"Bearer","expires_in":600}`))
	}))
	t.Cleanup(sts.Close)

	dir := t.TempDir()
	subjectTokenPath := filepath.Join(dir, "id-token")
	if err := os.WriteFile(subjectTokenPath, []byte("subject"), 0o600); err != nil {
		t.Fatal(err)
	}

	configuration, err := json.Marshal(map[string]any{
		"type":               "external_account",
		"audience":           audience,
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          sts.URL,
		"credential_source":  map[string]string{"file": subjectTokenPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	configurationPath := filepath.Join(dir, "external-account.json")
	if err := os.WriteFile(configurationPath, configuration, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, credentials := range map[string]string{
		"inline": string(configuration),
		"path":   configurationPath,
	} {
		t.Run(name, func(t *testing.T) {
			if _, es := validateCredentials(credentials, "credentials"); len(es) != 0 {
				t.Fatalf("validateCredentials: %v", es)
			}

			config := &Config{Credentials: credentials, Project: "my-project"}
			if err := config.LoadAndValidate(context.Background()); err != nil {
				t.Fatalf("LoadAndValidate: %v", err)
			}

			token, err := config.tokenSource.Token()
			if err != nil {
				t.Fatalf("token: %v", err)
			}
			if token.AccessToken != "federated" {
				t.Errorf("got token %q, want the one STS issued", token.AccessToken)
			}
		})
	}
}
