package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	projectspb "go.cbws.cloud/api/projects/v1alpha1"
	v1alpha2 "go.cbws.cloud/sdk/cbws/projects/v1alpha1"

	"github.com/hashicorp/errwrap"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// organizationService is the service that the projects API names a project's
// organization under. It is read from the resource reference on
// CreateProjectRequest.parent, so it is the API definition's to change and not
// restated here.
var organizationService = func() string {
	parent := (&projectspb.CreateProjectRequest{}).ProtoReflect().Descriptor().Fields().ByName("parent")
	reference, _ := proto.GetExtension(parent.Options(), annotations.E_ResourceReference).(*annotations.ResourceReference)
	service, _, _ := strings.Cut(reference.GetType(), "/")

	return service
}()

// organizationParent is the full resource name CreateProject takes as the
// parent of a project in organization.
func organizationParent(organization string) string {
	return fmt.Sprintf("//%s/organizations/%s", organizationService, organization)
}

// resourceProject returns a *schema.Resource that allows a customer
// to declare a CBWS Project resource.
func resourceProject() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A CBWS project, the container every other resource belongs to. A service has " +
			"to be enabled on the project with `cbws_project_service` before that service's " +
			"resources can be created in it.",

		CreateContext: withDiag(resourceProjectCreate),
		ReadContext:   withDiag(resourceProjectRead),
		UpdateContext: withDiag(resourceProjectUpdate),
		DeleteContext: withDiag(resourceProjectDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceProjectImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Second),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(30 * time.Second),
			Delete: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the project, `projects/{project}`.",
			},
			"project": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateProjectName(),
				Description: "The short name of the project, at most 32 characters, unique across the " +
					"platform and used in every resource name beneath it. Changing this forces a new " +
					"project to be created.",
			},
			// Mutable, unlike organization below: it was ForceNew too, back when
			// UpdateProject was declared but unimplemented, and that made changing
			// a label destroy the project and everything in it.
			"display_name": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateProjectDisplayName(),
				Description: "A human-readable name for the project, at most 255 characters. Can be " +
					"changed in place.",
			},
			"organization": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The organization that owns the project. Defaults to the provider's " +
					"`organization`. Changing this forces a new project to be created.",
			},
			// Mutable, like display_name: MoveProject lets a project move to a
			// different folder, or out to its organization directly, within the
			// organization it already belongs to. The server, not this provider,
			// refuses a destination in another organization.
			"parent": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateFolderParent(),
				Description: "The direct parent of the project, `organizations/{organization}` or " +
					"`folders/{folder}`. Defaults to `organization`. A folder must be in " +
					"`organization`. Can be changed in place, which moves the project; the server " +
					"refuses a destination outside `organization`, since a project cannot change " +
					"which organization it belongs to.",
			},
			"unique_id": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The UUID the platform assigned to the project.",
			},
		},
	}
}

// createParent is the parent CreateProject takes for d: the folder in
// `parent` when it names one, and otherwise the organization. CreateProject
// takes a folder in its short form, but an organization only as its full
// resource name.
func createParent(d *schema.ResourceData, organization string) string {
	if parent := d.Get("parent").(string); strings.HasPrefix(parent, "folders/") {
		return parent
	}

	return organizationParent(organization)
}

func resourceProjectCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	projectName := d.Get("project").(string)

	var err error
	log.Printf("[DEBUG]: Creating new project %s", projectName)

	organization, err := getOrganization(d, config)
	if err != nil {
		return err
	}
	parent := createParent(d, organization)
	options := []v1alpha2.CreateProjectOption{}
	if _, ok := d.GetOk("display_name"); ok {
		options = append(options, v1alpha2.WithCreateProjectDisplayName(d.Get("display_name").(string)))
	}
	project, err := config.clientProjects.CreateProject(ctx, parent, projectName, options...)
	if err != nil {
		return fmt.Errorf("error creating project %s: %s. ", projectName, err)
	}

	d.SetId(project.Name)

	err = resourceProjectRead(ctx, d, meta)
	if err != nil {
		return err
	}

	return nil
}

func resourceProjectRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	projectName := d.Get("project").(string)

	p, err := config.clientProjects.GetProject(ctx, projectName)
	if err != nil {
		if e, ok := status.FromError(err); ok {
			switch e.Code() {
			case codes.NotFound:
				log.Printf("[WARN] Removing project %s because it's gone", d.Id())
				// The resource doesn't exist anymore
				d.SetId("")

				return nil
			}
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when reading project %s: {{err}}", d.Id()), err)
	}

	_ = d.Set("name", p.Name)
	_ = d.Set("project", strings.Split(p.Name, "/")[1])
	_ = d.Set("display_name", p.DisplayName)
	_ = d.Set("organization", strings.Split(p.Organization, "/")[1])
	_ = d.Set("unique_id", p.UniqueId)
	_ = d.Set("parent", p.Parent)

	return nil
}

// resourceProjectUpdate changes a project's display name and its parent in
// place.
//
// Those are the only fields the API lets a project change: name, organization
// and unique_id are all identity or output, so every other attribute stays
// ForceNew and this function never sees them. Either or both may have changed
// in the same apply.
func resourceProjectUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	if d.HasChange("display_name") {
		displayName := d.Get("display_name").(string)
		log.Printf("[DEBUG]: Updating display name of project %s", d.Id())

		// The SDK client publishes no UpdateProject convenience method, so this one
		// call goes through the generated stub, the way compute reaches through for
		// its machine actions.
		//
		// The mask is explicit and names the single field being written. projects
		// rejects an empty mask with InvalidArgument rather than answering OK
		// without writing anything, which is the failure mode that kept IAM's
		// UpdateRole bug invisible, but do not rely on the server for that:
		// send the mask, and check the value that comes back.
		project, err := config.clientProjects.UnderlyingClient().UpdateProject(ctx, &projectspb.UpdateProjectRequest{
			Project: &projectspb.Project{
				Name:        d.Id(),
				DisplayName: displayName,
			},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
		})
		if err != nil {
			return errwrap.Wrapf(fmt.Sprintf("Error when updating project %s: {{err}}", d.Id()), err)
		}

		if project.GetDisplayName() != displayName {
			return fmt.Errorf("project %s still reports display name %q after an update to %q",
				d.Id(), project.GetDisplayName(), displayName)
		}
	}

	if d.HasChange("parent") {
		destination := d.Get("parent").(string)
		log.Printf("[DEBUG]: Moving project %s to %s", d.Id(), destination)

		if _, err := config.clientProjects.MoveProject(ctx, d.Get("project").(string), destination, ""); err != nil {
			return errwrap.Wrapf(fmt.Sprintf("Error when moving project %s to %s: {{err}}", d.Id(), destination), err)
		}
	}

	return resourceProjectRead(ctx, d, meta)
}

func resourceProjectDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	projectName := d.Get("project").(string)

	_, err := config.clientProjects.DeleteProject(ctx, projectName)
	if err != nil {
		// This resource had the already-gone case right before the others did;
		// it now shares their helper rather than spelling the check out.
		if isNotFound(err) {
			log.Printf("[WARN] Project %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when deleting project %s: {{err}}", d.Id()), err)
	}

	d.SetId("")
	return nil
}

// resourceProjectImportState adopts a project that already exists.
//
// The read below looks the project up by the "project" attribute rather than by
// d.Id(), and on an import nothing has populated that yet. Without parsing the
// ID here the read therefore asked the API for an empty name, which the platform
// rejects as a permission failure on //projects.cbws.xyz/projects/ -- an access
// error for what is really a malformed request, and unrelated to the caller's
// own grants. Parse the ID first, as resource_project_service.go and
// resource_service_account.go do.
func resourceProjectImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	split := strings.Split(d.Id(), "/")

	if len(split) != 2 || split[0] != "projects" || split[1] == "" {
		return nil, status.Error(codes.InvalidArgument,
			"id should be in format of projects/{project}")
	}

	if err := d.Set("project", split[1]); err != nil {
		return nil, err
	}

	if err := resourceProjectRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID when the project is gone, which is right for a refresh
	// and useless as an import result: Terraform would report only its generic
	// "cannot import non-existent remote object". Name the project instead.
	if d.Id() == "" {
		return nil, fmt.Errorf("project %s does not exist, so there is nothing to import", split[1])
	}

	return []*schema.ResourceData{d}, nil
}
