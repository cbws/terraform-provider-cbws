package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	billingpb "go.cbws.cloud/api/billing/v1alpha1"
)

// dataSourceBillingAccounts lists the billing accounts of an organization.
func dataSourceBillingAccounts() *schema.Resource {
	account := billingAccountSchema(map[string]*schema.Schema{
		"organization": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The organization the billing account belongs to.",
		},
		"display_name": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "A human-readable name for the billing account.",
		},
	})
	// An entry is read, never written back, so it carries no version to send.
	delete(account, "etag")

	return &schema.Resource{
		Description: "Lists the billing accounts of an organization. Use `cbws_billing_account` " +
			"to read a single billing account by its id.",

		ReadContext: withDiag(dataSourceBillingAccountsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"organization": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The organization whose billing accounts to list. Defaults to the provider's `organization`.",
			},
			"billing_accounts": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "The billing accounts, ordered by name. Each entry carries `name`, " +
					"`organization`, `billing_account_id`, `display_name`, `uid`, `create_time` " +
					"and `update_time`.",
				Elem: &schema.Resource{Schema: account},
			},
		},
	}
}

func dataSourceBillingAccountsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	organization, err := getOrganization(d, config)
	if err != nil {
		return err
	}

	edges, err := pagination.Iterate(ctx, config.clientBilling.PaginateBillingAccounts(organization))
	if err != nil {
		return fmt.Errorf("error listing the billing accounts of organization %s: %w", organization, err)
	}

	accounts := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		accounts = append(accounts, flattenBillingAccount(edge.Node.(*billingpb.BillingAccount)))
	}

	d.SetId("organizations/" + organization + "/billingAccounts")
	_ = d.Set("organization", organization)

	return d.Set("billing_accounts", accounts)
}
