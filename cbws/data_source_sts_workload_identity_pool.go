package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// dataSourceStsWorkloadIdentityPool reads one pool, so that a configuration can
// create a provider inside a pool it does not manage.
//
// Unlike a resource's Read, a pool that does not exist is an error here rather
// than drift, and a pool's state is reported as the API returned it rather than
// being hidden when it is STATE_DELETED.
func dataSourceStsWorkloadIdentityPool() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a workload identity pool, so that a configuration can refer to one " +
			"it does not manage and fail at plan time if it is missing. The security token service " +
			"is internal to CBWS for now; see `cbws_sts_workload_identity_pool`.",

		ReadContext: withDiag(dataSourceStsWorkloadIdentityPoolRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(15 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"pool_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The short name of the pool, for example `ci`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The project the pool belongs to. Defaults to the provider's " +
					"`project`.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the pool, " +
					"`projects/{project}/workloadIdentityPools/{pool_id}`.",
			},
			"display_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "A name for people.",
			},
			"state": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The lifecycle state of the pool: `STATE_ACTIVE` or `STATE_DELETED`.",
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
				Type:     schema.TypeString,
				Computed: true,
				Description: "When the pool was deleted, in RFC 3339 form. Unset unless `state` is " +
					"`STATE_DELETED`.",
			},
		},
	}
}

func dataSourceStsWorkloadIdentityPoolRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	name := sts.PoolResourceName(project, d.Get("pool_id").(string))

	pool, err := config.clientSts.GetPool(ctx, name)
	if err != nil {
		return fmt.Errorf("error when reading workload identity pool %s: %w", name, err)
	}

	resourceStsWorkloadIdentityPoolData(pool, d)

	return nil
}
