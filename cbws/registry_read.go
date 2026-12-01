package cbws

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// The registry data sources read through the generated client rather than the
// SDK's helpers, because those are bound to the project the provider's client
// was built for, and every data source here takes a project of its own.

// registryImagePattern is the registry's rule for an image name: one path
// segment, lowercase letters and digits separated by dots or hyphens.
const registryImagePattern = `^[a-z0-9]+(?:(?:\.|-+)[a-z0-9]+)*$`

// registryPages drains a listing, following its page token until the service
// returns none. A token that repeats ends the listing instead of looping on it.
func registryPages[T any](ctx context.Context, fetch func(ctx context.Context, token string) ([]T, string, error)) ([]T, error) {
	var all []T

	token := ""
	for {
		page, next, err := fetch(ctx, token)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)

		if next == "" || next == token {
			return all, nil
		}
		token = next
	}
}

// registryRepositoryName is the resource name a data source's project, region
// and repository_id arguments name.
func registryRepositoryName(d *schema.ResourceData, config *Config) (string, error) {
	project, err := getProject(d, config)
	if err != nil {
		return "", err
	}

	return registryRegionName(project, registryRegion(d, config)) + "/repositories/" + d.Get("repository_id").(string), nil
}

// lastSegment is the short name at the end of a resource name.
func lastSegment(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

// registryLocation is the schema every image and manifest data source starts
// from: the repository it reads in, and in which project and region.
func registryLocation(set map[string]*schema.Schema) map[string]*schema.Schema {
	location := map[string]*schema.Schema{
		"project": {
			Type:        schema.TypeString,
			Optional:    true,
			Computed:    true,
			Description: "The project the repository is in. Defaults to the provider's `project`.",
		},
		"region": {
			Type:         schema.TypeString,
			Optional:     true,
			Computed:     true,
			ValidateFunc: validateRegion(),
			Description: "The region the repository is in, for example `nl-ein`. Defaults to " +
				"the provider's `region`, and to `nl-ein` when the provider sets none.",
		},
		"repository_id": {
			Type:         schema.TypeString,
			Required:     true,
			ValidateFunc: validateRegexp(registryRepositoryIDPattern),
			Description:  "The short name of the repository, for example `releases`.",
		},
	}

	for key, s := range set {
		location[key] = s
	}

	return location
}

// setRegistryLocation writes back the project and region a read was made in,
// so that a defaulted one is visible.
func setRegistryLocation(d *schema.ResourceData, repositoryName string) {
	if project, region, _, ok := parseRegistryRepositoryName(repositoryName); ok {
		_ = d.Set("project", project)
		_ = d.Set("region", region)
	}
}

// registryImageAttributes describes an image, for the image data source and
// for each entry of the images list.
func registryImageAttributes() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"name": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the image, " +
				"`projects/{project}/regions/{region}/repositories/{repository}/images/{image}`.",
		},
		"uri": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "What to pull the image as, without a tag or digest, for example " +
				"`nl-ein.registry.cbws.cloud/my-project/releases/app`.",
		},
		"manifest_count": {
			Type:     schema.TypeInt,
			Computed: true,
			Description: "The number of manifests pushed to the image and not deleted. A " +
				"multi-platform image counts once, as its index.",
		},
		"pull_count": {
			Type:        schema.TypeInt,
			Computed:    true,
			Description: "How often any of the image's manifests has been pulled.",
		},
		"create_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the image was first pushed, in RFC 3339 format.",
		},
		"update_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the image last changed, by a push, a tag or a deletion, in RFC 3339 format.",
		},
	}
}

func flattenRegistryImage(image *registrypb.Image) map[string]interface{} {
	return map[string]interface{}{
		"name":           image.GetName(),
		"uri":            image.GetUri(),
		"manifest_count": int(image.GetManifestCount()),
		"pull_count":     int(image.GetPullCount()),
		"create_time":    formatTimestamp(image.GetCreateTime()),
		"update_time":    formatTimestamp(image.GetUpdateTime()),
	}
}

// registryManifestAttributes describes a manifest, for the manifest data
// source and for each entry of the manifests list.
func registryManifestAttributes() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"name": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the manifest, which names it by its digest " +
				"however it was looked up.",
		},
		"digest": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The manifest's digest, for example `sha256:39e9...4819`.",
		},
		"uri": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "What to pull the manifest as, pinned to its digest, for example " +
				"`nl-ein.registry.cbws.cloud/my-project/releases/app@sha256:39e9...4819`.",
		},
		"tags": {
			Type:        schema.TypeList,
			Computed:    true,
			Description: "The tags pointing at this manifest, each with `name`, `push_time` and `pull_time`.",
			Elem: &schema.Resource{
				Schema: map[string]*schema.Schema{
					"name": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "The tag, for example `v1.4.3`.",
					},
					"push_time": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "When the tag was last pointed at this manifest, in RFC 3339 format.",
					},
					"pull_time": {
						Type:     schema.TypeString,
						Computed: true,
						Description: "When the manifest was last pulled by this tag, in RFC 3339 " +
							"format. Empty if it never was.",
					},
				},
			},
		},
		"media_type": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The manifest's media type, for example " +
				"`application/vnd.oci.image.index.v1+json` for a multi-platform image.",
		},
		"size_bytes": {
			Type:     schema.TypeInt,
			Computed: true,
			Description: "The size in bytes of everything the manifest references, layers " +
				"included. For an index that is the sum over its platforms.",
		},
		"platforms": {
			Type:     schema.TypeList,
			Computed: true,
			Description: "The platforms an index holds, each with `os`, `architecture`, " +
				"`variant` and the `digest` of its own manifest. Empty for a manifest that is " +
				"not an index.",
			Elem: &schema.Resource{
				Schema: map[string]*schema.Schema{
					"os": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "The operating system, for example `linux`.",
					},
					"architecture": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "The CPU architecture, for example `amd64`.",
					},
					"variant": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "The architecture's variant where it has one, for example `v8`.",
					},
					"digest": {
						Type:        schema.TypeString,
						Computed:    true,
						Description: "The digest of this platform's own manifest.",
					},
				},
			},
		},
		"push_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the manifest was pushed, in RFC 3339 format.",
		},
		"pull_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the manifest was last pulled, in RFC 3339 format. Empty if it never was.",
		},
	}
}

func flattenRegistryManifest(manifest *registrypb.Manifest) map[string]interface{} {
	tags := make([]interface{}, 0, len(manifest.GetTags()))
	for _, tag := range manifest.GetTags() {
		tags = append(tags, map[string]interface{}{
			"name":      tag.GetName(),
			"push_time": formatTimestamp(tag.GetPushTime()),
			"pull_time": formatTimestamp(tag.GetPullTime()),
		})
	}

	platforms := make([]interface{}, 0, len(manifest.GetPlatforms()))
	for _, platform := range manifest.GetPlatforms() {
		platforms = append(platforms, map[string]interface{}{
			"os":           platform.GetOs(),
			"architecture": platform.GetArchitecture(),
			"variant":      platform.GetVariant(),
			"digest":       platform.GetDigest(),
		})
	}

	return map[string]interface{}{
		"name":       manifest.GetName(),
		"digest":     manifest.GetDigest(),
		"uri":        manifest.GetUri(),
		"tags":       tags,
		"media_type": manifest.GetMediaType(),
		"size_bytes": int(manifest.GetSizeBytes()),
		"platforms":  platforms,
		"push_time":  formatTimestamp(manifest.GetPushTime()),
		"pull_time":  formatTimestamp(manifest.GetPullTime()),
	}
}

// setAll writes every attribute of a flattened entry onto d.
func setAll(d *schema.ResourceData, attributes map[string]interface{}) error {
	for key, value := range attributes {
		if err := d.Set(key, value); err != nil {
			return fmt.Errorf("error setting %s: %w", key, err)
		}
	}

	return nil
}
