package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// dataSourceRegistryManifests lists the manifests pushed to one image.
func dataSourceRegistryManifests() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the manifests pushed to a container image, the most recently " +
			"pushed first. Use `cbws_registry_manifest` to resolve a single tag or digest.",

		ReadContext: withDiag(dataSourceRegistryManifestsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: registryLocation(map[string]*schema.Schema{
			"image": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateRegexp(registryImagePattern),
				Description:  "The image's name in the repository, for example `app`.",
			},
			"manifests": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "The manifests, the most recently pushed first. Each entry carries " +
					"`name`, `digest`, `uri`, `tags`, `media_type`, `size_bytes`, `platforms`, " +
					"`push_time` and `pull_time`, as `cbws_registry_manifest` describes them.",
				Elem: &schema.Resource{Schema: registryManifestAttributes()},
			},
		}),
	}
}

func dataSourceRegistryManifestsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	repository, err := registryRepositoryName(d, config)
	if err != nil {
		return err
	}
	image := repository + "/images/" + d.Get("image").(string)

	found, err := registryPages(ctx, func(ctx context.Context, token string) ([]*registrypb.Manifest, string, error) {
		response, err := config.clientRegistry.UnderlyingClient().ListManifests(ctx, &registrypb.ListManifestsRequest{
			Parent:    image,
			PageToken: token,
		})

		return response.GetManifests(), response.GetNextPageToken(), err
	})
	if err != nil {
		return fmt.Errorf("error listing the manifests of %s: %w", image, err)
	}

	manifests := make([]interface{}, 0, len(found))
	for _, manifest := range found {
		manifests = append(manifests, flattenRegistryManifest(manifest))
	}

	d.SetId(image + "/manifests")
	setRegistryLocation(d, repository)

	return d.Set("manifests", manifests)
}
