package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// TestParsePrivateNetworkName pins the ID format the importer and Read parse
// back apart. The VPC segment matters more here than in the VPC case: Read
// matches list results on the full name precisely because the service's own
// List drops the VPC from the parent it was given, so a parser that ignored
// that segment would reintroduce the ambiguity the match exists to resolve.
func TestParsePrivateNetworkName(t *testing.T) {
	t.Parallel()

	accepted := map[string]struct{ project, vpcName, privateNetworkID string }{
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1": {"my-project", "default", "nl-ein-1"},
		"projects/tf-test-1/vpcs/prod/privateNetworks/db":           {"tf-test-1", "prod", "db"},
	}
	for name, want := range accepted {
		t.Run(name, func(t *testing.T) {
			project, vpcName, privateNetworkID, ok := parsePrivateNetworkName(name)
			if !ok {
				t.Fatalf("expected %q to parse", name)
			}
			if project != want.project || vpcName != want.vpcName || privateNetworkID != want.privateNetworkID {
				t.Errorf("got (%q, %q, %q), want (%q, %q, %q)",
					project, vpcName, privateNetworkID, want.project, want.vpcName, want.privateNetworkID)
			}
		})
	}

	rejected := map[string]string{
		"too few segments":       "projects/my-project/privateNetworks/nl-ein-1",
		"too many segments":      "projects/my-project/vpcs/default/privateNetworks/nl-ein-1/extra",
		"a vpc resource name":    "projects/my-project/vpcs/default",
		"wrong first segment":    "project/my-project/vpcs/default/privateNetworks/nl-ein-1",
		"wrong third segment":    "projects/my-project/vpc/default/privateNetworks/nl-ein-1",
		"lowercased collection":  "projects/my-project/vpcs/default/privatenetworks/nl-ein-1",
		"a bare name":            "nl-ein-1",
		"empty":                  "",
		"trailing slash":         "projects/my-project/vpcs/default/privateNetworks/",
		"full resource name":     "//vpc.cbws.cloud/projects/my-project/vpcs/default/privateNetworks/nl-ein-1",
		"machine resource name":  "projects/my-project/machines/web-01",
		"vpc and name swapped":   "projects/my-project/privateNetworks/nl-ein-1/vpcs/default",
		"missing project prefix": "my-project/vpcs/default/privateNetworks/nl-ein-1",
	}
	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, _, ok := parsePrivateNetworkName(id); ok {
				t.Errorf("expected %q to be rejected", id)
			}
		})
	}
}

// TestResourcePrivateNetworkImportStateIDValidation covers the shape check in
// the importer, which runs before any API call and so needs no credentials.
func TestResourcePrivateNetworkImportStateIDValidation(t *testing.T) {
	t.Parallel()

	rejected := []string{
		"projects/my-project/privateNetworks/nl-ein-1",
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1/extra",
		"projects/my-project/vpcs/default",
		"nl-ein-1",
		"",
	}

	for _, id := range rejected {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourcePrivateNetwork().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose, as in the VPC importer test.
			_, err := resourcePrivateNetworkImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if !strings.Contains(err.Error(), "projects/{project}/vpcs/{vpc}/privateNetworks/{private_network_id}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

// TestResourcePrivateNetworkReadRejectsMalformedID covers the same shape check
// on the Read path, which is reachable independently of the importer: a state
// file edited by hand, or a state written by an older provider version, goes
// through Read without passing the importer first.
func TestResourcePrivateNetworkReadRejectsMalformedID(t *testing.T) {
	t.Parallel()

	d := schema.TestResourceDataRaw(t, resourcePrivateNetwork().Schema, map[string]interface{}{})
	d.SetId("projects/my-project/vpcs/default")

	// nil meta again: the parse has to fail before the config is dereferenced.
	err := resourcePrivateNetworkRead(context.Background(), d, nil)
	if err == nil {
		t.Fatal("expected a malformed ID to be rejected")
	}
	if !strings.Contains(err.Error(), "privateNetworks") {
		t.Errorf("error should state the expected format, got: %v", err)
	}
}

// TestSuppressAdoptedZone is the regression test for the destructive half of
// making `zone` required.
//
// `zone` is Required because the service refuses a create without it, and
// ForceNew because the service treats it as immutable. On its own that
// combination destroys existing infrastructure on upgrade: a private network
// created before the attribute existed has no zone in state, so adding the
// now-mandatory argument reads as "" to "nl-ein-1" and plans a replacement,
// which tears down the L2VPN, route targets and VNI underneath it.
//
// Suppressing only the empty-to-set transition is what makes the upgrade safe
// while leaving a genuine zone change destructive, as it must be.
//
// Every case passes a *schema.ResourceData rather than nil, because the id on
// it is half the answer: see TestSuppressAdoptedZoneIgnoresCreate.
func TestSuppressAdoptedZone(t *testing.T) {
	t.Parallel()

	if !suppressAdoptedZone("zone", "", "nl-ein-1", existingPrivateNetworkData(t)) {
		t.Error("adopting a zone for a private network that never had one must not force replacement")
	}

	kept := []struct{ old, new string }{
		// A real move between zones. Still destructive, correctly.
		{"nl-ein-1", "nl-ein-2"},
		// Clearing it is not an adoption, and `zone` is Required so this cannot
		// come from a configuration; if it ever appears it is worth a diff.
		{"nl-ein-1", ""},
		{"", ""},
	}
	for _, c := range kept {
		t.Run(c.old+" to "+c.new, func(t *testing.T) {
			if suppressAdoptedZone("zone", c.old, c.new, existingPrivateNetworkData(t)) {
				t.Errorf("expected a diff between %q and %q", c.old, c.new)
			}
		})
	}
}

// TestSuppressAdoptedZoneIgnoresCreate is the regression test for what 1.0.0
// shipped: the suppressor could not tell an adoption from a create, because
// neither has a prior value, so it suppressed both.
//
// Suppressing a create is not cosmetic. The attribute never reaches the diff,
// Create reads the zero value out of the ResourceData and sends it, and the
// service answers InvalidArgument "zone not filled in". Every private network
// create through 1.0.0 failed that way, whatever the configuration said.
func TestSuppressAdoptedZoneIgnoresCreate(t *testing.T) {
	t.Parallel()

	// TestResourceDataRaw leaves the id empty, which is exactly the state a
	// resource being created is in.
	creating := schema.TestResourceDataRaw(t, resourcePrivateNetwork().Schema, map[string]interface{}{
		"private_network_id": "nl-ein-1",
		"zone":               "nl-ein-1",
	})
	if creating.Id() != "" {
		t.Fatalf("a resource being created must have no id, got %q", creating.Id())
	}

	if suppressAdoptedZone("zone", "", "nl-ein-1", creating) {
		t.Error("zone must reach the diff on create, or the provider sends an empty zone the service refuses")
	}

	// A nil ResourceData cannot be an existing resource either. Terraform always
	// passes one, so this only pins the branch against a caller that does not.
	if suppressAdoptedZone("zone", "", "nl-ein-1", nil) {
		t.Error("a nil ResourceData must not be read as an adoption")
	}
}

// existingPrivateNetworkData returns a ResourceData carrying an id, which is
// what makes it an already-created resource as far as the suppressor is
// concerned.
func existingPrivateNetworkData(t *testing.T) *schema.ResourceData {
	t.Helper()

	d := schema.TestResourceDataRaw(t, resourcePrivateNetwork().Schema, map[string]interface{}{
		"private_network_id": "nl-ein-1",
	})
	d.SetId("projects/my-project/vpcs/default/privateNetworks/nl-ein-1")

	return d
}

// TestPrivateNetworkZoneIsRequired pins the schema shape the test above depends
// on. If `zone` ever stops being ForceNew the suppressor becomes pointless, and
// if it stops being Required the provider starts sending empty zones the
// service rejects.
func TestPrivateNetworkZoneIsRequired(t *testing.T) {
	t.Parallel()

	zone, ok := resourcePrivateNetwork().Schema["zone"]
	if !ok {
		t.Fatal("resource has no zone attribute")
	}
	if !zone.Required {
		t.Error("zone must be Required: the vpc service refuses a create without one")
	}
	if !zone.ForceNew {
		t.Error("zone must be ForceNew: the service treats it as immutable")
	}
	if zone.DiffSuppressFunc == nil {
		t.Error("zone must keep its DiffSuppressFunc, or upgrading destroys existing private networks")
	}
}

// TestValidateZone covers the shape check. It is deliberately permissive about
// which zones exist, because that set lives in the platform's inventory and
// grows without this provider being rebuilt.
func TestValidateZone(t *testing.T) {
	t.Parallel()

	accepted := []string{"nl-ein-1", "nl-ein-2", "nl-ein-3", "de-fra-1", "a1"}
	for _, value := range accepted {
		t.Run(value, func(t *testing.T) {
			if _, errs := validateZone()(value, "zone"); len(errs) > 0 {
				t.Errorf("expected %q to be accepted, got: %v", value, errs)
			}
		})
	}

	rejected := []string{"", "NL-EIN-1", "nl_ein_1", "nl-ein-", "-nl-ein-1", "nl ein 1", "nl--ein-1"}
	for _, value := range rejected {
		t.Run(value, func(t *testing.T) {
			if _, errs := validateZone()(value, "zone"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", value)
			}
		})
	}
}

// TestPrivateNetworkVpcDefault pins the schema default, which is the only place
// the "default" VPC name is expressed to a practitioner: the provider protocol
// has no default field, so tfplugindocs cannot render it and the Description
// states it in prose. If this changes, that prose has to change with it.
func TestPrivateNetworkVpcDefault(t *testing.T) {
	t.Parallel()

	vpc, ok := resourcePrivateNetwork().Schema["vpc"]
	if !ok {
		t.Fatal("resource has no vpc attribute")
	}
	if vpc.Default != defaultVpcName {
		t.Errorf("vpc default is %v, want %q", vpc.Default, defaultVpcName)
	}
	if !strings.Contains(vpc.Description, "`"+defaultVpcName+"`") {
		t.Errorf("vpc description must state the default, got: %s", vpc.Description)
	}
}
