package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
	registrysdk "go.cbws.cloud/sdk/cbws/registry/v1alpha1"
)

// dataSourceRegistryRepositories lists the repositories of a project.
func dataSourceRegistryRepositories() *schema.Resource {
	repository := registryRepositorySchema(map[string]*schema.Schema{
		"repository_id": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The short name of the repository.",
		},
		"region": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The region the repository is in.",
		},
		"description": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "What the repository holds, for people.",
		},
		"labels": {
			Type:        schema.TypeMap,
			Computed:    true,
			Elem:        &schema.Schema{Type: schema.TypeString},
			Description: "Labels for organising repositories.",
		},
	})
	// An entry is read, never written back, so it carries no version to send.
	delete(repository, "etag")

	return &schema.Resource{
		Description: "Lists the container registry repositories of a project, in every region " +
			"unless `region` names one. Use `cbws_registry_repository` to read a single " +
			"repository by its id.",

		ReadContext: withDiag(dataSourceRegistryRepositoriesRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The project whose repositories to list. Defaults to the provider's `project`.",
			},
			// Defaulted to every region rather than to the provider's region or
			// nl-ein, as the single data source is: a listing that silently
			// covered one region would hide the repositories in the others.
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateRegion(),
				Description: "The region to list repositories in, for example `nl-ein`. Defaults " +
					"to every region, not to the provider's `region`.",
			},
			"repositories": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "The repositories, in the order the registry returns them. Each " +
					"entry carries `name`, `repository_id`, `region`, `description`, `labels`, " +
					"`uid`, `uri`, `image_count`, `create_time` and `update_time`.",
				Elem: &schema.Resource{Schema: repository},
			},
		},
	}
}

func dataSourceRegistryRepositoriesRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}
	region := d.Get("region").(string)
	if region == "" {
		region = registrysdk.AnyRegion
	}
	parent := registryRegionName(project, region)

	found, err := registryPages(ctx, func(ctx context.Context, token string) ([]*registrypb.Repository, string, error) {
		response, err := config.clientRegistry.UnderlyingClient().ListRepositories(ctx, &registrypb.ListRepositoriesRequest{
			Parent:    parent,
			PageToken: token,
		})

		return response.GetRepositories(), response.GetNextPageToken(), err
	})
	if err != nil {
		return fmt.Errorf("error listing the repositories in %s: %w", parent, err)
	}

	repositories := make([]interface{}, 0, len(found))
	for _, r := range found {
		_, entryRegion, repositoryID, _ := parseRegistryRepositoryName(r.GetName())

		repositories = append(repositories, map[string]interface{}{
			"name":          r.GetName(),
			"repository_id": repositoryID,
			"region":        entryRegion,
			"description":   r.GetDescription(),
			"labels":        r.GetLabels(),
			"uid":           r.GetUid(),
			"uri":           r.GetUri(),
			"image_count":   int(r.GetImageCount()),
			"create_time":   formatTimestamp(r.GetCreateTime()),
			"update_time":   formatTimestamp(r.GetUpdateTime()),
		})
	}

	d.SetId(parent + "/repositories")
	_ = d.Set("project", project)

	return d.Set("repositories", repositories)
}
