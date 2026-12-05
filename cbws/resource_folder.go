package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/errwrap"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// resourceFolder returns a *schema.Resource that allows a customer to declare
// a CBWS folder: a node between an organization and its projects (or other
// folders) that projects and folders inherit IAM policy from.
func resourceFolder() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A CBWS folder, a node between an organization and its projects. A project or " +
			"another folder can sit under it, inheriting its IAM policy.",

		CreateContext: withDiag(resourceFolderCreate),
		ReadContext:   withDiag(resourceFolderRead),
		UpdateContext: withDiag(resourceFolderUpdate),
		DeleteContext: withDiag(resourceFolderDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceFolderImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Second),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(30 * time.Second),
			Delete: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the folder, `folders/{folder}`.",
			},
			// Mutable, unlike project's organization: MoveFolder lets a folder
			// move to a different parent, organization or folder, within the
			// same organization. The server, not this provider, refuses a move
			// that would cross organizations, close a cycle or nest too deep.
			"parent": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateFolderParent(),
				Description: "The parent of the folder, `organizations/{organization}` or " +
					"`folders/{folder}`. Defaults to the provider's `organization`. Can be changed " +
					"in place, which moves the folder; the server refuses a move that would cross " +
					"organizations, close a cycle, or nest folders too deep.",
			},
			"display_name": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateFolderDisplayName(),
				Description: "A human-readable name for the folder, 1 to 30 letters, digits, spaces, " +
					"hyphens and underscores, unique among the folders that share a parent. Can be " +
					"changed in place.",
			},
			"organization": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The organization the folder is in, whatever its depth, in the form " +
					"`organizations/{organization}`.",
			},
		},
	}
}

func resourceFolderCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	displayName := d.Get("display_name").(string)

	parent, ok := d.GetOk("parent")
	if !ok {
		organization, err := getOrganization(d, config)
		if err != nil {
			return err
		}
		parent = fmt.Sprintf("organizations/%s", organization)
	}

	log.Printf("[DEBUG]: Creating new folder %q in %s", displayName, parent)

	folder, err := config.clientProjects.CreateFolder(ctx, parent.(string), displayName)
	if err != nil {
		return fmt.Errorf("error creating folder %q: %s", displayName, err)
	}

	d.SetId(folder.Name)

	return resourceFolderRead(ctx, d, meta)
}

func resourceFolderRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	id := strings.TrimPrefix(d.Id(), "folders/")
	folder, err := config.clientProjects.GetFolder(ctx, id)
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing folder %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when reading folder %s: {{err}}", d.Id()), err)
	}

	_ = d.Set("name", folder.Name)
	_ = d.Set("parent", folder.Parent)
	_ = d.Set("display_name", folder.DisplayName)
	_ = d.Set("organization", folder.Organization)

	return nil
}

// resourceFolderUpdate renames and/or moves a folder in place. Both fields are mutable, and
// either or both may have changed in the same apply.
func resourceFolderUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	id := strings.TrimPrefix(d.Id(), "folders/")

	if d.HasChange("display_name") {
		displayName := d.Get("display_name").(string)
		log.Printf("[DEBUG]: Renaming folder %s to %q", d.Id(), displayName)

		folder, err := config.clientProjects.UpdateFolder(ctx, id, displayName, "")
		if err != nil {
			return errwrap.Wrapf(fmt.Sprintf("Error when renaming folder %s: {{err}}", d.Id()), err)
		}
		if folder.GetDisplayName() != displayName {
			return fmt.Errorf("folder %s still reports display name %q after an update to %q",
				d.Id(), folder.GetDisplayName(), displayName)
		}
	}

	if d.HasChange("parent") {
		destination := d.Get("parent").(string)
		log.Printf("[DEBUG]: Moving folder %s to %s", d.Id(), destination)

		if _, err := config.clientProjects.MoveFolder(ctx, id, destination, ""); err != nil {
			return errwrap.Wrapf(fmt.Sprintf("Error when moving folder %s to %s: {{err}}", d.Id(), destination), err)
		}
	}

	return resourceFolderRead(ctx, d, meta)
}

func resourceFolderDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	id := strings.TrimPrefix(d.Id(), "folders/")

	_, err := config.clientProjects.DeleteFolder(ctx, id, "")
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Folder %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when deleting folder %s: {{err}}", d.Id()), err)
	}

	d.SetId("")
	return nil
}

// resourceFolderImportState adopts a folder that already exists. Unlike a project, a folder has
// no separate short-name attribute to populate before the read: its id is already folders/{uuid},
// which Read already parses, so this only has to validate the shape and delegate.
func resourceFolderImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	if !strings.HasPrefix(d.Id(), "folders/") || strings.TrimPrefix(d.Id(), "folders/") == "" {
		return nil, fmt.Errorf("id should be in the form folders/{folder}")
	}

	if err := resourceFolderRead(ctx, d, meta); err != nil {
		return nil, err
	}

	if d.Id() == "" {
		return nil, fmt.Errorf("folder does not exist, so there is nothing to import")
	}

	return []*schema.ResourceData{d}, nil
}
