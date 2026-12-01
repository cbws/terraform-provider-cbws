package cbws

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// No cluster sweeper: clusters cannot be deleted through the API, and the suites
// only ever import one that already exists.

// testK8sClusterEnvVar names the existing cluster the cluster, node pool and node
// suites work on, as projects/{project}/regions/{region}/clusters/{cluster_id}.
// Clusters cannot be created through the API, so the suites import one rather
// than building their own. The cluster suite rewrites its control plane
// settings, logging and access, so it has to be a cluster kept for tests.
const testK8sClusterEnvVar = "CBWS_K8S_CLUSTER"

// testK8sClusterRef is the cluster testK8sClusterEnvVar names, split into the
// parts a configuration declares. The suites using it do not run in parallel,
// because changes to one cluster are carried out one at a time.
type testK8sClusterRef struct {
	name, project, region, clusterID string
}

// getTestK8sClusterFromEnv skips the suite when no cluster is configured, the
// same way getTestOrgFromEnv does for the organization.
func getTestK8sClusterFromEnv(t *testing.T) testK8sClusterRef {
	skipIfEnvNotSet(t, testK8sClusterEnvVar)

	name := os.Getenv(testK8sClusterEnvVar)
	project, region, clusterID, ok := parseClusterName(name)
	if !ok {
		t.Fatalf("%s is %q, want projects/{project}/regions/{region}/clusters/{cluster_id}", testK8sClusterEnvVar, name)
	}

	return testK8sClusterRef{name: name, project: project, region: region, clusterID: clusterID}
}

// testK8sClusters lists every cluster of the test project, in every region, for
// the node pool sweeper, which needs the set to find the pools hanging off them.
func testK8sClusters(ctx context.Context, config *Config) ([]k8s.Cluster, error) {
	edges, err := pagination.Iterate(ctx,
		config.clientK8s.PaginateClusters(getTestProjectFromEnv(), k8s.RegionsWildcard))
	if err != nil {
		return nil, err
	}

	clusters := make([]k8s.Cluster, 0, len(edges))
	for _, edge := range edges {
		clusters = append(clusters, edge.Node.(k8s.Cluster))
	}

	return clusters, nil
}

// testAccK8sClusterImportStep brings the test cluster under the configuration,
// which is the only way a cluster gets into a state. The importer has to write
// the project, the region and the short name back out of the resource name, or
// the next plan proposes a replacement, which would fail.
func testAccK8sClusterImportStep(cluster testK8sClusterRef, config string) resource.TestStep {
	return resource.TestStep{
		Config:             config,
		ResourceName:       "cbws_k8s_cluster.acceptance",
		ImportState:        true,
		ImportStateId:      cluster.name,
		ImportStatePersist: true,
	}
}

// TestAccK8sCluster_update covers a cluster through import, update and destroy.
// The destroy only forgets the cluster, which testAccCheckK8sClusterKept
// asserts.
func TestAccK8sCluster_update(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sClusterKept(cluster),
		Steps: []resource.TestStep{
			testAccK8sClusterImportStep(cluster, testAccK8sCluster_basic(cluster)),
			{
				Config: testAccK8sCluster_basic(cluster),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance", "cluster_id", cluster.clusterID),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance", "region", cluster.region),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance", "project", cluster.project),
					resource.TestCheckResourceAttrSet("cbws_k8s_cluster.acceptance", "endpoint"),
					resource.TestCheckResourceAttrSet("cbws_k8s_cluster.acceptance", "version"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance", "state", "STATE_ACTIVE"),
				),
			},
			// The autoscaler settings are the mutable part that can be moved
			// without waiting for a control plane to roll, so this is the case
			// that proves an update is an update rather than a replacement.
			{
				Config: testAccK8sCluster_tunedAutoscaler(cluster),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane.0.cluster_autoscaler.0.scale_down_unneeded_time", "20m"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane.0.cluster_autoscaler.0.skip_nodes_with_system_pods", "false"),
					// Named nowhere, so the cluster names it nowhere and runs
					// the platform's default. An empty string here is the
					// assertion that the provider did not pin a default by
					// writing today's value back.
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane.0.cluster_autoscaler.0.expander", ""),
				),
			},
			// Back to the bare configuration. Every setting the previous step
			// named goes back to the platform's default, which is a write of
			// its own rather than a no-op.
			{
				Config: testAccK8sCluster_basic(cluster),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane.0.cluster_autoscaler.0.scale_down_unneeded_time", ""),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane.0.cluster_autoscaler.0.skip_nodes_with_system_pods", ""),
				),
			},
		},
	})
}

func testAccK8sCluster_basic(cluster testK8sClusterRef) string {
	return fmt.Sprintf(`
resource "cbws_k8s_cluster" "acceptance" {
  project    = "%s"
  region     = "%s"
  cluster_id = "%s"

  control_plane {
    cluster_autoscaler {}
  }
}
`, cluster.project, cluster.region, cluster.clusterID)
}

func testAccK8sCluster_tunedAutoscaler(cluster testK8sClusterRef) string {
	return fmt.Sprintf(`
resource "cbws_k8s_cluster" "acceptance" {
  project    = "%s"
  region     = "%s"
  cluster_id = "%s"

  control_plane {
    cluster_autoscaler {
      scale_down_unneeded_time    = "20m"
      skip_nodes_with_system_pods = "false"
    }
  }
}
`, cluster.project, cluster.region, cluster.clusterID)
}

func testAccCheckK8sClusterExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		if _, _, _, ok := parseClusterName(rs.Primary.ID); !ok {
			return fmt.Errorf("ID %q is not a cluster resource name", rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)

		if _, err := config.clientK8s.GetCluster(context.Background(), rs.Primary.ID); err != nil {
			return fmt.Errorf("error reading cluster %s: %w", rs.Primary.ID, err)
		}

		return nil
	}
}

// testAccCheckK8sClusterKept checks that destroying the resource left the
// cluster running, since a destroy only forgets it.
func testAccCheckK8sClusterKept(cluster testK8sClusterRef) resource.TestCheckFunc {
	return func(*terraform.State) error {
		config := testAccProvider.Meta().(*Config)

		if _, err := config.clientK8s.GetCluster(context.Background(), cluster.name); err != nil {
			return fmt.Errorf("cluster %s should still exist after the destroy: %w", cluster.name, err)
		}

		return nil
	}
}

// TestAccK8sCluster_controlPlaneLogging covers the one mutable field on a
// cluster that does not replace the control plane, and the one whose empty
// value is a request rather than an absence.
//
// The last step is the one that earns its place. Emptying the set has to reach
// the API as "collect nothing" rather than as "leave this alone", which is why
// the field is Optional without Computed and why the update is driven by the
// set having changed rather than by it holding anything.
func TestAccK8sCluster_controlPlaneLogging(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sClusterKept(cluster),
		Steps: []resource.TestStep{
			testAccK8sClusterImportStep(cluster, testAccK8sCluster_basic(cluster)),
			{
				Config: testAccK8sCluster_logging(cluster,
					`"COMPONENT_KUBE_APISERVER", "COMPONENT_KUBE_SCHEDULER"`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.#", "2"),
					resource.TestCheckTypeSetElemAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.*", "COMPONENT_KUBE_APISERVER"),
					resource.TestCheckTypeSetElemAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.*", "COMPONENT_KUBE_SCHEDULER"),
				),
			},
			// Replaced rather than added to: naming one component after two
			// leaves one collected, not three.
			{
				Config: testAccK8sCluster_logging(cluster, `"COMPONENT_CLUSTER_AUTOSCALER"`),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.#", "1"),
					resource.TestCheckTypeSetElemAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.*", "COMPONENT_CLUSTER_AUTOSCALER"),
				),
			},
			{
				Config: testAccK8sCluster_basic(cluster),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"control_plane_logging.#", "0"),
				),
			},
		},
	})
}

// TestAccK8sCluster_access covers the access settings through the shapes that
// are easy to get wrong: a setting turned on, and a setting turned off whose
// default is on.
//
// The second is the one that earns its place. Absence is how a setting's
// default is asked for, and role_bindings defaults to on, so false has to reach
// the API as a value rather than as an omission or the write does the opposite
// of what the configuration says.
func TestAccK8sCluster_access(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sClusterKept(cluster),
		Steps: []resource.TestStep{
			testAccK8sClusterImportStep(cluster, testAccK8sCluster_access(cluster, true, true)),
			{
				Config: testAccK8sCluster_access(cluster, true, false),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"access.0.authentication", "true"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"access.0.role_bindings", "false"),
				),
			},
			// Back to role bindings on, which is the default the shared test
			// cluster is left at.
			{
				Config: testAccK8sCluster_access(cluster, true, true),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckK8sClusterExists("cbws_k8s_cluster.acceptance"),
					resource.TestCheckResourceAttr("cbws_k8s_cluster.acceptance",
						"access.0.role_bindings", "true"),
				),
			},
		},
	})
}

func testAccK8sCluster_logging(cluster testK8sClusterRef, components string) string {
	return fmt.Sprintf(`
resource "cbws_k8s_cluster" "acceptance" {
  project               = "%s"
  region                = "%s"
  cluster_id            = "%s"
  control_plane_logging = [%s]

  control_plane {
    cluster_autoscaler {}
  }
}
`, cluster.project, cluster.region, cluster.clusterID, components)
}

func testAccK8sCluster_access(cluster testK8sClusterRef, authentication, roleBindings bool) string {
	return fmt.Sprintf(`
resource "cbws_k8s_cluster" "acceptance" {
  project    = "%s"
  region     = "%s"
  cluster_id = "%s"

  access {
    authentication = "%t"
    role_bindings  = "%t"
  }
}
`, cluster.project, cluster.region, cluster.clusterID, authentication, roleBindings)
}
