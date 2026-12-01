package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// dataSourceStsWorkloadIdentityPoolProviders lists the providers of a workload
// identity pool.
//
// The whole listing is drained rather than one page taken, for the reason
// given on dataSourceStsWorkloadIdentityPools.
func dataSourceStsWorkloadIdentityPoolProviders() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the providers of a workload identity pool. The security token service " +
			"is internal to CBWS for now; see `cbws_sts_workload_identity_pool`.",

		ReadContext: withDiag(dataSourceStsWorkloadIdentityPoolProvidersRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"pool": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The full resource name of the pool whose providers are listed.",
			},
			"show_deleted": {
				Type:     schema.TypeBool,
				Optional: true,
				Description: "Whether to include providers in state `STATE_DELETED`. Defaults to " +
					"false.",
			},
			"providers": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The providers found, in the order the platform returned them.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The full resource name of the provider.",
						},
						"provider_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The short name of the provider.",
						},
						"issuer_uri": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The issuer, which the `iss` claim of a token must equal exactly.",
						},
						"allowed_audiences": {
							Type:        schema.TypeSet,
							Computed:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "The values one of which the `aud` claim of a token must hold.",
						},
						"attribute_condition": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The CEL expression a token's claims must satisfy to be accepted.",
						},
						"state": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The lifecycle state of the provider.",
						},
						"create_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the provider was created, in RFC 3339 form.",
						},
						"update_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the provider last changed, in RFC 3339 form.",
						},
						"delete_time": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "When the provider was deleted, in RFC 3339 form.",
						},
					},
				},
			},
		},
	}
}

func dataSourceStsWorkloadIdentityPoolProvidersRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	poolName := d.Get("pool").(string)
	showDeleted := d.Get("show_deleted").(bool)

	edges, err := pagination.Iterate(ctx, config.clientSts.PaginateProviders(poolName, showDeleted))
	if err != nil {
		return fmt.Errorf("error when listing the providers of %s: %w", poolName, err)
	}

	providers := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		provider := edge.Node.(sts.Provider)

		// A provider whose name does not parse still belongs in the list. Its
		// derived attributes are the only thing that goes empty, and dropping
		// the row would be a silent truncation of the listing.
		_, providerID, _ := parseWorkloadIdentityProviderName(provider.Name)

		providers = append(providers, map[string]interface{}{
			"name":                provider.Name,
			"provider_id":         providerID,
			"issuer_uri":          provider.IssuerUri,
			"allowed_audiences":   provider.AllowedAudiences,
			"attribute_condition": provider.AttributeCondition,
			"state":               provider.State.String(),
			"create_time":         formatTimestamp(provider.CreateTime),
			"update_time":         formatTimestamp(provider.UpdateTime),
			"delete_time":         formatTimestamp(provider.DeleteTime),
		})
	}

	// The ID is the parent that was listed, so that repeating the same lookup
	// produces the same ID and the plan stays stable.
	d.SetId(poolName)

	_ = d.Set("providers", providers)

	return nil
}
