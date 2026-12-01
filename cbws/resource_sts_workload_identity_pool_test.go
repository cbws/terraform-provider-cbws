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
	resource.AddTestSweepers("StsWorkloadIdentityPool", &resource.Sweeper{
		Name: "StsWorkloadIdentityPool",
		// Providers first. A provider is a resource of its own with its own
		// lifecycle, so sweeping the pool first would leave a provider sweep
		// with nothing to find and no way to report what it missed.
		Dependencies: []string{"StsWorkloadIdentityPoolProvider"},
		F:            testSweepStsWorkloadIdentityPool,
	})
}

// testSweepStsWorkloadIdentityPool deletes the test pools of
// $CBWS_PROJECT, including the ones already soft-deleted: the delete is soft,
// so a pool left behind by a failed run stays in state STATE_DELETED but its
// name, and the sweep's accounting of it, is exactly what the next run would
// collide with.
func testSweepStsWorkloadIdentityPool(region string) error {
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

	edges, err := pagination.Iterate(ctx, config.clientSts.PaginatePools(project, true))
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing workload identity pools: %s", err)
		return nil
	}

	for _, edge := range edges {
		pool := edge.Node.(sts.Pool)

		_, poolID, ok := parseWorkloadIdentityPoolName(pool.Name)
		if !ok || !isSweepableTestResource(poolID) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test pool: %s", pool.Name)

			continue
		}
		if pool.State == stspb.WorkloadIdentityPool_STATE_DELETED {
			continue
		}

		log.Printf("[INFO][SWEEPER_LOG] Sweeping workload identity pool: %s", pool.Name)

		if _, err := config.clientSts.DeletePool(ctx, pool.Name); err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete workload identity pool %s: %s", pool.Name, err)
		}
	}

	return nil
}

// TestAccStsWorkloadIdentityPool_create covers the lifecycle of a pool:
// create, read back, re-import, change the display name, and destroy, which
// for this resource is a soft delete.
func TestAccStsWorkloadIdentityPool_create(t *testing.T) {
	t.Parallel()

	poolID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckStsWorkloadIdentityPoolSoftDeleted,
		Steps: []resource.TestStep{
			{
				Config: testAccStsWorkloadIdentityPool(poolID, "Acceptance test pool"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckStsWorkloadIdentityPoolExists("cbws_sts_workload_identity_pool.acceptance"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "pool_id", poolID),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "display_name", "Acceptance test pool"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "state", "STATE_ACTIVE"),
					resource.TestCheckResourceAttrSet("cbws_sts_workload_identity_pool.acceptance", "create_time"),
				),
			},
			{
				ResourceName:      "cbws_sts_workload_identity_pool.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccStsWorkloadIdentityPool(poolID, "Changed"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "display_name", "Changed"),
				),
			},
			{
				ResourceName:      "cbws_sts_workload_identity_pool.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccStsWorkloadIdentityPool_undeleteOnCreate covers the recovery path: a
// pool destroyed outside the current state, and then named again by a new
// configuration, is undeleted and reconfigured rather than failing with
// ALREADY_EXISTS.
func TestAccStsWorkloadIdentityPool_undeleteOnCreate(t *testing.T) {
	t.Parallel()

	poolID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckStsWorkloadIdentityPoolSoftDeleted,
		Steps: []resource.TestStep{
			{
				Config: testAccStsWorkloadIdentityPool(poolID, "First generation"),
				Check:  testAccCheckStsWorkloadIdentityPoolExists("cbws_sts_workload_identity_pool.acceptance"),
			},
			{
				// Destroy outside Terraform's own bookkeeping, then let the
				// next apply recreate under the same id: the server answers
				// ALREADY_EXISTS, and the provider is expected to undelete.
				PreConfig: func() {
					config := testAccProvider.Meta().(*Config)
					name := sts.PoolResourceName(getTestProjectFromEnv(), poolID)
					if _, err := config.clientSts.DeletePool(context.Background(), name); err != nil {
						t.Fatalf("deleting the pool out of band: %v", err)
					}
				},
				Config: testAccStsWorkloadIdentityPool(poolID, "Second generation"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckStsWorkloadIdentityPoolExists("cbws_sts_workload_identity_pool.acceptance"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "display_name", "Second generation"),
					resource.TestCheckResourceAttr("cbws_sts_workload_identity_pool.acceptance", "state", "STATE_ACTIVE"),
				),
			},
		},
	})
}

func testAccCheckStsWorkloadIdentityPoolExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		config := testAccProvider.Meta().(*Config)
		pool, err := config.clientSts.GetPool(context.Background(), rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("error reading workload identity pool %s: %w", rs.Primary.ID, err)
		}
		if pool.Name != rs.Primary.ID {
			return fmt.Errorf("expected pool %q, got %q", rs.Primary.ID, pool.Name)
		}

		return nil
	}
}

// testAccCheckStsWorkloadIdentityPoolSoftDeleted replaces the usual
// NotFound-based CheckDestroy: deleting a pool never removes it, so the only
// thing left to assert is that it ended up in STATE_DELETED.
func testAccCheckStsWorkloadIdentityPoolSoftDeleted(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_sts_workload_identity_pool" || rs.Primary.ID == "" {
			continue
		}

		pool, err := config.clientSts.GetPool(context.Background(), rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("%s: unexpected error checking pool %s is deleted: %w", name, rs.Primary.ID, err)
		}
		if pool.State != stspb.WorkloadIdentityPool_STATE_DELETED {
			return fmt.Errorf("%s: pool %s was not left in STATE_DELETED", name, rs.Primary.ID)
		}
	}

	return nil
}

func testAccStsWorkloadIdentityPool(poolID, displayName string) string {
	return fmt.Sprintf(`
resource "cbws_sts_workload_identity_pool" "acceptance" {
  pool_id      = "%s"
  display_name = "%s"
}
`, poolID, displayName)
}
