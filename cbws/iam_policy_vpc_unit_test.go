package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestVpcIAMParentRoundTripsItsName(t *testing.T) {
	parent := vpcIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"project": "example",
		"vpc_id":  "shared",
	})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/example/vpcs/shared" {
		t.Fatalf("got %q, want projects/example/vpcs/shared", name)
	}

	empty := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(empty, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := empty.Get("project").(string); got != "example" {
		t.Errorf("got project %q, want example", got)
	}
	if got := empty.Get("vpc_id").(string); got != "shared" {
		t.Errorf("got vpc_id %q, want shared", got)
	}
}

func TestPrivateNetworkIAMParentRoundTripsItsName(t *testing.T) {
	parent := privateNetworkIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
		"project":            "example",
		"vpc":                "shared",
		"private_network_id": "internet",
	})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/example/vpcs/shared/privateNetworks/internet" {
		t.Fatalf("got %q, want projects/example/vpcs/shared/privateNetworks/internet", name)
	}

	empty := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(empty, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := empty.Get("project").(string); got != "example" {
		t.Errorf("got project %q, want example", got)
	}
	if got := empty.Get("vpc").(string); got != "shared" {
		t.Errorf("got vpc %q, want shared", got)
	}
	if got := empty.Get("private_network_id").(string); got != "internet" {
		t.Errorf("got private_network_id %q, want internet", got)
	}
}

// Both parents take the project from the provider when the resource does not
// state one, the way every other vpc resource does. Without it a configuration
// that sets `project` on the provider alone would build a name with an empty
// project, which the service rejects rather than resolves.
func TestVpcIAMParentsFallBackToTheProviderProject(t *testing.T) {
	config := &Config{Project: "from-provider"}

	vpcData := schema.TestResourceDataRaw(t, iamBindingResource(vpcIAMParent()).Schema,
		map[string]interface{}{"vpc_id": "shared"})
	name, err := vpcIAMParent().name(vpcData, config)
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/from-provider/vpcs/shared" {
		t.Errorf("got %q, want projects/from-provider/vpcs/shared", name)
	}

	networkData := schema.TestResourceDataRaw(t, iamBindingResource(privateNetworkIAMParent()).Schema,
		map[string]interface{}{"vpc": "shared", "private_network_id": "internet"})
	name, err = privateNetworkIAMParent().name(networkData, config)
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/from-provider/vpcs/shared/privateNetworks/internet" {
		t.Errorf("got %q, want projects/from-provider/vpcs/shared/privateNetworks/internet", name)
	}
}

// The two families differ by two segments on one string, so the property worth
// asserting is that neither accepts the other's name. A binding meant for one
// segment that lands on the VPC grants it on every segment in the VPC, and the
// write succeeds, so nothing downstream would report it.
func TestVpcIAMParentsDoNotAcceptEachOthersNames(t *testing.T) {
	vpcName := "projects/example/vpcs/shared"
	networkName := vpcName + "/privateNetworks/internet"

	if err := vpcIAMParent().validateName(networkName); err == nil {
		t.Error("the VPC parent accepted a private network name, so a VPC-policy resource could be pointed at one segment")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}

	if err := privateNetworkIAMParent().validateName(vpcName); err == nil {
		t.Error("the private network parent accepted a VPC name, so a segment-policy resource could be pointed at the whole VPC")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}
}

// A subnet and a port carry no policy, and this is what keeps the provider from
// offering to write one: neither parent can be pointed at their names, so an
// import naming one is refused before any call is made.
func TestVpcIAMParentsRejectOtherNames(t *testing.T) {
	rejected := map[string]string{
		"a subnet":              "projects/example/vpcs/shared/privateNetworks/internet/subnets/v4",
		"a port":                "projects/example/vpcs/shared/privateNetworks/internet/ports/one",
		"the IAM spelling":      "//vpc.cbws.cloud/projects/example/vpcs/shared",
		"a project":             "projects/example",
		"no project":            "projects//vpcs/shared",
		"just the collections":  "vpcs/shared",
		"a trailing slash":      "projects/example/vpcs/",
		"the wrong collection":  "projects/example/networks/shared",
		"the wrong case":        "projects/example/vpcs/shared/privatenetworks/internet",
		"an empty private name": "projects/example/vpcs/shared/privateNetworks/",
		"empty":                 "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			for _, parent := range []iamParent{vpcIAMParent(), privateNetworkIAMParent()} {
				err := parent.validateName(name)
				if err == nil {
					t.Fatalf("the %s parent accepted %q", parent.kind, name)
				}
				if got := status.Code(err); got != codes.InvalidArgument {
					t.Errorf("got %s, want InvalidArgument", got)
				}
			}
		})
	}
}

// The two policies must not share a mutex key. They are different policies, and
// an equal key would mean the two updaters disagree about which one they hold.
func TestVpcPolicyUpdatersKeyOnTheirOwnResource(t *testing.T) {
	vpcUpdater := newVpcPolicyUpdater(&Config{}, "projects/example/vpcs/shared")
	networkUpdater := newPrivateNetworkPolicyUpdater(&Config{}, "projects/example/vpcs/shared/privateNetworks/internet")

	if got, want := vpcUpdater.MutexKey(), "iam-policy/projects/example/vpcs/shared"; got != want {
		t.Errorf("got mutex key %q, want %q", got, want)
	}
	if vpcUpdater.MutexKey() == networkUpdater.MutexKey() {
		t.Error("the VPC and private network policies share a mutex key, so the two updaters cannot tell their policies apart")
	}

	// The error text a failed cycle prints. A name alone does not say which of
	// the two kinds failed, which is the one thing a reader needs here.
	if got := networkUpdater.DescribeResource(); !strings.Contains(got, "private network") {
		t.Errorf("got %q, want it to say which resource's policy failed", got)
	}
	if got := vpcUpdater.DescribeResource(); !strings.Contains(got, "VPC") {
		t.Errorf("got %q, want it to say which resource's policy failed", got)
	}
}

// Reach is the difference between the two families and the shared tier wording
// words it identically for both, so the generated descriptions have to carry
// it. A reader who takes them for siblings grants on a whole VPC what was meant
// for one segment.
func TestVpcIAMTiersStateTheirReach(t *testing.T) {
	resources, err := ResourceMapWithErrors()
	if err != nil {
		t.Fatalf("ResourceMapWithErrors: %v", err)
	}

	for _, name := range []string{
		"cbws_vpc_vpc_iam_policy",
		"cbws_vpc_vpc_iam_binding",
		"cbws_vpc_vpc_iam_member",
	} {
		resource, ok := resources[name]
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		if !strings.Contains(resource.Description, "every private network in it") {
			t.Errorf("%s does not say that a binding on a VPC reaches every network in it", name)
		}
	}

	for _, name := range []string{
		"cbws_vpc_private_network_iam_policy",
		"cbws_vpc_private_network_iam_binding",
		"cbws_vpc_private_network_iam_member",
	} {
		resource, ok := resources[name]
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		if !strings.Contains(resource.Description, "one segment") {
			t.Errorf("%s does not say that it reaches one segment rather than the VPC", name)
		}
		if strings.Contains(resource.Description, "every private network in it") {
			t.Errorf("%s claims the VPC policy's reach", name)
		}
	}
}
