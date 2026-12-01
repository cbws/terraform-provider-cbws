package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// dataSourceRegistryRepository reads one repository of the container registry.
// A repository that does not exist is an error, for the reason given on
// dataSourceK8sCluster.
func dataSourceRegistryRepository() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a repository in the CBWS container registry, for example to " +
			"read the `uri` images in it are pushed to.",

		ReadContext: withDiag(dataSourceRegistryRepositoryRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: registryRepositorySchema(map[string]*schema.Schema{
			"repository_id": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateRegexp(registryRepositoryIDPattern),
				Description:  "The short name of the repository, for example `releases`.",
			},
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateRegion(),
				Description: "The region the repository is in, for example `nl-ein`. Defaults to " +
					"the provider's `region`, and to `nl-ein` when the provider sets none.",
			},
			"project": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The project the repository is in. Defaults to the provider's `project`.",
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
		}),
	}
}

func dataSourceRegistryRepositoryRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}
	name := registryRegionName(project, registryRegion(d, config)) + "/repositories/" + d.Get("repository_id").(string)

	repository, err := config.clientRegistry.UnderlyingClient().GetRepository(ctx, &registrypb.GetRepositoryRequest{
		Name: name,
	})
	if err != nil {
		return fmt.Errorf("error reading repository %s: %w", name, err)
	}

	d.SetId(repository.GetName())
	setRegistryRepository(d, repository)
	_ = d.Set("description", repository.GetDescription())
	_ = d.Set("labels", repository.GetLabels())

	return nil
}
