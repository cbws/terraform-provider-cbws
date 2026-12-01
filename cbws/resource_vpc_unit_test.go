package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// TestParseVpcName pins the ID format both the importer and Read parse back
// apart, and which the acceptance test asserts on independently.
func TestParseVpcName(t *testing.T) {
	t.Parallel()

	accepted := map[string]struct{ project, vpcID string }{
		"projects/my-project/vpcs/default":  {"my-project", "default"},
		"projects/tf-test-1234/vpcs/nl-ein": {"tf-test-1234", "nl-ein"},
	}
	for name, want := range accepted {
		t.Run(name, func(t *testing.T) {
			project, vpcID, ok := parseVpcName(name)
			if !ok {
				t.Fatalf("expected %q to parse", name)
			}
			if project != want.project || vpcID != want.vpcID {
				t.Errorf("got (%q, %q), want (%q, %q)", project, vpcID, want.project, want.vpcID)
			}
		})
	}

	rejected := map[string]string{
		"too few segments":         "projects/my-project/default",
		"too many segments":        "projects/my-project/vpcs/default/extra",
		"wrong first segment":      "project/my-project/vpcs/default",
		"wrong third segment":      "projects/my-project/vpc/default",
		"a bare vpc name":          "default",
		"empty":                    "",
		"a private network name":   "projects/my-project/vpcs/default/privateNetworks/nl-ein-1",
		"a machine resource name":  "projects/my-project/machines/web-01",
		"trailing slash":           "projects/my-project/vpcs/",
		"leading slash":            "/projects/my-project/vpcs/default",
		"full resource name":       "//vpc.cbws.cloud/projects/my-project/vpcs/default",
		"segments in wrong places": "vpcs/default/projects/my-project",
	}
	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, ok := parseVpcName(id); ok {
				t.Errorf("expected %q to be rejected", id)
			}
		})
	}
}

// TestResourceVpcImportStateIDValidation covers the shape check in the importer,
// which runs before any API call and so needs no credentials.
func TestResourceVpcImportStateIDValidation(t *testing.T) {
	t.Parallel()

	rejected := []string{
		"projects/my-project/default",
		"projects/my-project/vpcs/default/extra",
		"project/my-project/vpcs/default",
		"default",
		"",
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1",
	}

	for _, id := range rejected {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceVpc().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose: a valid shape would go on to call Read and
			// dereference it, so reaching a panic would itself be the failure.
			_, err := resourceVpcImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if !strings.Contains(err.Error(), "projects/{project}/vpcs/{vpc_id}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

// TestValidateVpcName pins the validator to the vpc service's own regex rather
// than to the RFC 1035 pattern the rest of the provider uses. Uppercase and a
// leading digit have to pass, because the service accepts them; a trailing
// hyphen and an empty string have to fail, because it does not.
func TestValidateVpcName(t *testing.T) {
	t.Parallel()

	validate := validateVpcName()

	accepted := []string{"default", "nl-ein-1", "a", "0", "Prod", "vpc2", "a-b-c", "UPPER"}
	for _, name := range accepted {
		t.Run("accepted/"+name, func(t *testing.T) {
			if _, errs := validate(name, "vpc_id"); len(errs) != 0 {
				t.Errorf("expected %q to be accepted, got %v", name, errs)
			}
		})
	}

	rejected := map[string]string{
		"empty":            "",
		"trailing hyphen":  "nl-ein-",
		"only a hyphen":    "-",
		"underscore":       "nl_ein",
		"dot":              "nl.ein",
		"slash":            "vpcs/default",
		"space":            "nl ein",
		"leading newline":  "\nnl-ein",
		"trailing newline": "nl-ein\n",
	}
	for label, name := range rejected {
		t.Run("rejected/"+label, func(t *testing.T) {
			if _, errs := validate(name, "vpc_id"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}
