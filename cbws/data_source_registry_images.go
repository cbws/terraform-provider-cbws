package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// dataSourceRegistryImages lists the images in one repository.
func dataSourceRegistryImages() *schema.Resource {
	image := registryImageAttributes()
	image["image"] = &schema.Schema{
		Type:        schema.TypeString,
		Computed:    true,
		Description: "The image's name in the repository, for example `app`.",
	}

	return &schema.Resource{
		Description: "Lists the images in a container registry repository. Use " +
			"`cbws_registry_image` to read a single image by name.",

		ReadContext: withDiag(dataSourceRegistryImagesRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: registryLocation(map[string]*schema.Schema{
			"images": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "The images, in the order the registry returns them. Each entry " +
					"carries `name`, `image`, `uri`, `manifest_count`, `pull_count`, " +
					"`create_time` and `update_time`.",
				Elem: &schema.Resource{Schema: image},
			},
		}),
	}
}

func dataSourceRegistryImagesRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	repository, err := registryRepositoryName(d, config)
	if err != nil {
		return err
	}

	found, err := registryPages(ctx, func(ctx context.Context, token string) ([]*registrypb.Image, string, error) {
		response, err := config.clientRegistry.UnderlyingClient().ListImages(ctx, &registrypb.ListImagesRequest{
			Parent:    repository,
			PageToken: token,
		})

		return response.GetImages(), response.GetNextPageToken(), err
	})
	if err != nil {
		return fmt.Errorf("error listing the images in %s: %w", repository, err)
	}

	images := make([]interface{}, 0, len(found))
	for _, image := range found {
		entry := flattenRegistryImage(image)
		entry["image"] = lastSegment(image.GetName())
		images = append(images, entry)
	}

	d.SetId(repository + "/images")
	setRegistryLocation(d, repository)

	return d.Set("images", images)
}
