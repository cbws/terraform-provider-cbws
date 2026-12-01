package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sNodePools lists the node pools of one cluster, draining the
// listing for the reason given on dataSourceK8sClusters.
func dataSourceK8sNodePools() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the node pools of a Kubernetes cluster.",

		ReadContext: withDiag(dataSourceK8sNodePoolsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateClusterName(),
				Description: "The full resource name of the cluster whose pools are listed, " +
					"`projects/{project}/regions/{region}/clusters/{cluster}`.",
			},
			"node_pools": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The node pools found, in the order the platform returned them.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The full resource name of the node pool.",
						},
						"node_pool_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The short name of the node pool.",
						},
						"machine_type": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The machine type of the nodes in this pool.",
						},
						"node_count": {
							Type:        schema.TypeInt,
							Computed:    true,
							Description: "How many nodes the pool has.",
						},
						"autoscaling": {
							Type:        schema.TypeList,
							Computed:    true,
							Description: "How the pool grows and shrinks with demand.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"enabled": {
										Type:        schema.TypeBool,
										Computed:    true,
										Description: "Whether the pool is scaled from demand.",
									},
									"min_node_count": {
										Type:        schema.TypeInt,
										Computed:    true,
										Description: "The fewest nodes the pool is scaled to.",
									},
									"max_node_count": {
										Type:        schema.TypeInt,
										Computed:    true,
										Description: "The most nodes the pool is scaled to.",
									},
								},
							},
						},
						"version": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "The Kubernetes version this pool pins its nodes to, " +
								"empty when the pool follows its cluster.",
						},
						"resolved_version": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "The Kubernetes version this pool comes to: `version` " +
								"when the pool pins one, and the cluster's version otherwise.",
						},
						"image": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The Compute image the pool's nodes boot.",
						},
						"node_status": {
							Type:     schema.TypeList,
							Computed: true,
							Description: "What the pool's nodes are observed to be. Empty when " +
								"the counts could not be established.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"total": {
										Type:        schema.TypeInt,
										Computed:    true,
										Description: "How many nodes the pool has, ready or not.",
									},
									"ready": {
										Type:        schema.TypeInt,
										Computed:    true,
										Description: "How many of those nodes will accept workloads.",
									},
									"up_to_date": {
										Type:        schema.TypeInt,
										Computed:    true,
										Description: "How many of those nodes run the pool's current configuration.",
									},
								},
							},
						},
						"state": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The lifecycle state of the node pool.",
						},
					},
				},
			},
		},
	}
}

func dataSourceK8sNodePoolsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	clusterName := d.Get("cluster").(string)

	edges, err := pagination.Iterate(ctx, config.clientK8s.PaginateNodePools(clusterName))
	if err != nil {
		return fmt.Errorf("error when listing the node pools of %s: %w", clusterName, err)
	}

	nodePools := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		nodePool := edge.Node.(k8s.NodePool)

		_, nodePoolID, _ := parseNodePoolName(nodePool.Name)

		nodePools = append(nodePools, map[string]interface{}{
			"name":             nodePool.Name,
			"node_pool_id":     nodePoolID,
			"machine_type":     nodePool.MachineType,
			"node_count":       int(nodePool.NodeCount),
			"autoscaling":      flattenAutoscaling(nodePool.Autoscaling),
			"state":            nodePool.State.String(),
			"version":          nodePool.Version,
			"resolved_version": nodePool.ResolvedVersion,
			"image":            nodePool.Image,
			"node_status":      flattenNodePoolStatus(nodePool.NodeStatus),
		})
	}

	d.SetId(clusterName)

	_ = d.Set("node_pools", nodePools)

	return nil
}
