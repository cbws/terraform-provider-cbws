package cbws

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccAccountsAccessToken_read asserts the token is there and says nothing
// about its value, which is neither stable nor safe to write into an assertion.
//
// The expiry is not asserted on either. A credential that reports none reads as
// an empty string, and which of the two a run gets depends on how the acceptance
// account authenticates rather than on anything the provider decides.
func TestAccAccountsAccessToken_read(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: `data "cbws_accounts_access_token" "acceptance" {}`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.cbws_accounts_access_token.acceptance", "access_token"),
					resource.TestCheckResourceAttrSet("data.cbws_accounts_access_token.acceptance", "id"),
				),
			},
			// Scopes take a different path through the provider: a source of
			// their own rather than the one it is already holding, so the read
			// can fail here while the one above passes.
			{
				Config: `
data "cbws_accounts_access_token" "scoped" {
  scopes = ["openid"]
}
`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.cbws_accounts_access_token.scoped", "access_token"),
					resource.TestCheckResourceAttr("data.cbws_accounts_access_token.scoped", "scopes.#", "1"),
					resource.TestCheckResourceAttr("data.cbws_accounts_access_token.scoped", "scopes.0", "openid"),
				),
			},
		},
	})
}
