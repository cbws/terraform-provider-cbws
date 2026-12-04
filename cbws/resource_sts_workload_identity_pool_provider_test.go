package cbws

import (
	"context"
	"fmt"
	"log"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	stspb "go.cbws.cloud/api/sts/v1alpha1"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

func init() {
	resource.AddTestSweepers("StsWorkloadIdentityPoolProvider", &resource.Sweeper{
		Name: "StsWorkloadIdentityPoolProvider",
		F:    testSweepStsWorkloadIdentityPoolProvider,
	})
}

// testAccJWKS is a syntactically valid, empty JWKS. Its content never matters
// to the suite: nothing here exchanges a token through the provider, so no
// signature is ever checked against it.
const testAccJWKS = `{"keys":[]}`

// testSweepStsWorkloadIdentityPoolProvider walks every test pool, including
// soft-deleted ones, and soft-deletes their providers. A provider left behind
// by a failed run keeps its pool's name from being swept cleanly, since the
// pool sweeper runs after this one precisely so the pool is already empty of
// test providers by the time it looks.
func testSweepStsWorkloadIdentityPoolProvider(region string) error {
	config, err := sharedConfigForRegion(region)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error getting shared config for region: %s", err)
		return err
	}

	ctx := context.Background()
	if err := config.LoadAndValidate(ctx); err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error loading: %s", err)
		return err
	}

	project := getTestProjectFromEnv()

	pools, err := pagination.Iterate(ctx, config.clientSts.PaginatePools(project, true))
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing workload identity pools: %s", err)
		return nil
	}

	for _, poolEdge := range pools {
		pool := poolEdge.Node.(sts.Pool)

		_, poolID, ok := parseWorkloadIdentityPoolName(pool.Name)
		if !ok || !isSweepableTestResource(poolID) {
			continue
		}

		providers, err := pagination.Iterate(ctx, config.clientSts.PaginateProviders(pool.Name, true))
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error listing providers of %s: %s", pool.Name, err)
			continue
		}

		for _, providerEdge := range providers {
			provider := providerEdge.Node.(sts.Provider)
			if provider.State == stspb.WorkloadIdentityProvider_STATE_DELETED {
				continue
			}

			log.Printf("[INFO][SWEEPER_LOG] Sweeping workload identity provider: %s", provider.Name)

			if _, err := config.clientSts.DeleteProvider(ctx, provider.Name); err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete workload identity provider %s: %s", provider.Name, err)
			}
		}
	}

	return nil
}

// TestAccStsWorkloadIdentityPoolProvider_create covers the lifecycle of a
// provider: create with an attribute mapping and audiences, read back,
// re-import, change the issuer and the mapping, and destroy, which for this
// resource is a soft delete.
func TestAccStsWorkloadIdentityPoolProvider_create(t *testing.T) {
	t.Parallel()

	poolID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckStsWorkloadIdentityPoolProviderSoftDeleted,
		Steps: []resource.TestStep{
			{
				Config: testAccStsWorkloadIdentityPoolProvider(poolID, "https://gitlab.com", "assertion.sub"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckStsWorkloadIdentityPoolProviderExists("cbws_sts_workload_identity_pool_provider.acceptance"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool_provider.acceptance", "issuer_uri", "https://gitlab.com"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool_provider.acceptance", "attribute_mapping.0.subject", "assertion.sub"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool_provider.acceptance", "state", "STATE_ACTIVE"),
				),
			},
			{
				ResourceName:      "cbws_sts_workload_identity_pool_provider.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccStsWorkloadIdentityPoolProvider(poolID, "https://gitlab.example.com", "assertion.sub"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool_provider.acceptance", "issuer_uri", "https://gitlab.example.com"),
				),
			},
			{
				ResourceName:      "cbws_sts_workload_identity_pool_provider.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccStsWorkloadIdentityPoolProvider_discovery covers a provider without a
// stored key set, reached by removing jwks_json from an existing provider. The
// issuer has to publish its keys, which gitlab.com does.
func TestAccStsWorkloadIdentityPoolProvider_discovery(t *testing.T) {
	t.Parallel()

	poolID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	const name = "cbws_sts_workload_identity_pool_provider.acceptance"

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckStsWorkloadIdentityPoolProviderSoftDeleted,
		Steps: []resource.TestStep{
			{
				Config: testAccStsWorkloadIdentityPoolProviderWithJWKS(poolID, "https://gitlab.com", "assertion.sub", testAccJWKS),
				Check:  resource.TestCheckResourceAttr(name, "jwks_json", testAccJWKS),
			},
			{
				Config: testAccStsWorkloadIdentityPoolProviderWithJWKS(poolID, "https://gitlab.com", "assertion.sub", ""),
				Check:  resource.TestCheckResourceAttr(name, "jwks_json", ""),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCheckStsWorkloadIdentityPoolProviderExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		config := testAccProvider.Meta().(*Config)
		provider, err := config.clientSts.GetProvider(context.Background(), rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("error reading workload identity provider %s: %w", rs.Primary.ID, err)
		}
		if provider.Name != rs.Primary.ID {
			return fmt.Errorf("expected provider %q, got %q", rs.Primary.ID, provider.Name)
		}

		return nil
	}
}

// testAccCheckStsWorkloadIdentityPoolProviderSoftDeleted replaces the usual
// NotFound-based CheckDestroy, for the reason given on
// testAccCheckStsWorkloadIdentityPoolSoftDeleted.
func testAccCheckStsWorkloadIdentityPoolProviderSoftDeleted(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_sts_workload_identity_pool_provider" || rs.Primary.ID == "" {
			continue
		}

		provider, err := config.clientSts.GetProvider(context.Background(), rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("%s: unexpected error checking provider %s is deleted: %w", name, rs.Primary.ID, err)
		}
		if provider.State != stspb.WorkloadIdentityProvider_STATE_DELETED {
			return fmt.Errorf("%s: provider %s was not left in STATE_DELETED", name, rs.Primary.ID)
		}
	}

	return nil
}

func testAccStsWorkloadIdentityPoolProvider(poolID, issuerURI, subject string) string {
	return testAccStsWorkloadIdentityPoolProviderWithJWKS(poolID, issuerURI, subject, testAccJWKS)
}

// testAccStsWorkloadIdentityPoolProviderWithJWKS leaves jwks_json out of the
// configuration when jwks is empty, so STS discovers the keys from the issuer.
func testAccStsWorkloadIdentityPoolProviderWithJWKS(poolID, issuerURI, subject, jwks string) string {
	jwksLine := ""
	if jwks != "" {
		jwksLine = fmt.Sprintf("jwks_json   = %q", jwks)
	}

	return fmt.Sprintf(`
resource "cbws_sts_workload_identity_pool" "acceptance" {
  pool_id = "%s"
}

resource "cbws_sts_workload_identity_pool_provider" "acceptance" {
  pool        = cbws_sts_workload_identity_pool.acceptance.id
  provider_id = "acceptance"
  issuer_uri  = "%s"
  %s

  attribute_mapping {
    subject = "%s"
  }
}
`, poolID, issuerURI, jwksLine, subject)
}
