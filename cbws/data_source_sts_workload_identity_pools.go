package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// dataSourceStsWorkloadIdentityPools lists the workload identity pools of a
// project.
//
// The whole listing is drained rather than one page taken, the way
// cbws_k8s_clusters does: a data source that silently stopped at the default
// page size would read as "these are all the pools" and be wrong for exactly
// the projects that have enough of them to matter.
func dataSourceStsWorkloadIdentityPools() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the workload identity pools of a project. The security token service " +
			"is internal to CBWS for now; see `cbws_sts_workload_identity_pool`.",

		ReadContext: withDiag(dataSourceStsWorkloadIdentityPoolsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The project whose pools are listed. Defaults to the provider's " +
					"`project`.",
			},
			"show_deleted": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Whether to include pools in state `STATE_DELETED`. Defaults to false.",
			},
			"pools": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The pools found, in the order the platform returned them.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The full resource name of the pool.",
						},
						"pool_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The short name of the pool.",
						},
						"display_name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "A name for people.",
						},
						"state": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The lifecycle state of the pool.",
						},
						"create_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the pool was created, in RFC 3339 form.",
						},
						"update_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the pool last changed, in RFC 3339 form.",
						},
						"delete_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the pool was deleted, in RFC 3339 form.",
						},
					},
				},
			},
		},
	}
}

func dataSourceStsWorkloadIdentityPoolsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	showDeleted := d.Get("show_deleted").(bool)

	edges, err := pagination.Iterate(ctx, config.clientSts.PaginatePools(project, showDeleted))
	if err != nil {
		return fmt.Errorf("error when listing the workload identity pools of projects/%s: %w", project, err)
	}

	pools := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		pool := edge.Node.(sts.Pool)

		// A pool whose name does not parse still belongs in the list. Its
		// derived attributes are the only thing that goes empty, and dropping
		// the row would be a silent truncation of the listing.
		_, poolID, _ := parseWorkloadIdentityPoolName(pool.Name)

		pools = append(pools, map[string]interface{}{
			"name":         pool.Name,
			"pool_id":      poolID,
			"display_name": pool.DisplayName,
			"state":        pool.State.String(),
			"create_time":  formatTimestamp(pool.CreateTime),
			"update_time":  formatTimestamp(pool.UpdateTime),
			"delete_time":  formatTimestamp(pool.DeleteTime),
		})
	}

	// The ID is the parent that was listed, so that repeating the same lookup
	// produces the same ID and the plan stays stable.
	d.SetId(sts.PoolParent(project))

	_ = d.Set("project", project)
	_ = d.Set("pools", pools)

	return nil
}
