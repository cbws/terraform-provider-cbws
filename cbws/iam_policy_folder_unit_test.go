package cbws

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const testFolder = "folders/7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f"

func TestFolderIAMParentRoundTripsItsName(t *testing.T) {
	parent := folderIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"folder": testFolder,
	})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != testFolder {
		t.Fatalf("got %q, want %s", name, testFolder)
	}

	empty := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(empty, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := empty.Get("folder").(string); got != testFolder {
		t.Errorf("got folder %q, want %s", got, testFolder)
	}
}

func TestFolderIAMParentRejectsOtherNames(t *testing.T) {
	rejected := map[string]string{
		"a project":        "projects/example",
		"the IAM spelling": "//projects.cbws.xyz/" + testFolder,
		"a bare id":        "7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f",
		"no id":            "folders/",
		"a child":          testFolder + "/billingInfo",
		"empty":            "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			err := folderIAMParent().validateName(name)
			if err == nil {
				t.Fatalf("accepted %q", name)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

// The updater calls the folders service with the bare id, the form the SDK's
// folder calls take, while the mutex key and description name the folder.
func TestFolderPolicyUpdaterUsesTheBareID(t *testing.T) {
	updater := folderIAMParent().updater(&Config{}, testFolder).(folderPolicyUpdater)

	if updater.folder != "7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f" {
		t.Errorf("got folder %q, want the bare id", updater.folder)
	}
	if got := updater.MutexKey(); got != "iam-policy/"+testFolder {
		t.Errorf("got mutex key %q", got)
	}
}
