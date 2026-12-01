package cbws

import (
	"context"
	"fmt"
	"log"
	"os"
	"testing"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

func init() {
	resource.AddTestSweepers("K8sNodePool", &resource.Sweeper{
		Name: "K8sNodePool",
		F:    testSweepK8sNodePool,
	})
}

// testSweepK8sNodePool removes test node pools from every cluster of the test
// project. Clusters are never swept, so only the pool's own name says whether
// it was left behind by a test.
func testSweepK8sNodePool(region string) error {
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

	clusters, err := testK8sClusters(ctx, config)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing clusters: %s", err)

		// Nil rather than the error: a sweep that cannot list is a sweep with
		// nothing to do, and failing here would fail the whole nightly run over
		// a service this account may not be able to reach at all.
		return nil
	}

	for _, cluster := range clusters {
		edges, err := pagination.Iterate(ctx, config.clientK8s.PaginateNodePools(cluster.Name))
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error listing node pools of %s: %s", cluster.Name, err)

			continue
		}

		for _, edge := range edges {
			nodePool := edge.Node.(k8s.NodePool)

			_, nodePoolID, ok := parseNodePoolName(nodePool.Name)
			if !ok {
				log.Printf("[INFO][SWEEPER_LOG] Not sweeping unparseable node pool name: %s", nodePool.Name)

				continue
			}
			if !isSweepableTestResource(nodePoolID) {
				log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test node pool: %s", nodePool.Name)

				continue
			}

			log.Printf("[INFO][SWEEPER_LOG] Sweeping node pool: %s", nodePool.Name)

			operation, err := config.clientK8s.DeleteNodePool(ctx, nodePool.Name)
			if err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete node pool %s: %s", nodePool.Name, err)

				continue
			}
			if _, err := waitForOperation(ctx, config.clientK8s.Longrunning(), operation,
				config.synchronousTimeout(), fmt.Sprintf("deletion of node pool %s", nodePool.Name)); err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed waiting on node pool %s deletion: %s", nodePool.Name, err)
			}
		}
	}

	return nil
}

// TestAccK8sNodePool_create builds a pool inside the test cluster, which cannot
// be created through the API and so is referenced by name.
//
// The later steps are the two updates that must not replace the pool: growing
// it, and handing its size over to autoscaling.
func TestAccK8sNodePool_create(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)
	machineType := getTestMachineTypeFromEnv(cluster.region)
	nodePoolID := fmt.Sprintf("%s-np-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sNodePoolDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccK8sNodePool_fixedSize(cluster.name, nodePoolID, machineType, 1),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sNodePoolExists("cbws_k8s_node_pool.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "node_pool_id", nodePoolID),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "machine_type", machineType),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "node_count", "1"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "cluster", cluster.name),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "state", "STATE_ACTIVE"),
				),
			},
			{
				ResourceName:      "cbws_k8s_node_pool.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccK8sNodePool_fixedSize(cluster.name, nodePoolID, machineType, 2),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sNodePoolExists("cbws_k8s_node_pool.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "node_count", "2"),
				),
			},
			// A minimum of zero is deliberate: it is a real value the schema
			// must not drop as if it were unset.
			{
				Config: testAccK8sNodePool_autoscaled(cluster.name, nodePoolID, machineType),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sNodePoolExists("cbws_k8s_node_pool.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "autoscaling.0.enabled", "true"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "autoscaling.0.min_node_count", "0"),
					resource.TestCheckResourceAttr("cbws_k8s_node_pool.acceptance", "autoscaling.0.max_node_count", "3"),
				),
			},
		},
	})
}

func testAccK8sNodePool_fixedSize(cluster, nodePoolID, machineType string, nodeCount int) string {
	return fmt.Sprintf(`
resource "cbws_k8s_node_pool" "acceptance" {
  cluster      = "%s"
  node_pool_id = "%s"
  machine_type = "%s"
  node_count   = %d
}
`, cluster, nodePoolID, machineType, nodeCount)
}

func testAccK8sNodePool_autoscaled(cluster, nodePoolID, machineType string) string {
	return fmt.Sprintf(`
resource "cbws_k8s_node_pool" "acceptance" {
  cluster      = "%s"
  node_pool_id = "%s"
  machine_type = "%s"

  autoscaling {
    enabled        = true
    min_node_count = 0
    max_node_count = 3
  }
}
`, cluster, nodePoolID, machineType)
}

func testAccCheckK8sNodePoolExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		if _, _, ok := parseNodePoolName(rs.Primary.ID); !ok {
			return fmt.Errorf("ID %q is not a node pool resource name", rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)

		if _, err := config.clientK8s.GetNodePool(context.Background(), rs.Primary.ID); err != nil {
			return fmt.Errorf("error reading node pool %s: %w", rs.Primary.ID, err)
		}

		return nil
	}
}

func testAccCheckK8sNodePoolDestroyed(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for _, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_k8s_node_pool" {
			continue
		}

		_, err := config.clientK8s.GetNodePool(context.Background(), rs.Primary.ID)
		if err == nil {
			return fmt.Errorf("node pool %s still exists", rs.Primary.ID)
		}
		if !isNotFound(err) {
			return fmt.Errorf("error checking node pool %s is gone: %w", rs.Primary.ID, err)
		}
	}

	return nil
}

// getTestMachineTypeFromEnv names the machine type the node pool cases build
// their nodes from.
//
// The default assumes the region's first zone, because a machine type's zone is
// part of its identity and has to belong to the cluster's region. Override it
// with CBWS_K8S_MACHINE_TYPE where that assumption does not hold, or to run the
// suite against a different size.
func getTestMachineTypeFromEnv(region string) string {
	if machineType := os.Getenv("CBWS_K8S_MACHINE_TYPE"); machineType != "" {
		return machineType
	}

	return fmt.Sprintf("zones/%s-1/types/g4.4", region)
}
