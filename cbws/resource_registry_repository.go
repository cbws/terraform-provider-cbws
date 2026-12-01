package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
	registrysdk "go.cbws.cloud/sdk/cbws/registry/v1alpha1"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// registryRepositoryIDPattern is the registry's own rule for a repository id.
// A repository id is a segment of every image path in it, which is why it is
// stricter than the vpc names and why it cannot change.
const registryRepositoryIDPattern = `^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`

// resourceRegistryRepository returns a *schema.Resource for a repository in the
// container registry, the resource every image path in a project is under.
//
// The service finishes every change inline and returns an operation that is
// already done, so the waits below return without polling.
func resourceRegistryRepository() *schema.Resource {
	return &schema.Resource{
		Description: "A repository in the CBWS container registry. Images are pushed to and " +
			"pulled from `{region}.registry.cbws.cloud/{project}/{repository_id}/{image}:{tag}` with " +
			"any Docker or OCI client; `uri` is that prefix.\n\n" +
			"A repository that already holds images is a resource as well, even when nothing " +
			"created it, so creating one under an id in use is refused with `ALREADY_EXISTS`. " +
			"Import it instead.\n\n" +
			"~> **A repository cannot be destroyed while it holds images.** The registry refuses " +
			"with a `FailedPrecondition`. Delete the images through the Docker registry API first.",

		CreateContext: withDiag(resourceRegistryRepositoryCreate),
		ReadContext:   withDiag(resourceRegistryRepositoryRead),
		UpdateContext: withDiag(resourceRegistryRepositoryUpdate),
		DeleteContext: withDiag(resourceRegistryRepositoryDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceRegistryRepositoryImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(5 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(5 * time.Minute),
			Delete: schema.DefaultTimeout(5 * time.Minute),
		},

		Schema: registryRepositorySchema(map[string]*schema.Schema{
			"repository_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRegexp(registryRepositoryIDPattern),
				Description: "The short name of the repository, unique within its project and " +
					"region, for example `releases`. Lowercase letters, digits and hyphens, " +
					"starting with a letter, ending with a letter or digit, at most 63 " +
					"characters. Changing this forces a new repository to be created.",
			},
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ForceNew:     true,
				ValidateFunc: validateRegion(),
				Description: "The region the repository is in, for example `nl-ein`. Defaults to " +
					"the provider's `region`, and to `nl-ein` when the provider sets none. Changing " +
					"this forces a new repository to be created.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the repository is created in. Defaults to the " +
					"provider's `project`. Changing this forces a new repository to be created.",
			},
			"description": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validation.StringLenBetween(0, 2048),
				Description:  "What the repository holds, for people. At most 2048 characters.",
			},
			"labels": {
				Type:        schema.TypeMap,
				Optional:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Labels for organising repositories.",
			},
		}),
	}
}

// registryRepositorySchema adds the attributes the registry computes to the
// ones a caller sets, so the resource and the data source describe a
// repository the same way.
func registryRepositorySchema(set map[string]*schema.Schema) map[string]*schema.Schema {
	computed := map[string]*schema.Schema{
		"name": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the repository, " +
				"`projects/{project}/regions/{region}/repositories/{repository_id}`.",
		},
		"uid": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "A system-assigned identifier, unique for every repository ever created. " +
				"A repository deleted and created again under the same name gets a new one.",
		},
		"uri": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The prefix images in this repository are addressed by, for example " +
				"`nl-ein.registry.cbws.cloud/my-project/releases`. An image is this prefix " +
				"followed by `/{image}:{tag}`.",
		},
		"etag": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The repository's version when it was last read, sent back on update " +
				"and delete so that a write is refused if the repository changed in the meantime.",
		},
		"image_count": {
			Type:        schema.TypeInt,
			Computed:    true,
			Description: "The number of images in the repository.",
		},
		"create_time": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "When the repository was created, in RFC 3339 format. For a repository " +
				"that held images before it was a resource, when its earliest image was.",
		},
		"update_time": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "When the repository or any of its images last changed, in RFC 3339 " +
				"format: an update to the repository, or a push, a tag or a deletion in it.",
		},
	}

	for key, s := range set {
		computed[key] = s
	}

	return computed
}

func resourceRegistryRepositoryCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	repositoryID := d.Get("repository_id").(string)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}
	parent := registryRegionName(project, registryRegion(d, config))

	log.Printf("[DEBUG] Creating new repository %s in %s", repositoryID, parent)

	// The registry adopts the key as the operation's id, and answers a repeat
	// on the same repository with the operation the first call recorded.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientRegistry.UnderlyingClient().CreateRepository(ctx, &registrypb.CreateRepositoryRequest{
		Parent:       parent,
		RepositoryId: repositoryID,
		Repository: &registrypb.Repository{
			Description: d.Get("description").(string),
			Labels:      expandStringMap(d.Get("labels")),
		},
	})
	if err != nil {
		return fmt.Errorf("error creating repository %s: %w", repositoryID, err)
	}

	// Before the wait, for the reason given in resourceComputeMachineCreate.
	d.SetId(parent + "/repositories/" + repositoryID)

	if _, err := waitForOperation(ctx, config.clientRegistry.Longrunning(), operation,
		d.Timeout(schema.TimeoutCreate), fmt.Sprintf("creation of repository %s", repositoryID)); err != nil {
		return err
	}

	return resourceRegistryRepositoryRead(ctx, d, meta)
}

func resourceRegistryRepositoryRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	repository, err := config.clientRegistry.UnderlyingClient().GetRepository(ctx, &registrypb.GetRepositoryRequest{
		Name: d.Id(),
	})
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing repository %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error when reading repository %s: %w", d.Id(), err)
	}

	setRegistryRepository(d, repository)
	_ = d.Set("description", repository.GetDescription())
	_ = d.Set("labels", repository.GetLabels())

	return nil
}

func resourceRegistryRepositoryUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	changes := &registrypb.Repository{Name: d.Id()}
	var paths []string
	if d.HasChange("description") {
		changes.Description = d.Get("description").(string)
		paths = append(paths, "description")
	}
	// The mask path replaces the whole map, so a label dropped from the
	// configuration is removed rather than kept.
	if d.HasChange("labels") {
		changes.Labels = expandStringMap(d.Get("labels"))
		paths = append(paths, "labels")
	}

	if len(paths) == 0 {
		return resourceRegistryRepositoryRead(ctx, d, meta)
	}

	changes.Etag = d.Get("etag").(string)

	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientRegistry.UnderlyingClient().UpdateRepository(ctx, &registrypb.UpdateRepositoryRequest{
		Repository: changes,
		UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
	})
	if err != nil {
		return fmt.Errorf("error updating repository %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientRegistry.Longrunning(), operation,
		d.Timeout(schema.TimeoutUpdate), fmt.Sprintf("update of repository %s", d.Id())); err != nil {
		return err
	}

	return resourceRegistryRepositoryRead(ctx, d, meta)
}

func resourceRegistryRepositoryDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientRegistry.UnderlyingClient().DeleteRepository(ctx, &registrypb.DeleteRepositoryRequest{
		Name: d.Id(),
		Etag: d.Get("etag").(string),
	})
	if err != nil {
		// A repository that is already gone satisfies the destroy; see
		// resourceVpcDelete.
		if isNotFound(err) {
			log.Printf("[WARN] Repository %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		// A repository that still holds images is refused with
		// REPOSITORY_NOT_EMPTY, which describeReason words. Wrapped with %w so
		// diagnosticsFromError still reaches the status.
		return fmt.Errorf("error deleting repository %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientRegistry.Longrunning(), operation,
		d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of repository %s", d.Id())); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceRegistryRepositoryImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, _, ok := parseRegistryRepositoryName(name); !ok {
		return nil, fmt.Errorf("invalid repository ID %q, expected "+
			"projects/{project}/regions/{region}/repositories/{repository_id}", name)
	}

	if err := resourceRegistryRepositoryRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID when the repository is gone; see resourceVpcImportState.
	if d.Id() == "" {
		return nil, fmt.Errorf("repository %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// setRegistryRepository writes what the registry computes about a repository,
// and the project, region and id its name is made of, so that an import
// populates them and the next plan does not propose a replacement.
func setRegistryRepository(d *schema.ResourceData, repository *registrypb.Repository) {
	_ = d.Set("name", repository.GetName())
	_ = d.Set("uid", repository.GetUid())
	_ = d.Set("uri", repository.GetUri())
	_ = d.Set("etag", repository.GetEtag())
	_ = d.Set("image_count", int(repository.GetImageCount()))
	_ = d.Set("create_time", formatTimestamp(repository.GetCreateTime()))
	_ = d.Set("update_time", formatTimestamp(repository.GetUpdateTime()))

	if project, region, repositoryID, ok := parseRegistryRepositoryName(repository.GetName()); ok {
		_ = d.Set("project", project)
		_ = d.Set("region", region)
		_ = d.Set("repository_id", repositoryID)
	}
}

// formatTimestamp renders a time as RFC 3339, or as the empty string when the
// service sent none.
func formatTimestamp(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}

	return t.AsTime().UTC().Format(time.RFC3339)
}

// expandStringMap turns a TypeMap of strings into the map a request carries.
func expandStringMap(v interface{}) map[string]string {
	raw, _ := v.(map[string]interface{})
	if len(raw) == 0 {
		return nil
	}

	out := make(map[string]string, len(raw))
	for key, value := range raw {
		out[key] = value.(string)
	}

	return out
}

// registryRegion is the region a repository is addressed in: the resource's
// own, else the provider's, else the registry's default region.
//
// Unlike getRegion it never fails. The registry names a default region of its
// own, the one its SDK addresses a repository in when the caller names none, so
// leaving the region out here is not a guess at where the repository lives.
func registryRegion(d TerraformResourceData, config *Config) string {
	if region, err := getRegion(d, config); err == nil {
		return region
	}

	return registrysdk.DefaultRegion
}

// registryRegionName is a project in a region, the parent of its repositories.
func registryRegionName(project, region string) string {
	return fmt.Sprintf("projects/%s/regions/%s", project, region)
}

// parseRegistryRepositoryName splits a repository resource name into its
// project, region and short name, reporting whether it had the
// projects/{project}/regions/{region}/repositories/{repository} shape.
func parseRegistryRepositoryName(name string) (project, region, repositoryID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "regions" || parts[4] != "repositories" {
		return "", "", "", false
	}
	if parts[1] == "" || parts[3] == "" || parts[5] == "" {
		return "", "", "", false
	}

	return parts[1], parts[3], parts[5], true
}
