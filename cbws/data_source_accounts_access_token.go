package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"golang.org/x/oauth2"
)

// dataSourceAccountsAccessToken hands out the OAuth2 access token the provider
// is already authenticating with, so a configuration can pass it to a provider
// that speaks to CBWS-issued credentials without going through a subprocess.
//
// The whole of it is the token source Config resolved at LoadAndValidate, which
// is what makes the answer the same identity every other resource here acts as.
// It is deliberately not a second credential lookup: a data source that
// resolved its own would authenticate as whoever it happened to find and report
// that nowhere, and the two would drift the moment `access_token` or
// `credentials` was set on the provider.
//
// Named for the CLI command that does the same job, `cbws accounts
// access-token`, and placed under `accounts` for the reason given on
// dataSourceAccountsWhoAmI: which identity is in effect is an authentication
// question.
func dataSourceAccountsAccessToken() *schema.Resource {
	return &schema.Resource{
		Description: "The OAuth2 access token the provider is authenticating with. Use it to " +
			"configure another provider that talks to CBWS, most often `kubernetes` pointed at " +
			"a `cbws_k8s_cluster`.\n\n" +
			"The token is the provider's own, so whatever reads it acts as the identity every " +
			"other resource here acts as. It is reused rather than minted per read: the token " +
			"source refreshes only once the token it holds is spent, so repeating this in one " +
			"configuration costs nothing.\n\n" +
			"Two things follow from a token being a value in the graph rather than a subprocess, " +
			"and both are worth knowing before this is relied on:\n\n" +
			"- **It is written to state, and to anything else the run produces.** Terraform " +
			"stores a data source's result like any other, so the state file holds a working " +
			"credential until the token expires, and so does a saved plan file and the output " +
			"of `tofu show -json`. Every one of those should be treated as holding a " +
			"credential.\n" +
			"- **It is read when the plan is made and spent when the plan is applied.** Where " +
			"those are separate steps, which is any pipeline running `tofu plan -out` and " +
			"applying the saved plan later, the token can lapse in between, and nothing in the " +
			"configuration closes that gap: the saved plan carries the token as it was read, so " +
			"an assertion on `expires_at` is evaluated against that same plan-time value " +
			"whether it is written as a `check` or a `precondition`. An `exec` credential " +
			"plugin avoids the gap entirely, being read when the credential is used rather than " +
			"at either point, at the cost of needing the CBWS CLI on the PATH. `expires_at` is " +
			"worth exporting to look at when a run is rejected, rather than to guard with.",

		ReadContext: withDiag(dataSourceAccountsAccessTokenRead),

		// No Timeouts block. A deadline here would bound almost nothing:
		// oauth2.TokenSource.Token() takes no context, so neither Terraform nor
		// this provider can cut short the request that refreshes a token, and a
		// knob that looks like it bounds the read while bounding none of it is
		// worse than its absence.

		Schema: map[string]*schema.Schema{
			"scopes": {
				Type:     schema.TypeList,
				Optional: true,
				Elem: &schema.Schema{
					Type:         schema.TypeString,
					ValidateFunc: validateScope,
				},
				Description: "The OAuth2 scopes to set on the access token, instead of the " +
					"provider's `scopes`. Defaults to an empty list, which requests none and " +
					"leaves the token source to decide.\n\n" +
					"Naming any scope means the token is issued for them rather than taken from " +
					"the source the provider is already holding, so it is minted on each read " +
					"instead of reused.\n\n" +
					"It needs credentials the token can be reissued from, which means the " +
					"provider configured with `credentials`, or a service account key found by " +
					"the default lookup. The other ways of authenticating hand over tokens " +
					"rather than the key behind them and are refused: a literal `access_token` " +
					"is already issued, and a CLI login or the metadata service carries nothing " +
					"to mint a differently scoped token with. Reissuing is what keeps the token " +
					"the same principal the provider authenticates as, so resolving credentials " +
					"again to work around it is the one thing this must not do.",
			},
			"access_token": {
				Type:      schema.TypeString,
				Computed:  true,
				Sensitive: true,
				Description: "The bearer token itself. Marked sensitive, so it is redacted from " +
					"plan output; that hides it from a terminal and not from state.",
			},
			"expires_at": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "When the token stops being accepted, as RFC 3339, or empty when " +
					"the credential in force does not report an expiry, which is what a token " +
					"handed to the provider through `access_token` does.\n\n" +
					"Empty means unknown rather than unlimited. Every service that verifies a " +
					"platform token requires it to carry an expiry and refuses one that does " +
					"not, so a token with no reported expiry still stops working; this only " +
					"says the provider was not told when.",
			},
		},
	}
}

func dataSourceAccountsAccessTokenRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	if config.tokenSource == nil {
		return fmt.Errorf("the provider has no credentials resolved, so there is no access token to hand out")
	}

	source, err := accessTokenSource(ctx, config, expandScopes(d.Get("scopes")))
	if err != nil {
		return err
	}

	// Token refreshes when what it holds is spent and returns the held one
	// otherwise, so the default path answers with the provider's current token
	// rather than a new one.
	token, err := source.Token()
	if err != nil {
		return fmt.Errorf("error obtaining an access token: %w", err)
	}

	// Refused here rather than written out. An empty or expired token reaches
	// whatever consumes it and fails there, where the error names that
	// provider's endpoint and says nothing about where the credential came
	// from.
	if !token.Valid() {
		return fmt.Errorf(
			"the resolved credentials produced no usable access token: it is empty or already expired")
	}

	// Empty rather than the zero time, which would read as an expiry in the
	// year 1 and compare as long past in any precondition written against it.
	expiresAt := ""
	if !token.Expiry.IsZero() {
		expiresAt = token.Expiry.UTC().Format(time.RFC3339)
	}

	// The expiry, so the ID moves when the token behind it is replaced and
	// holds still while one token is reused. It is not the token: an ID is
	// written to state unredacted and shown in plan output.
	id := expiresAt
	if id == "" {
		id = "unknown-expiry"
	}
	d.SetId(id)

	_ = d.Set("access_token", token.AccessToken)
	_ = d.Set("expires_at", expiresAt)

	return nil
}

// accessTokenSource picks the token source the read answers from.
//
// Naming no scope is the ordinary case and answers from the source the provider
// resolved once, which is what makes the token the same one every other
// resource is acting as and what lets it be reused rather than reissued.
//
// Naming scopes has to build a source of its own, because scopes are fixed when
// a source is made rather than asked for per token.
func accessTokenSource(ctx context.Context, config *Config, scopes []string) (oauth2.TokenSource, error) {
	if len(scopes) == 0 {
		return config.tokenSource, nil
	}

	// A token handed to the provider literally is a token that already exists.
	// There is nothing to reissue it from, so scopes would be silently dropped
	// and the read would report a token that does not carry them. staticTokenSource
	// is wrapped around exactly this case so it can be recognised here.
	if _, static := config.tokenSource.(staticTokenSource); static {
		return nil, fmt.Errorf(
			"scopes cannot be applied to a token the provider was given directly through " +
				"`access_token`: it is already issued, so it cannot be reissued for other scopes. " +
				"Drop `scopes` here, or configure the provider with `credentials` instead")
	}

	return config.scopedTokenSource(ctx, scopes)
}

// expandScopes reads the scope list a configuration names. A list rather than a
// set, matching the provider's own `scopes`, because the order is what the
// token request carries and there is nothing to be gained from reordering it.
func expandScopes(v interface{}) []string {
	values, ok := v.([]interface{})
	if !ok {
		return nil
	}

	scopes := make([]string, 0, len(values))
	for _, value := range values {
		scope, ok := value.(string)
		if !ok {
			continue
		}
		scopes = append(scopes, scope)
	}

	return scopes
}

// validateScope refuses an empty scope at plan time.
//
// Dropping it instead would be worse than it looks: a list holding nothing but
// empty strings would come out empty, and an empty list is the request for the
// provider's own token, so a configuration asking for scopes would silently be
// answered with the unscoped one.
func validateScope(v interface{}, k string) (ws []string, errs []error) {
	if scope, _ := v.(string); scope == "" {
		errs = append(errs, fmt.Errorf("%q: a scope cannot be empty", k))
	}

	return
}
