package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// dataSourceBillingAccount reads one billing account of an organization. A
// billing account that does not exist is an error, for the reason given on
// dataSourceK8sCluster.
func dataSourceBillingAccount() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a CBWS billing account, for example to bill a project against " +
			"an account that is not managed in this configuration.",

		ReadContext: withDiag(dataSourceBillingAccountRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: billingAccountSchema(map[string]*schema.Schema{
			"billing_account_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The UUID of the billing account.",
			},
			"organization": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The organization the billing account belongs to. Defaults to the provider's `organization`.",
			},
			"display_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "A human-readable name for the billing account.",
			},
		}),
	}
}

func dataSourceBillingAccountRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	organization, err := getOrganization(d, config)
	if err != nil {
		return err
	}
	billingAccountID := d.Get("billing_account_id").(string)

	account, err := config.clientBilling.GetBillingAccount(ctx, organization, billingAccountID)
	if err != nil {
		return fmt.Errorf("error reading billing account %s of organization %s: %w", billingAccountID, organization, err)
	}

	d.SetId(account.GetName())
	setBillingAccount(d, account)

	return nil
}
