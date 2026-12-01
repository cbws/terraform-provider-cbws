package cbws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	ociname "github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"golang.org/x/oauth2"
)

// tokenGuard puts a Docker token service in front of an in-memory registry,
// the way the CBWS registry's token service sits in front of Harbor. Every
// request needs a token; a token carries exactly the scope it was asked for;
// and a DELETE is refused unless its token's scope includes the delete
// action, as Harbor refuses it.
type tokenGuard struct {
	registry http.Handler
	realm    string

	mu     sync.Mutex
	issued map[string]string
	scopes []string
}

func newTokenGuard(t *testing.T) (*tokenGuard, string) {
	t.Helper()

	guard := &tokenGuard{registry: registry.New(), issued: map[string]string{}}
	server := httptest.NewServer(guard)
	t.Cleanup(server.Close)
	guard.realm = server.URL + "/token"

	return guard, strings.TrimPrefix(server.URL, "http://")
}

func (g *tokenGuard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if r.URL.Path == "/token" {
		if user, _, ok := r.BasicAuth(); !ok || user != registryDockerUser {
			http.Error(w, "log in as "+registryDockerUser, http.StatusUnauthorized)

			return
		}
		scope := strings.Join(r.URL.Query()["scope"], " ")
		token := fmt.Sprintf("token-%d", len(g.issued))
		g.issued[token] = scope
		g.scopes = append(g.scopes, scope)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})

		return
	}

	scope, ok := g.issued[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="test"`, g.realm))
		http.Error(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`, http.StatusUnauthorized)

		return
	}
	if r.Method == http.MethodDelete && !grantsAction(scope, registryDeleteAction) {
		http.Error(w, `{"errors":[{"code":"UNAUTHORIZED","message":"action: delete"}]}`, http.StatusUnauthorized)

		return
	}

	g.registry.ServeHTTP(w, r)
}

// grantsAction reports whether a token scope, such as
// "repository:p/tf-test-1/app:push,pull", includes action.
func grantsAction(scope, action string) bool {
	for _, s := range strings.Fields(scope) {
		if slices.Contains(strings.Split(s[strings.LastIndex(s, ":")+1:], ","), action) {
			return true
		}
	}

	return false
}

func (g *tokenGuard) requested() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.scopes)
}

// TestRegistryDockerHelpers runs the Docker registry API helpers the acceptance
// suite uses against a token-guarded in-memory registry: a push, the read
// back, and the manifest delete, which has to log in for the delete action.
func TestRegistryDockerHelpers(t *testing.T) {
	guard, host := newTokenGuard(t)

	config := &Config{tokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"})}
	image := host + "/p/tf-test-1/app"
	ctx := context.Background()

	digest, err := pushTestImage(ctx, config, image+":"+testRegistryTag)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("push returned digest %q", digest)
	}

	if err := verifyTestImage(ctx, config, image, testRegistryTag, digest); err != nil {
		t.Errorf("verify of the pushed image: %v", err)
	}
	if err := verifyTestImage(ctx, config, image, testRegistryTag, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Error("verify of a digest nothing was pushed under succeeded")
	}

	// The guard is what makes the delete test mean anything: go-containerregistry's
	// own delete logs in for push,pull, and that has to be refused here as it is
	// by Harbor.
	ref, err := ociname.NewDigest(image + "@" + digest)
	if err != nil {
		t.Fatal(err)
	}
	auth := &authn.Basic{Username: registryDockerUser, Password: "t"}
	if err := remote.Delete(ref, remote.WithAuth(auth), remote.WithContext(ctx)); err == nil {
		t.Fatal("a delete logged in for push,pull went through, so the guard proves nothing")
	}

	if err := deleteTestManifest(ctx, config, image, digest); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if want := "repository:p/tf-test-1/app:delete"; !slices.Contains(guard.requested(), want) {
		t.Errorf("token scopes requested = %v, want %q among them", guard.requested(), want)
	}
	if err := verifyTestImage(ctx, config, image, testRegistryTag, digest); err == nil {
		t.Error("verify after the delete succeeded, want the manifest gone")
	}
}
