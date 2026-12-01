package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// dataSourceRegistryImage reads one image in a repository. An image that does
// not exist is an error, for the reason given on dataSourceK8sCluster.
func dataSourceRegistryImage() *schema.Resource {
	attributes := registryImageAttributes()
	attributes["image"] = &schema.Schema{
		Type:         schema.TypeString,
		Required:     true,
		ValidateFunc: validateRegexp(registryImagePattern),
		Description:  "The image's name in the repository, for example `app`.",
	}

	return &schema.Resource{
		Description: "Looks up an image in a container registry repository: everything pushed " +
			"under one name, such as `app` in `nl-ein.registry.cbws.cloud/my-project/releases/app`. " +
			"Use `cbws_registry_manifest` to read what one of its tags points at.",

		ReadContext: withDiag(dataSourceRegistryImageRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: registryLocation(attributes),
	}
}

func dataSourceRegistryImageRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	repository, err := registryRepositoryName(d, config)
	if err != nil {
		return err
	}
	name := repository + "/images/" + d.Get("image").(string)

	image, err := config.clientRegistry.UnderlyingClient().GetImage(ctx, &registrypb.GetImageRequest{Name: name})
	if err != nil {
		return fmt.Errorf("error reading image %s: %w", name, err)
	}

	d.SetId(image.GetName())
	setRegistryLocation(d, repository)

	return setAll(d, flattenRegistryImage(image))
}
