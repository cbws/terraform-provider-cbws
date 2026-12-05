package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// dataSourceProjectBillingInfo answers which billing account a project is
// billed against once inheritance is taken into account, which reading the
// project's own billing info cannot: a project with none set has nothing to
// read.
func dataSourceProjectBillingInfo() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up the billing account a project is billed against: its own, if " +
			"`cbws_project_billing_info` sets one, or else the account of its nearest folder " +
			"that has one, or else of its organization.",

		ReadContext: withDiag(dataSourceProjectBillingInfoRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The project to look up. Defaults to the provider's `project`.",
			},
			"billing_account": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The billing account the project is billed against, " +
					"`organizations/{organization}/billingAccounts/{billing_account_id}`.",
			},
			"source": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The billing info `billing_account` is taken from: " +
					"`projects/{project}/billingInfo`, `folders/{folder}/billingInfo` or " +
					"`organizations/{organization}/billingInfo`.",
			},
		},
	}
}

func dataSourceProjectBillingInfoRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	resolved, err := config.clientBilling.ResolveBillingInfo(ctx, project)
	if err != nil {
		return fmt.Errorf("error resolving the billing account of project %s: %w", project, err)
	}

	d.SetId(config.clientBilling.ProjectBillingInfoName(project))
	_ = d.Set("project", project)
	_ = d.Set("billing_account", resolved.GetBillingAccount())
	_ = d.Set("source", resolved.GetSource())

	return nil
}
