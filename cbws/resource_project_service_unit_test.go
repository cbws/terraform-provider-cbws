package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestResourceProjectServiceImportStateIDValidation covers the shape check in the
// importer, which runs before any API call and so needs no credentials.
//
// The "not enabled" branch is deliberately not covered here: it depends on a live
// ListServices, so it is verified by the acceptance suite instead.
func TestResourceProjectServiceImportStateIDValidation(t *testing.T) {
	rejected := map[string]string{
		"too few segments":      "projects/my-project/compute.cbws.cloud",
		"too many segments":     "projects/my-project/services/compute.cbws.cloud/extra",
		"wrong first segment":   "project/my-project/services/compute.cbws.cloud",
		"wrong third segment":   "projects/my-project/service/compute.cbws.cloud",
		"a bare service name":   "compute.cbws.cloud",
		"empty":                 "",
		"machine resource name": "projects/my-project/machines/web-01",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceProjectService().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose: a valid shape would go on to call Read and
			// dereference it, so reaching a panic would itself be the failure.
			_, err := resourceProjectServiceImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", id, got)
			}
			if !strings.Contains(err.Error(), "projects/{project}/services/{service}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

// TestProjectServiceName pins the ID format, which the importer parses back apart
// and which the acceptance test asserts on independently.
func TestProjectServiceName(t *testing.T) {
	got := projectServiceName("my-project", "compute.cbws.cloud")
	want := "projects/my-project/services/compute.cbws.cloud"

	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
