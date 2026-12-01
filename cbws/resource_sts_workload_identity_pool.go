package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	stspb "go.cbws.cloud/api/sts/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// resourceStsWorkloadIdentityPool returns a *schema.Resource for a workload
// identity pool: a set of external identities, trusted through the providers
// created inside it, that may act in a project.
//
// Every change is synchronous: the API returns no long-running operation, the
// way cbws_service_management_role does.
func resourceStsWorkloadIdentityPool() *schema.Resource {
	return &schema.Resource{
		Description: "A set of external workload identities that may act in a project, through the " +
			"providers created inside it. A pool trusts nothing until a " +
			"`cbws_sts_workload_identity_pool_provider` is created in it.\n\n" +
			"The security token service is internal to CBWS for now: this resource is not usable " +
			"against production until the service is registered and enabled on a project.\n\n" +
			"Deleting a pool is a soft delete: the pool is kept in state `STATE_DELETED` rather than " +
			"removed, and its name stays taken. Creating a pool under an id that names a deleted pool " +
			"restores it and applies the configuration to it, rather than failing with " +
			"`ALREADY_EXISTS`. Reading a pool whose state is `STATE_DELETED` is treated as drift, the " +
			"same as a pool that does not exist at all, so a plan recreates, which undeletes, it.",

		CreateContext: withDiag(resourceStsWorkloadIdentityPoolCreate),
		ReadContext:   withDiag(resourceStsWorkloadIdentityPoolRead),
		UpdateContext: withDiag(resourceStsWorkloadIdentityPoolUpdate),
		DeleteContext: withDiag(resourceStsWorkloadIdentityPoolDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceStsWorkloadIdentityPoolImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(15 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"pool_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(2, 63),
				Description: "The short name of the pool, unique within its project. Changing this " +
					"forces a new pool to be created.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the pool is created in. Defaults to the provider's " +
					"`project`. Changing this forces a new pool to be created.",
			},
			"display_name": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "A name for people, at most 64 characters. Can be changed in place.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the pool, " +
					"`projects/{project}/workloadIdentityPools/{pool_id}`.",
			},
			"state": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The lifecycle state of the pool: `STATE_ACTIVE` or `STATE_DELETED`. " +
					"Tokens are exchanged through the pool's active providers only while it is " +
					"`STATE_ACTIVE`.",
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

func resourceStsWorkloadIdentityPoolCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	poolID := d.Get("pool_id").(string)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG] Creating new workload identity pool %s in projects/%s", poolID, project)

	pool, err := config.clientSts.CreatePool(ctx, project, poolID, d.Get("display_name").(string))
	if err != nil {
		if status.Code(err) != codes.AlreadyExists {
			return fmt.Errorf("error creating workload identity pool %s: %w", poolID, err)
		}

		// The name is taken by an active pool or by one kept around in
		// STATE_DELETED after a previous destroy. Only the second is worth
		// recovering: the first is a real conflict the practitioner should
		// resolve by importing.
		name := sts.PoolResourceName(project, poolID)
		existing, getErr := config.clientSts.GetPool(ctx, name)
		if getErr != nil || existing.State != stspb.WorkloadIdentityPool_STATE_DELETED {
			return fmt.Errorf("error creating workload identity pool %s: %w", poolID, err)
		}

		log.Printf("[DEBUG] %s exists but is deleted; undeleting and applying the configuration", name)

		if _, err := config.clientSts.UndeletePool(ctx, name); err != nil {
			return fmt.Errorf("error undeleting workload identity pool %s: %w", name, err)
		}

		pool, err = config.clientSts.UpdatePool(ctx, name, d.Get("display_name").(string))
		if err != nil {
			return fmt.Errorf("error applying the configuration to undeleted workload identity pool %s: %w", name, err)
		}
	}

	resourceStsWorkloadIdentityPoolData(pool, d)

	return nil
}

func resourceStsWorkloadIdentityPoolRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	pool, err := config.clientSts.GetPool(ctx, d.Id())
	if err != nil {
		if e, ok := status.FromError(err); ok && e.Code() == codes.NotFound {
			log.Printf("[WARN] Removing workload identity pool %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	// A deleted pool is drift, the same as one that does not exist: the next
	// plan recreates it, which the Create function turns into an undelete.
	if pool.State == stspb.WorkloadIdentityPool_STATE_DELETED {
		log.Printf("[WARN] Removing workload identity pool %s because it has been deleted", d.Id())
		d.SetId("")

		return nil
	}

	resourceStsWorkloadIdentityPoolData(pool, d)

	return nil
}

func resourceStsWorkloadIdentityPoolUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	pool, err := config.clientSts.UpdatePool(ctx, d.Id(), d.Get("display_name").(string))
	if err != nil {
		return err
	}

	resourceStsWorkloadIdentityPoolData(pool, d)

	return nil
}

func resourceStsWorkloadIdentityPoolDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	if _, err := config.clientSts.DeletePool(ctx, d.Id()); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceStsWorkloadIdentityPoolImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	project, poolID, ok := parseWorkloadIdentityPoolName(d.Id())
	if !ok {
		return nil, status.Error(codes.InvalidArgument,
			"id should be in the format projects/{project}/workloadIdentityPools/{pool_id}")
	}

	config := meta.(*Config)

	pool, err := config.clientSts.GetPool(ctx, sts.PoolResourceName(project, poolID))
	if err != nil {
		return nil, err
	}

	resourceStsWorkloadIdentityPoolData(pool, d)

	return []*schema.ResourceData{d}, nil
}

// parseWorkloadIdentityPoolName splits a pool's resource name back into its
// project and pool id, and reports whether it was in the expected shape.
func parseWorkloadIdentityPoolName(name string) (project, poolID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "projects" || parts[2] != "workloadIdentityPools" || parts[1] == "" || parts[3] == "" {
		return "", "", false
	}

	return parts[1], parts[3], true
}

func resourceStsWorkloadIdentityPoolData(p sts.Pool, d *schema.ResourceData) {
	d.SetId(p.Name)
	_ = d.Set("name", p.Name)
	if project, poolID, ok := parseWorkloadIdentityPoolName(p.Name); ok {
		_ = d.Set("project", project)
		_ = d.Set("pool_id", poolID)
	}
	_ = d.Set("display_name", p.DisplayName)
	_ = d.Set("state", p.State.String())
	_ = d.Set("create_time", formatTimestamp(p.CreateTime))
	_ = d.Set("update_time", formatTimestamp(p.UpdateTime))
	_ = d.Set("delete_time", formatTimestamp(p.DeleteTime))
}
