package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// parent moves the project via MoveProject rather than forcing a replacement.
func TestResourceProjectParentIsUpdatable(t *testing.T) {
	if resourceProject().Schema["parent"].ForceNew {
		t.Error("parent must not be ForceNew: MoveProject can change it in place")
	}
}

// TestCreateParent checks that a folder parent is created in directly, and
// that anything else creates the project in its organization.
func TestCreateParent(t *testing.T) {
	const organization = "3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10"
	const folder = "folders/7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f"

	for parent, want := range map[string]string{
		"":                              organizationParent(organization),
		"organizations/" + organization: organizationParent(organization),
		folder:                          folder,
	} {
		d := schema.TestResourceDataRaw(t, resourceProject().Schema, map[string]interface{}{
			"project": "my-project",
			"parent":  parent,
		})
		if got := createParent(d, organization); got != want {
			t.Errorf("createParent with parent %q = %q, want %q", parent, got, want)
		}
	}
}

// TestOrganizationParent checks that the projects API definition still names the
// service its parents belong to. Without the resource reference the parent
// would lose its host and every project create would fail.
func TestOrganizationParent(t *testing.T) {
	parent := organizationParent("3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10")

	service, ok := strings.CutPrefix(parent, "//")
	service, _, found := strings.Cut(service, "/organizations/")
	if !ok || !found || service == "" || !strings.Contains(service, ".") {
		t.Fatalf("organizationParent = %q, want //{service host}/organizations/{organization}", parent)
	}
}

// TestResourceProjectImportStateIDValidation covers the shape check in the
// importer, which runs before any API call and so needs no credentials.
//
// The "does not exist" branch is deliberately not covered here: it depends on a
// live GetProject, so it is verified by the acceptance suite instead.
func TestResourceProjectImportStateIDValidation(t *testing.T) {
	rejected := map[string]string{
		"a bare project name":   "my-project",
		"too many segments":     "projects/my-project/services/compute.cbws.cloud",
		"wrong first segment":   "project/my-project",
		"empty project id":      "projects/",
		"empty":                 "",
		"machine resource name": "projects/my-project/machines/web-01",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceProject().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose: a valid shape would go on to call Read and
			// dereference it, so reaching a panic would itself be the failure.
			_, err := resourceProjectImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", id, got)
			}
			if !strings.Contains(err.Error(), "projects/{project}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

// TestResourceProjectImportStateSetsProject pins the regression directly: a
// well-formed ID must put the project into the resource data before Read runs,
// because Read looks the project up by that attribute and not by the ID. When it
// was missing, Read asked for an empty name and the platform answered with a
// permission error that read like a grant problem.
func TestResourceProjectImportStateSetsProject(t *testing.T) {
	d := schema.TestResourceDataRaw(t, resourceProject().Schema, map[string]interface{}{})
	d.SetId("projects/my-project")

	// Read is unreachable without meta, so recover from its nil dereference and
	// assert on what the importer had already set by then.
	func() {
		defer func() { _ = recover() }()
		_, _ = resourceProjectImportState(context.Background(), d, nil)
	}()

	if got := d.Get("project").(string); got != "my-project" {
		t.Errorf("importer should set project from the ID, got %q", got)
	}
}

// TestResourceProjectDisplayNameIsUpdatable pins in the schema itself that
// display_name is updated in place. display_name was ForceNew for as long as UpdateProject was declared
// but unimplemented, which made correcting a label destroy the project and
// everything in it. Restoring ForceNew here, or dropping the update function,
// would bring that back with nothing else to notice it: a plan that replaces a
// project is a valid plan.
func TestResourceProjectDisplayNameIsUpdatable(t *testing.T) {
	r := resourceProject()

	if r.UpdateContext == nil {
		t.Fatal("cbws_project must register an update, or every display_name change forces replacement")
	}

	if r.Schema["display_name"].ForceNew {
		t.Error("display_name must not be ForceNew: the API can change it in place")
	}

	// The rest of a project is identity or assigned by the platform, so anything
	// else becoming updatable is a mistake in the other direction: the update
	// function only ever writes display_name and parent.
	for _, attr := range []string{"project", "organization"} {
		if !r.Schema[attr].ForceNew {
			t.Errorf("%s must stay ForceNew: the API cannot change it", attr)
		}
	}
}
