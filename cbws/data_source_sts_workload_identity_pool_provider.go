package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// dataSourceStsWorkloadIdentityPoolProvider reads one provider, so that a
// configuration can refer to the trust rules of a provider it does not manage.
//
// Unlike a resource's Read, a provider that does not exist is an error here
// rather than drift, and its state is reported as the API returned it rather
// than being hidden when it is STATE_DELETED.
func dataSourceStsWorkloadIdentityPoolProvider() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a workload identity pool provider, so that a configuration can refer " +
			"to one it does not manage and fail at plan time if it is missing. The security token " +
			"service is internal to CBWS for now; see `cbws_sts_workload_identity_pool`.",

		ReadContext: withDiag(dataSourceStsWorkloadIdentityPoolProviderRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(15 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"pool": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The full resource name of the pool the provider belongs to.",
			},
			"provider_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The short name of the provider, for example `gitlab`.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the provider, " +
					"`projects/{project}/workloadIdentityPools/{pool_id}/providers/{provider_id}`.",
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
			"attribute_mapping": {
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"subject": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The CEL expression giving the identity's subject within the pool.",
						},
						"display_name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The CEL expression giving a name for people.",
						},
						"groups": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The CEL expression giving a list of groups the identity is in.",
						},
						"attributes": {
							Type:        schema.TypeMap,
							Computed:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "Further attributes, by name, each a CEL expression.",
						},
					},
				},
				Description: "How the claims of a token become the attributes of a workload identity.",
			},
			"attribute_condition": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The CEL expression a token's claims must satisfy to be accepted.",
			},
			"jwks_json": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The issuer's JSON Web Key Set, holding only public signing keys. Empty when the keys are discovered from the issuer.",
			},
			"state": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The lifecycle state of the provider: `STATE_ACTIVE` or `STATE_DELETED`.",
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
				Type:     schema.TypeString,
				Computed: true,
				Description: "When the provider was deleted, in RFC 3339 form. Unset unless `state` " +
					"is `STATE_DELETED`.",
			},
		},
	}
}

func dataSourceStsWorkloadIdentityPoolProviderRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	name := sts.ProviderResourceName(d.Get("pool").(string), d.Get("provider_id").(string))

	provider, err := config.clientSts.GetProvider(ctx, name)
	if err != nil {
		return fmt.Errorf("error when reading workload identity provider %s: %w", name, err)
	}

	resourceStsWorkloadIdentityPoolProviderData(provider, d)

	return nil
}
