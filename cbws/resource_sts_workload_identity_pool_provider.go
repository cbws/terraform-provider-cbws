package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/structure"
	stspb "go.cbws.cloud/api/sts/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// resourceStsWorkloadIdentityPoolProvider returns a *schema.Resource for an
// external token issuer a workload identity pool trusts, and the rules for the
// tokens it accepts from it.
//
// Every change is synchronous, the same as the pool it belongs to.
func resourceStsWorkloadIdentityPoolProvider() *schema.Resource {
	return &schema.Resource{
		Description: "An external token issuer a `cbws_sts_workload_identity_pool` trusts, and the " +
			"rules for the tokens it accepts from it. A workload exchanges a token from the issuer " +
			"at the security token service for a short-lived CBWS token, and then asks IAM for a " +
			"token of a service account it may impersonate.\n\n" +
			"The security token service is internal to CBWS for now: this resource is not usable " +
			"against production until the service is registered and enabled on a project.\n\n" +
			"A change to the provider applies to the next exchange; tokens already exchanged stay " +
			"valid until they expire.\n\n" +
			"Deleting a provider is a soft delete: it is kept in state `STATE_DELETED` rather than " +
			"removed, and its name stays taken. Creating a provider under an id that names a deleted " +
			"one restores it and applies the configuration to it, rather than failing with " +
			"`ALREADY_EXISTS`. Reading a provider whose state is `STATE_DELETED` is treated as " +
			"drift, the same as a provider that does not exist at all, so a plan recreates, which " +
			"undeletes, it.",

		CreateContext: withDiag(resourceStsWorkloadIdentityPoolProviderCreate),
		ReadContext:   withDiag(resourceStsWorkloadIdentityPoolProviderRead),
		UpdateContext: withDiag(resourceStsWorkloadIdentityPoolProviderUpdate),
		DeleteContext: withDiag(resourceStsWorkloadIdentityPoolProviderDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceStsWorkloadIdentityPoolProviderImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(15 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"pool": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				Description: "The full resource name of the pool the provider belongs to, such as " +
					"`cbws_sts_workload_identity_pool.ci.id`. The pool must be active. Changing this " +
					"forces a new provider to be created.",
			},
			"provider_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(2, 63),
				Description: "The short name of the provider, unique within its pool. Changing this " +
					"forces a new provider to be created.",
			},
			"issuer_uri": {
				Type:     schema.TypeString,
				Required: true,
				Description: "The issuer, which the `iss` claim of a token must equal exactly. An " +
					"`https` URL without a query or fragment, at most 255 characters. Can be changed " +
					"in place.",
			},
			"allowed_audiences": {
				Type:     schema.TypeSet,
				Optional: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
				Description: "The values one of which the `aud` claim of a token must hold. Left " +
					"unset, the provider accepts its own resource name as the audience, with the " +
					"project named by either its id or its name. Can be changed in place.",
			},
			"attribute_mapping": {
				Type:     schema.TypeList,
				Required: true,
				MinItems: 1,
				MaxItems: 1,
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"subject": {
							Type:     schema.TypeString,
							Required: true,
							Description: "A CEL expression over the token's claims, read as the map " +
								"`assertion`, that gives the identity's subject within the pool, " +
								"which must be stable for the workload, such as `assertion.sub`. At " +
								"most 255 characters.",
						},
						"display_name": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: "A CEL expression that gives a name for people.",
						},
						"groups": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: "A CEL expression that gives a list of groups the identity is in.",
						},
						"attributes": {
							Type:     schema.TypeMap,
							Optional: true,
							Elem:     &schema.Schema{Type: schema.TypeString},
							Description: "Further attributes, by name, at most 50, each a CEL " +
								"expression. A name is lower case letters, digits and underscores, " +
								"and starts with a letter or an underscore. The exchanged token " +
								"carries them, so that `attribute_condition` can use them later.",
						},
					},
				},
				Description: "CEL expressions that turn the claims of a token into the attributes of " +
					"a workload identity. Each reads the claims as the map `assertion`, such as " +
					"`assertion.sub`. Each expression is at most 2048 characters. Replaced as a " +
					"whole when changed.",
			},
			"attribute_condition": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "A CEL expression over the token's claims, read as the map `assertion`. " +
					"A token for which it is false is refused. Left unset, every token the issuer " +
					"signed is accepted. Can be changed in place.",
			},
			"jwks_json": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "The issuer's JSON Web Key Set, holding only public signing keys, at " +
					"most 64 KiB. Left unset, the keys are discovered from `issuer_uri` through " +
					"OpenID Connect discovery, which follows the issuer's `jwks_uri`. Set it for an " +
					"issuer whose keys cannot be fetched, such as a Kubernetes cluster whose API " +
					"server endpoint is private. Stored keys are not discovered, so keep them " +
					"current when the issuer rotates. Can be changed in place, and removing it " +
					"switches the provider to discovery.",
				DiffSuppressFunc: structure.SuppressJsonDiff,
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the provider, " +
					"`projects/{project}/workloadIdentityPools/{pool_id}/providers/{provider_id}`.",
			},
			"state": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The lifecycle state of the provider: `STATE_ACTIVE` or " +
					"`STATE_DELETED`. Tokens are exchanged through the provider only while it is " +
					"`STATE_ACTIVE` and its pool is too.",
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

func expandAttributeMapping(v interface{}) *stspb.AttributeMapping {
	list := v.([]interface{})
	if len(list) == 0 || list[0] == nil {
		return nil
	}
	raw := list[0].(map[string]interface{})

	return &stspb.AttributeMapping{
		Subject:     raw["subject"].(string),
		DisplayName: raw["display_name"].(string),
		Groups:      raw["groups"].(string),
		Attributes:  expandStringMap(raw["attributes"]),
	}
}

func flattenAttributeMapping(mapping *stspb.AttributeMapping) []interface{} {
	if mapping == nil {
		return nil
	}

	return []interface{}{map[string]interface{}{
		"subject":      mapping.GetSubject(),
		"display_name": mapping.GetDisplayName(),
		"groups":       mapping.GetGroups(),
		"attributes":   mapping.GetAttributes(),
	}}
}

func resourceStsWorkloadIdentityPoolProviderCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	poolName := d.Get("pool").(string)
	providerID := d.Get("provider_id").(string)

	log.Printf("[DEBUG] Creating new workload identity provider %s in %s", providerID, poolName)

	opts := []sts.CreateProviderOption{}
	if audiences := expandStringSet(d.Get("allowed_audiences").(*schema.Set)); len(audiences) > 0 {
		opts = append(opts, sts.WithCreateProviderAllowedAudiences(audiences))
	}
	if condition := d.Get("attribute_condition").(string); condition != "" {
		opts = append(opts, sts.WithCreateProviderAttributeCondition(condition))
	}
	if jwks := d.Get("jwks_json").(string); jwks != "" {
		opts = append(opts, sts.WithCreateProviderJWKSJSON(jwks))
	}

	provider, err := config.clientSts.CreateProvider(ctx, poolName, providerID,
		d.Get("issuer_uri").(string), expandAttributeMapping(d.Get("attribute_mapping")), opts...)
	if err != nil {
		if status.Code(err) != codes.AlreadyExists {
			return fmt.Errorf("error creating workload identity provider %s: %w", providerID, err)
		}

		// The name is taken by an active provider or by one kept around in
		// STATE_DELETED after a previous destroy. Only the second is worth
		// recovering: the first is a real conflict the practitioner should
		// resolve by importing.
		name := sts.ProviderResourceName(poolName, providerID)
		existing, getErr := config.clientSts.GetProvider(ctx, name)
		if getErr != nil || existing.State != stspb.WorkloadIdentityProvider_STATE_DELETED {
			return fmt.Errorf("error creating workload identity provider %s: %w", providerID, err)
		}

		log.Printf("[DEBUG] %s exists but is deleted; undeleting and applying the configuration", name)

		if _, err := config.clientSts.UndeleteProvider(ctx, name); err != nil {
			return fmt.Errorf("error undeleting workload identity provider %s: %w", name, err)
		}

		updateOpts := []sts.UpdateProviderOption{
			sts.WithUpdateProviderIssuerURI(d.Get("issuer_uri").(string)),
			sts.WithUpdateProviderAllowedAudiences(expandStringSet(d.Get("allowed_audiences").(*schema.Set))),
			sts.WithUpdateProviderAttributeMapping(expandAttributeMapping(d.Get("attribute_mapping"))),
			sts.WithUpdateProviderAttributeCondition(d.Get("attribute_condition").(string)),
			sts.WithUpdateProviderJWKSJSON(d.Get("jwks_json").(string)),
		}
		provider, err = config.clientSts.UpdateProvider(ctx, name, updateOpts...)
		if err != nil {
			return fmt.Errorf("error applying the configuration to undeleted workload identity provider %s: %w", name, err)
		}
	}

	resourceStsWorkloadIdentityPoolProviderData(provider, d)

	return nil
}

func resourceStsWorkloadIdentityPoolProviderRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	provider, err := config.clientSts.GetProvider(ctx, d.Id())
	if err != nil {
		if e, ok := status.FromError(err); ok && e.Code() == codes.NotFound {
			log.Printf("[WARN] Removing workload identity provider %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	// A deleted provider is drift, the same as one that does not exist: the
	// next plan recreates it, which the Create function turns into an
	// undelete.
	if provider.State == stspb.WorkloadIdentityProvider_STATE_DELETED {
		log.Printf("[WARN] Removing workload identity provider %s because it has been deleted", d.Id())
		d.SetId("")

		return nil
	}

	resourceStsWorkloadIdentityPoolProviderData(provider, d)

	return nil
}

func resourceStsWorkloadIdentityPoolProviderUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	var opts []sts.UpdateProviderOption
	if d.HasChange("issuer_uri") {
		opts = append(opts, sts.WithUpdateProviderIssuerURI(d.Get("issuer_uri").(string)))
	}
	if d.HasChange("allowed_audiences") {
		opts = append(opts, sts.WithUpdateProviderAllowedAudiences(expandStringSet(d.Get("allowed_audiences").(*schema.Set))))
	}
	if d.HasChange("attribute_mapping") {
		opts = append(opts, sts.WithUpdateProviderAttributeMapping(expandAttributeMapping(d.Get("attribute_mapping"))))
	}
	if d.HasChange("attribute_condition") {
		opts = append(opts, sts.WithUpdateProviderAttributeCondition(d.Get("attribute_condition").(string)))
	}
	if d.HasChange("jwks_json") {
		opts = append(opts, sts.WithUpdateProviderJWKSJSON(d.Get("jwks_json").(string)))
	}

	provider, err := config.clientSts.UpdateProvider(ctx, d.Id(), opts...)
	if err != nil {
		return err
	}

	resourceStsWorkloadIdentityPoolProviderData(provider, d)

	return nil
}

func resourceStsWorkloadIdentityPoolProviderDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	if _, err := config.clientSts.DeleteProvider(ctx, d.Id()); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceStsWorkloadIdentityPoolProviderImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	poolName, _, ok := parseWorkloadIdentityProviderName(d.Id())
	if !ok {
		return nil, status.Error(codes.InvalidArgument,
			"id should be in the format projects/{project}/workloadIdentityPools/{pool_id}/providers/{provider_id}")
	}

	config := meta.(*Config)

	provider, err := config.clientSts.GetProvider(ctx, d.Id())
	if err != nil {
		return nil, err
	}

	resourceStsWorkloadIdentityPoolProviderData(provider, d)
	_ = d.Set("pool", poolName)

	return []*schema.ResourceData{d}, nil
}

// parseWorkloadIdentityProviderName splits a provider's resource name back
// into its pool's resource name and its own short id, and reports whether it
// was in the expected shape.
func parseWorkloadIdentityProviderName(name string) (poolName, providerID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "workloadIdentityPools" || parts[4] != "providers" ||
		parts[1] == "" || parts[3] == "" || parts[5] == "" {
		return "", "", false
	}

	return strings.Join(parts[:4], "/"), parts[5], true
}

func resourceStsWorkloadIdentityPoolProviderData(p sts.Provider, d *schema.ResourceData) {
	d.SetId(p.Name)
	_ = d.Set("name", p.Name)
	if poolName, providerID, ok := parseWorkloadIdentityProviderName(p.Name); ok {
		// Setting pool here is what makes the resource importable: an apply
		// gets it from the configuration, so nothing noticed a missing value
		// here, but an import has no configuration, and the resource is
		// ForceNew.
		_ = d.Set("pool", poolName)
		_ = d.Set("provider_id", providerID)
	}
	_ = d.Set("issuer_uri", p.IssuerUri)
	_ = d.Set("allowed_audiences", p.AllowedAudiences)
	_ = d.Set("attribute_mapping", flattenAttributeMapping(p.AttributeMapping))
	_ = d.Set("attribute_condition", p.AttributeCondition)
	_ = d.Set("jwks_json", p.JwksJson)
	_ = d.Set("state", p.State.String())
	_ = d.Set("create_time", formatTimestamp(p.CreateTime))
	_ = d.Set("update_time", formatTimestamp(p.UpdateTime))
	_ = d.Set("delete_time", formatTimestamp(p.DeleteTime))
}
