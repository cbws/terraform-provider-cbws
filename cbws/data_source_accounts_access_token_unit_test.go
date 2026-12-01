package cbws

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestExpandScopes(t *testing.T) {
	t.Parallel()

	for label, tc := range map[string]struct {
		in   interface{}
		want []string
	}{
		"a list of scopes":   {in: []interface{}{"openid", "groups"}, want: []string{"openid", "groups"}},
		"an empty list":      {in: []interface{}{}, want: []string{}},
		"not a list at all":  {in: "openid", want: nil},
		"empty entries kept": {in: []interface{}{"openid", ""}, want: []string{"openid", ""}},
	} {
		t.Run(label, func(t *testing.T) {
			if got := expandScopes(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestAccessTokenSource pins which source a read answers from, which is the
// whole of what the scopes argument changes.
func TestAccessTokenSource(t *testing.T) {
	t.Parallel()

	held := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "held"})

	// Naming no scope answers from the source the provider already resolved.
	// That is what makes the token the same one every other resource acts as,
	// and what lets it be reused rather than reissued.
	t.Run("no scopes reuses the provider's own source", func(t *testing.T) {
		config := &Config{tokenSource: held}

		source, err := accessTokenSource(context.Background(), config, nil)
		if err != nil {
			t.Fatalf("accessTokenSource: %v", err)
		}

		token, err := source.Token()
		if err != nil {
			t.Fatalf("Token: %v", err)
		}
		if token.AccessToken != "held" {
			t.Errorf("got %q, want the provider's own token", token.AccessToken)
		}
	})

	// A token the provider was handed literally already exists, so there is
	// nothing to reissue it from. Refusing says so; building a source anyway
	// would drop the scopes and report a token that does not carry them.
	t.Run("scopes on a literal access_token are refused", func(t *testing.T) {
		config := &Config{tokenSource: staticTokenSource{held}}

		_, err := accessTokenSource(context.Background(), config, []string{"openid"})
		if err == nil {
			t.Fatal("got no error, want one")
		}
		if !strings.Contains(err.Error(), "access_token") {
			t.Errorf("error does not name the offending argument: %v", err)
		}
	})
}

// TestAccessTokenExpiryFormat covers the distinction the schema turns on: a
// credential that reports no expiry reads as empty rather than as the zero
// time, which would compare as long past in any precondition written on it.
func TestAccessTokenExpiryFormat(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 9, 27, 14, 5, 0, 0, time.UTC)

	for label, tc := range map[string]struct {
		token *oauth2.Token
		want  string
	}{
		"an expiry is RFC 3339 in UTC": {
			token: &oauth2.Token{AccessToken: "t", Expiry: at},
			want:  "2026-09-27T14:05:00Z",
		},
		"no expiry is empty, not the zero time": {
			token: &oauth2.Token{AccessToken: "t"},
			want:  "",
		},
	} {
		t.Run(label, func(t *testing.T) {
			got := ""
			if !tc.token.Expiry.IsZero() {
				got = tc.token.Expiry.UTC().Format(time.RFC3339)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestValidateScope is the guard against a configuration asking for scopes and
// being answered with the unscoped token. An empty list means "the provider's
// own", so an entry that renders as nothing has to be refused rather than
// dropped into that same meaning.
func TestValidateScope(t *testing.T) {
	t.Parallel()

	if _, errs := validateScope("openid", "scopes.0"); len(errs) != 0 {
		t.Errorf("a real scope: got %v, want no errors", errs)
	}
	if _, errs := validateScope("", "scopes.0"); len(errs) == 0 {
		t.Error("an empty scope: got no errors, want one")
	}
}

// TestScopedTokenSourceNeedsReissuableCredentials covers the case the identity
// guarantee turns on: a credential that hands over tokens rather than the key
// behind them cannot mint one for other scopes, and resolving again to get
// around that is what could quietly produce a token for somebody else.
func TestScopedTokenSourceNeedsReissuableCredentials(t *testing.T) {
	t.Parallel()

	config := &Config{tokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "held"})}

	_, err := config.scopedTokenSource(context.Background(), []string{"openid"})
	if err == nil {
		t.Fatal("got no error, want one")
	}
	if !strings.Contains(err.Error(), "credentials") {
		t.Errorf("error does not say what is missing: %v", err)
	}
}
