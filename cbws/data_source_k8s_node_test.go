package cbws

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccK8sNodeDataSource_read reads one node of a pool the configuration
// builds in the test cluster, both through its own pool and through the
// wildcard.
//
// The wildcard case is the one that earns its place. A node name is the name
// the node carries inside the cluster, so a cluster holds one node by that name
// however its pools are arranged, and a caller holding a name off a
// cluster-wide listing must not have to carry the pool across to read it back.
// The node still comes back under the pool that really holds it, which is what
// node_pool_id is checked against.
func TestAccK8sNodeDataSource_read(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)
	machineType := getTestMachineTypeFromEnv(cluster.region)
	nodePoolID := fmt.Sprintf("%s-np-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sNodePoolDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccK8sNodeDataSource_read(cluster.name, nodePoolID, machineType),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.cbws_k8s_node.named_pool", "name"),
					resource.TestCheckResourceAttr("data.cbws_k8s_node.named_pool",
						"node_pool_id", nodePoolID),
					resource.TestCheckResourceAttrSet("data.cbws_k8s_node.named_pool", "state"),
					// The status costs a read of the cluster and is filled in
					// only when the request asks for it, which the provider
					// does by sending no read mask at all.
					resource.TestCheckResourceAttr("data.cbws_k8s_node.named_pool",
						"node_status.#", "1"),
					resource.TestCheckResourceAttrSet("data.cbws_k8s_node.named_pool",
						"node_status.0.kubelet_version"),

					// Read without naming the pool, and answered with the pool
					// that holds it.
					resource.TestCheckResourceAttr("data.cbws_k8s_node.wildcard",
						"node_pool_id", nodePoolID),
					resource.TestCheckResourceAttrPair(
						"data.cbws_k8s_node.wildcard", "name",
						"data.cbws_k8s_node.named_pool", "name"),
					resource.TestCheckResourceAttrPair(
						"data.cbws_k8s_node.wildcard", "parent",
						"data.cbws_k8s_node.named_pool", "parent"),
				),
			},
		},
	})
}

// TestAccK8sNodesDataSource_list lists a pool's nodes and the whole cluster's,
// which for a cluster holding one pool must come to the same set. The test
// cluster therefore has to hold no pool of its own.
func TestAccK8sNodesDataSource_list(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)
	machineType := getTestMachineTypeFromEnv(cluster.region)
	nodePoolID := fmt.Sprintf("%s-np-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sNodePoolDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccK8sNodesDataSource_list(cluster.name, nodePoolID, machineType),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.cbws_k8s_nodes.pool", "nodes.#", "1"),
					resource.TestCheckResourceAttr("data.cbws_k8s_nodes.pool",
						"nodes.0.node_pool_id", nodePoolID),
					resource.TestCheckResourceAttrSet("data.cbws_k8s_nodes.pool", "nodes.0.name"),

					// One pool, so listing the cluster finds exactly what
					// listing the pool did.
					resource.TestCheckResourceAttr("data.cbws_k8s_nodes.cluster", "nodes.#", "1"),
					resource.TestCheckResourceAttrPair(
						"data.cbws_k8s_nodes.cluster", "nodes.0.name",
						"data.cbws_k8s_nodes.pool", "nodes.0.name"),
				),
			},
		},
	})
}

func testAccK8sNodeDataSource_read(cluster, nodePoolID, machineType string) string {
	return testAccK8sNodePool_fixedSize(cluster, nodePoolID, machineType, 1) + `
data "cbws_k8s_nodes" "pool" {
  cluster      = cbws_k8s_node_pool.acceptance.cluster
  node_pool_id = cbws_k8s_node_pool.acceptance.node_pool_id
}

data "cbws_k8s_node" "named_pool" {
  cluster      = cbws_k8s_node_pool.acceptance.cluster
  node_pool_id = cbws_k8s_node_pool.acceptance.node_pool_id
  node_id      = basename(data.cbws_k8s_nodes.pool.nodes[0].name)
}

data "cbws_k8s_node" "wildcard" {
  cluster = cbws_k8s_node_pool.acceptance.cluster
  node_id = basename(data.cbws_k8s_nodes.pool.nodes[0].name)
}
`
}

func testAccK8sNodesDataSource_list(cluster, nodePoolID, machineType string) string {
	return testAccK8sNodePool_fixedSize(cluster, nodePoolID, machineType, 1) + `
data "cbws_k8s_nodes" "pool" {
  cluster      = cbws_k8s_node_pool.acceptance.cluster
  node_pool_id = cbws_k8s_node_pool.acceptance.node_pool_id
}

data "cbws_k8s_nodes" "cluster" {
  cluster = cbws_k8s_node_pool.acceptance.cluster
}
`
}

// TestAccK8sNodeDataSource_wildcardStaysWildcard is the regression test for a
// wildcard read pinning itself to whichever pool held the node first.
//
// node_pool_id is Optional and Computed, so the first read writes the pool it
// found into state. Two refreshes of the same configuration prove that value
// does not come back as the next read's input: helper/schema builds a data
// source's ResourceData from the config against a nil prior state, and a node
// moved to another pool has to keep being found.
func TestAccK8sNodeDataSource_wildcardStaysWildcard(t *testing.T) {
	cluster := getTestK8sClusterFromEnv(t)
	machineType := getTestMachineTypeFromEnv(cluster.region)
	nodePoolID := fmt.Sprintf("%s-np-%d", testPrefix, randInt(t))

	config := testAccK8sNodeDataSource_read(cluster.name, nodePoolID, machineType)
	pinned := resource.ComposeTestCheckFunc(
		resource.TestCheckResourceAttr("data.cbws_k8s_node.wildcard", "node_pool_id", nodePoolID),
		resource.TestCheckResourceAttrPair(
			"data.cbws_k8s_node.wildcard", "name",
			"data.cbws_k8s_node.named_pool", "name"),
	)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckK8sNodePoolDestroyed,
		Steps: []resource.TestStep{
			{Config: config, Check: pinned},
			// The same configuration again, against the state the first step
			// left behind.
			{Config: config, Check: pinned},
		},
	})
}
