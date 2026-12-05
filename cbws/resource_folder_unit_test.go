package cbws

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// TestResourceFolderImportStateIDValidation covers the shape check in the
// importer, which runs before any API call and so needs no credentials.
func TestResourceFolderImportStateIDValidation(t *testing.T) {
	rejected := map[string]string{
		"a bare uuid":         "3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
		"wrong first segment": "folder/3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
		"empty id":            "folders/",
		"empty":               "",
		"a project name":      "projects/my-project",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceFolder().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose: a valid shape would go on to call Read and
			// dereference it, so reaching a panic would itself be the failure.
			_, err := resourceFolderImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
		})
	}
}

// TestResourceFolderMutableFields pins which attributes resourceFolderUpdate is allowed to write.
// display_name and parent both reach the server through an update call; name, organization and the
// id itself are either identity or assigned by the platform.
func TestResourceFolderMutableFields(t *testing.T) {
	r := resourceFolder()

	if r.UpdateContext == nil {
		t.Fatal("cbws_folder must register an update, or every change forces replacement")
	}

	for _, attr := range []string{"display_name", "parent"} {
		if r.Schema[attr].ForceNew {
			t.Errorf("%s must not be ForceNew: the API can change it in place", attr)
		}
	}
}

func TestValidateFolderDisplayName(t *testing.T) {
	valid := []string{"a", "Engineering", "Team 1", "under_score", "dash-ed", "1 start with digit"}
	invalid := []string{
		"",                 // empty
		" leading space",   // must start with a letter or digit
		"trailing space ",  // must end with a letter or digit
		"-leading-hyphen",  // must start with a letter or digit
		"trailing-hyphen-", // must end with a letter or digit
	}

	validate := validateFolderDisplayName()

	for _, name := range valid {
		t.Run("valid/"+name, func(t *testing.T) {
			if _, errs := validate(name, "display_name"); len(errs) != 0 {
				t.Errorf("validateFolderDisplayName(%q) = %v, want no errors", name, errs)
			}
		})
	}
	for _, name := range invalid {
		t.Run("invalid/"+name, func(t *testing.T) {
			if _, errs := validate(name, "display_name"); len(errs) == 0 {
				t.Errorf("validateFolderDisplayName(%q) = no errors, want a rejection", name)
			}
		})
	}

	long := ""
	for i := 0; i < FolderDisplayNameMaxLength+1; i++ {
		long += "a"
	}
	if _, errs := validate(long, "display_name"); len(errs) == 0 {
		t.Errorf("validateFolderDisplayName accepted a name longer than %d characters", FolderDisplayNameMaxLength)
	}
}

func TestValidateFolderParent(t *testing.T) {
	validate := validateFolderParent()

	valid := []string{
		"organizations/3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
		"folders/3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
	}
	invalid := []string{
		"",
		"3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
		"organizations/not-a-uuid",
		"projects/3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10",
		organizationParent("3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10"),
	}

	for _, value := range valid {
		t.Run("valid/"+value, func(t *testing.T) {
			if _, errs := validate(value, "parent"); len(errs) != 0 {
				t.Errorf("validateFolderParent(%q) = %v, want no errors", value, errs)
			}
		})
	}
	for _, value := range invalid {
		t.Run("invalid/"+value, func(t *testing.T) {
			if _, errs := validate(value, "parent"); len(errs) == 0 {
				t.Errorf("validateFolderParent(%q) = no errors, want a rejection", value)
			}
		})
	}
}
