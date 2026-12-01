package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// TestParseSubnetName pins the ID format the importer and Read parse back
// apart. A subnet name is the longest of the three vpc resource names at eight
// segments, so the count check does most of the work; the per-segment checks
// catch a name that is the right length but the wrong shape, such as a private
// network name with two extra segments glued on.
func TestParseSubnetName(t *testing.T) {
	t.Parallel()

	accepted := map[string]struct{ project, vpcName, privateNetwork, subnetID string }{
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/web": {
			"my-project", "default", "nl-ein-1", "web",
		},
		"projects/tf-test-1/vpcs/prod/privateNetworks/db/subnets/tf-test-sn-1": {
			"tf-test-1", "prod", "db", "tf-test-sn-1",
		},
	}
	for name, want := range accepted {
		t.Run(name, func(t *testing.T) {
			project, vpcName, privateNetwork, subnetID, ok := parseSubnetName(name)
			if !ok {
				t.Fatalf("expected %q to parse", name)
			}
			if project != want.project || vpcName != want.vpcName ||
				privateNetwork != want.privateNetwork || subnetID != want.subnetID {
				t.Errorf("got (%q, %q, %q, %q), want (%q, %q, %q, %q)",
					project, vpcName, privateNetwork, subnetID,
					want.project, want.vpcName, want.privateNetwork, want.subnetID)
			}
		})
	}

	rejected := map[string]string{
		"a private network resource name": "projects/my-project/vpcs/default/privateNetworks/nl-ein-1",
		"too many segments":               "projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/web/extra",
		"too few segments":                "projects/my-project/privateNetworks/nl-ein-1/subnets/web",
		"wrong first segment":             "project/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/web",
		"wrong third segment":             "projects/my-project/vpc/default/privateNetworks/nl-ein-1/subnets/web",
		"lowercased private networks":     "projects/my-project/vpcs/default/privatenetworks/nl-ein-1/subnets/web",
		"singular subnet collection":      "projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnet/web",
		"a bare name":                     "web",
		"empty":                           "",
		"trailing slash":                  "projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/",
		"empty private network":           "projects/my-project/vpcs/default/privateNetworks//subnets/web",
		"full resource name":              "//vpc.cbws.cloud/projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/web",
		"collections swapped":             "projects/my-project/vpcs/default/subnets/web/privateNetworks/nl-ein-1",
	}
	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, _, _, ok := parseSubnetName(id); ok {
				t.Errorf("expected %q to be rejected", id)
			}
		})
	}
}

// TestResourceSubnetImportStateIDValidation covers the shape check in the
// importer, which runs before any API call and so needs no credentials.
func TestResourceSubnetImportStateIDValidation(t *testing.T) {
	t.Parallel()

	rejected := []string{
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1",
		"projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/web/extra",
		"projects/my-project/vpcs/default",
		"web",
		"",
	}

	for _, id := range rejected {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceSubnet().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose, as in the private network importer test.
			_, err := resourceSubnetImportState(context.Background(), d, nil)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if !strings.Contains(err.Error(), "subnets/{subnet_id}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

// TestResourceSubnetReadRejectsMalformedID covers the same shape check on the
// Read path, reachable independently of the importer through a hand-edited
// state file or one written by an older provider version.
func TestResourceSubnetReadRejectsMalformedID(t *testing.T) {
	t.Parallel()

	d := schema.TestResourceDataRaw(t, resourceSubnet().Schema, map[string]interface{}{})
	d.SetId("projects/my-project/vpcs/default/privateNetworks/nl-ein-1")

	// nil meta again: the parse has to fail before the config is dereferenced.
	err := resourceSubnetRead(context.Background(), d, nil)
	if err == nil {
		t.Fatal("expected a malformed ID to be rejected")
	}
	if !strings.Contains(err.Error(), "subnets") {
		t.Errorf("error should state the expected format, got: %v", err)
	}
}

// TestSubnetGatewayIsNotSettable pins the one thing about this resource a
// practitioner is most likely to try anyway. The service derives the gateway
// from the prefix and ignores any value sent with the request, so accepting one
// here would be a lie that only surfaced when the address reached a switch.
func TestSubnetGatewayIsNotSettable(t *testing.T) {
	t.Parallel()

	gateway, ok := resourceSubnet().Schema["gateway"]
	if !ok {
		t.Fatal("resource has no gateway attribute")
	}
	if !gateway.Computed {
		t.Error("gateway must be Computed")
	}
	if gateway.Optional || gateway.Required {
		t.Error("gateway must not be settable: the service derives it from the prefix")
	}
}

// TestSuppressEquivalentCIDR covers the reason the suppressor exists: the
// service masks what it is given, so a host address in the configuration comes
// back as its network and would otherwise read as drift on every plan. Because
// prefix is ForceNew, that drift would propose destroying the subnet rather
// than merely updating it.
func TestSuppressEquivalentCIDR(t *testing.T) {
	t.Parallel()

	suppressed := []struct{ old, new string }{
		{"10.0.0.0/24", "10.0.0.37/24"},
		{"10.0.0.0/24", "10.0.0.0/24"},
		{"2001:db8::/64", "2001:db8::dead:beef/64"},
	}
	for _, c := range suppressed {
		t.Run(c.old+" vs "+c.new, func(t *testing.T) {
			if !suppressEquivalentCIDR("prefix", c.old, c.new, nil) {
				t.Errorf("expected %q and %q to be treated as the same network", c.old, c.new)
			}
		})
	}

	kept := []struct{ old, new string }{
		{"10.0.0.0/24", "10.0.1.0/24"},
		{"10.0.0.0/24", "10.0.0.0/25"},
		{"10.0.0.0/24", "2001:db8::/64"},
		// An unparseable value is a real difference rather than something to
		// hide: validateCIDR rejects it, and the practitioner should see that.
		{"10.0.0.0/24", "not-a-cidr"},
		{"not-a-cidr", "10.0.0.0/24"},
	}
	for _, c := range kept {
		t.Run(c.old+" vs "+c.new, func(t *testing.T) {
			if suppressEquivalentCIDR("prefix", c.old, c.new, nil) {
				t.Errorf("expected %q and %q to be treated as different", c.old, c.new)
			}
		})
	}
}

// TestValidateCIDR covers the plan-time check, which mirrors the service's own
// and must not be stricter than it.
func TestValidateCIDR(t *testing.T) {
	t.Parallel()

	accepted := []string{
		"10.0.0.0/24",
		"172.16.147.0/24",
		"2001:db8::/64",
		// Masked server-side, so legal to write even though it names a host.
		"10.0.0.37/24",
		// A point-to-point link has room for a gateway at .1.
		"10.0.0.0/31",
		"2001:db8::/127",
	}
	for _, value := range accepted {
		t.Run(value, func(t *testing.T) {
			if _, errs := validateCIDR()(value, "prefix"); len(errs) > 0 {
				t.Errorf("expected %q to be accepted, got: %v", value, errs)
			}
		})
	}

	rejected := []string{
		"",
		"10.0.0.0",
		"not-a-cidr",
		"10.0.0.0/33",
		"10.0.0.0/-1",
		// One host and nowhere for a router to sit; the service refuses these.
		"10.0.0.1/32",
		"2001:db8::1/128",
	}
	for _, value := range rejected {
		t.Run(value, func(t *testing.T) {
			if _, errs := validateCIDR()(value, "prefix"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", value)
			}
		})
	}
}
