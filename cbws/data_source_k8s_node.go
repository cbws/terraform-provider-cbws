package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sNode reads one node of a cluster. A node that does not exist is
// an error, for the reason given on dataSourceK8sCluster.
func dataSourceK8sNode() *schema.Resource {
	attributes := nodeAttributes()

	attributes["cluster"] = &schema.Schema{
		Type:         schema.TypeString,
		Required:     true,
		ValidateFunc: validateClusterName(),
		Description: "The full resource name of the cluster the node belongs to, " +
			"`projects/{project}/regions/{region}/clusters/{cluster}`.",
	}
	// Optional, and the wildcard when it is left out. A node name is the name
	// the node carries inside the cluster, so a cluster holds one node by that
	// name however its pools are arranged, and the pool is something a caller
	// holding a name off kubectl has no reason to know.
	//
	// Optional and Computed together on a data source does not make the
	// computed answer leak back into the next read: helper/schema builds a data
	// source's ResourceData from the config against a nil prior state, so a
	// configuration that names no pool reads through the wildcard every time
	// rather than pinning itself to whichever pool held the node first.
	attributes["node_pool_id"] = &schema.Schema{
		Type:         schema.TypeString,
		Optional:     true,
		Computed:     true,
		ValidateFunc: validateResourceNameSegment,
		Description: "The short name of the node pool holding the node. Left unset, the node is " +
			"found in whichever pool holds it, and this reports the pool it was found in.",
	}
	attributes["node_id"] = &schema.Schema{
		Type:         schema.TypeString,
		Required:     true,
		ValidateFunc: validateResourceNameSegment,
		Description: "The name the node carries inside the cluster, which is the name `kubectl " +
			"get nodes` shows.",
	}

	return &schema.Resource{
		Description: "Looks up one node of a Kubernetes cluster, including what the node reports " +
			"about itself. Nodes are read-only: a node is what a pool's size and the " +
			"autoscaler between them produce, so there is nothing to configure here.",

		ReadContext: withDiag(dataSourceK8sNodeRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: attributes,
	}
}

func dataSourceK8sNodeRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	nodePoolID := k8s.NodePoolsWildcard
	if configured, ok := d.GetOk("node_pool_id"); ok {
		nodePoolID = configured.(string)
	}

	name := k8s.NodeResourceName(
		k8s.NodePoolResourceName(d.Get("cluster").(string), nodePoolID),
		d.Get("node_id").(string),
	)

	node, err := config.clientK8s.GetNode(ctx, name)
	if err != nil {
		return fmt.Errorf("error when reading node %s: %w", name, err)
	}

	// The node's own name rather than the one that was asked for, which are
	// different whenever the pool was left to the wildcard. Keying on the
	// answer is what makes the same lookup produce the same ID.
	d.SetId(node.Name)

	for attribute, value := range flattenNode(node) {
		_ = d.Set(attribute, value)
	}

	return nil
}
