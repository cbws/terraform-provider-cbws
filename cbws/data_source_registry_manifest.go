package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// dataSourceRegistryManifest resolves a tag or a digest to one manifest. A
// reference that names nothing is an error, for the reason given on
// dataSourceK8sCluster.
func dataSourceRegistryManifest() *schema.Resource {
	attributes := registryManifestAttributes()
	attributes["image"] = &schema.Schema{
		Type:         schema.TypeString,
		Required:     true,
		ValidateFunc: validateRegexp(registryImagePattern),
		Description:  "The image's name in the repository, for example `app`.",
	}
	attributes["reference"] = &schema.Schema{
		Type:     schema.TypeString,
		Required: true,
		Description: "A tag, such as `v1.4.3`, or a digest, such as `sha256:39e9...4819`. A " +
			"tag reads the manifest it points at when the data source is read.",
	}

	return &schema.Resource{
		Description: "Resolves a tag or a digest of a container image to the manifest it " +
			"points at now. Use it to pin a deployment to an image by digest: reference " +
			"`uri`, which is pinned to the digest, so that a tag moved to another image shows " +
			"as a change in the next plan instead of reaching running workloads unreviewed.",

		ReadContext: withDiag(dataSourceRegistryManifestRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: registryLocation(attributes),
	}
}

func dataSourceRegistryManifestRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	repository, err := registryRepositoryName(d, config)
	if err != nil {
		return err
	}
	name := repository + "/images/" + d.Get("image").(string) + "/manifests/" + d.Get("reference").(string)

	manifest, err := config.clientRegistry.UnderlyingClient().GetManifest(ctx, &registrypb.GetManifestRequest{Name: name})
	if err != nil {
		return fmt.Errorf("error reading manifest %s: %w", name, err)
	}

	// Named by the digest, which a tag resolved to, so the ID says which
	// manifest was read rather than how it was asked for.
	d.SetId(manifest.GetName())
	setRegistryLocation(d, repository)

	return setAll(d, flattenRegistryManifest(manifest))
}
