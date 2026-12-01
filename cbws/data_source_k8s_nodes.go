package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sNodes lists the nodes of a cluster, optionally narrowed to one
// node pool.
//
// The whole listing is drained rather than one page taken, for the reason given
// on dataSourceK8sClusters.
func dataSourceK8sNodes() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the nodes of a Kubernetes cluster, across every node pool or within " +
			"one. Listing across the cluster is how a configuration asks which node is " +
			"unready without working out which pool holds it first.",

		ReadContext: withDiag(dataSourceK8sNodesRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateClusterName(),
				Description: "The full resource name of the cluster whose nodes are listed, " +
					"`projects/{project}/regions/{region}/clusters/{cluster}`.",
			},
			// Unset means every pool, which is what the API does with a node
			// pool of `-`. Spelling that wildcard is the provider's job rather
			// than the practitioner's.
			"node_pool_id": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateResourceNameSegment,
				Description: "The short name of the node pool to list, for example `workers`. " +
					"Left unset, every pool in the cluster is listed.",
			},
			"nodes": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The nodes found, in the order the platform returned them.",
				Elem:        &schema.Resource{Schema: nodeAttributes()},
			},
		},
	}
}

func dataSourceK8sNodesRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	nodePoolID := k8s.NodePoolsWildcard
	if configured, ok := d.GetOk("node_pool_id"); ok {
		nodePoolID = configured.(string)
	}

	parent := k8s.NodePoolResourceName(d.Get("cluster").(string), nodePoolID)

	edges, err := pagination.Iterate(ctx, config.clientK8s.PaginateNodes(parent))
	if err != nil {
		return fmt.Errorf("error when listing the nodes of %s: %w", parent, err)
	}

	nodes := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		nodes = append(nodes, flattenNode(edge.Node.(k8s.Node)))
	}

	// The ID is the parent that was listed, so that repeating the same lookup
	// produces the same ID and the plan stays stable.
	d.SetId(parent)

	_ = d.Set("nodes", nodes)

	return nil
}
