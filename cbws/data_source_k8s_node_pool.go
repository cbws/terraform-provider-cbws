package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sNodePool reads one node pool of a cluster. A pool that does not
// exist is an error, for the reason given on dataSourceK8sCluster.
func dataSourceK8sNodePool() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a node pool of a Kubernetes cluster.",

		ReadContext: withDiag(dataSourceK8sNodePoolRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateClusterName(),
				Description: "The full resource name of the cluster the pool belongs to, " +
					"`projects/{project}/regions/{region}/clusters/{cluster}`.",
			},
			"node_pool_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The short name of the node pool, for example `workers`.",
			},
			"name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the node pool.",
			},
			"parent": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the cluster the node pool belongs to.",
			},
			"machine_type": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The machine type of the nodes in this pool, as " +
					"`zones/{zone}/types/{type}`.",
			},
			"node_count": {
				Type:     schema.TypeInt,
				Computed: true,
				Description: "How many nodes the pool has. While autoscaling is enabled this is " +
					"the count demand produced rather than a configured size.",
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
				Description: "The Kubernetes version this pool pins its nodes to, empty when the " +
					"pool follows its cluster.",
			},
			"resolved_version": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The Kubernetes version this pool comes to: `version` when the pool " +
					"pins one, and the cluster's version otherwise.",
			},
			"image": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The Compute image the pool's nodes boot.",
			},
			"node_status": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "What the pool's nodes are observed to be. Empty when the counts " +
					"could not be established, which is not the same as a pool with no nodes.",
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
			"etag": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The node pool's value when it was read.",
			},
		},
	}
}

func dataSourceK8sNodePoolRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	name := k8s.NodePoolResourceName(d.Get("cluster").(string), d.Get("node_pool_id").(string))

	nodePool, err := config.clientK8s.GetNodePool(ctx, name)
	if err != nil {
		return fmt.Errorf("error when reading node pool %s: %w", name, err)
	}

	d.SetId(nodePool.Name)

	_ = d.Set("name", nodePool.Name)
	_ = d.Set("parent", nodePool.Parent)
	_ = d.Set("machine_type", nodePool.MachineType)
	_ = d.Set("node_count", nodePool.NodeCount)
	_ = d.Set("autoscaling", flattenAutoscaling(nodePool.Autoscaling))
	_ = d.Set("state", nodePool.State.String())
	_ = d.Set("etag", nodePool.Etag)
	_ = d.Set("version", nodePool.Version)
	_ = d.Set("resolved_version", nodePool.ResolvedVersion)
	_ = d.Set("image", nodePool.Image)
	_ = d.Set("node_status", flattenNodePoolStatus(nodePool.NodeStatus))

	return nil
}
