package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The parent has to round-trip its own name, or an import would write something
// Read cannot use. The attribute is the API hostname and the name is one
// `services/` prefix away, so this is where a resource that stored the wrong
// one of the two would show up.
func TestServiceIAMParentRoundTripsItsName(t *testing.T) {
	parent := serviceIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"service": "widgets.example.com"})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "services/widgets.example.com" {
		t.Fatalf("got %q, want services/widgets.example.com", name)
	}

	empty := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(empty, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := empty.Get("service").(string); got != "widgets.example.com" {
		t.Errorf("got service %q, want the hostname back", got)
	}
}

func TestServiceIAMParentRejectsOtherNames(t *testing.T) {
	parent := serviceIAMParent()

	rejected := map[string]string{
		"a bare hostname":   "widgets.example.com",
		"a consumer's view": "projects/my-project/services/widgets.example.com",
		"a project":         "projects/my-project",
		"empty":             "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			err := parent.validateName(name)
			if err == nil {
				t.Fatalf("expected %q to be rejected", name)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

// Two resources aimed at one service's policy have to serialise against each
// other, which means keying the mutex on the policy rather than on the route to
// it. The same key shape as the other updaters, so a future updater reaching
// this policy by a different RPC still collides with these.
func TestServicePolicyUpdaterKeysOnTheResource(t *testing.T) {
	updater := newServicePolicyUpdater(&Config{}, "services/widgets.example.com")

	if got, want := updater.MutexKey(), "iam-policy/services/widgets.example.com"; got != want {
		t.Errorf("got mutex key %q, want %q", got, want)
	}
}

// Every resource that can write a service policy has to document the allUsers
// gate, because Service Management checks for a member naming everyone in
// SetPolicy before it forwards anything, whichever of a service's two policies
// was named. It is a PermissionDenied from the API rather than a provider-side
// validation, so a configuration that trips it plans clean and fails at apply.
// Making a service public writes allUsers into the *definition* policy, so the
// definition family needs it as much as the global one.
func TestEveryServicePolicyResourceDocumentsTheAllUsersGate(t *testing.T) {
	resources := ResourceMap()

	for _, name := range []string{
		"cbws_service_management_service_iam_policy",
		"cbws_service_management_service_iam_binding",
		"cbws_service_management_service_iam_member",
		"cbws_service_management_service_global_iam_policy",
		"cbws_service_management_service_global_iam_binding",
		"cbws_service_management_service_global_iam_member",
	} {
		resource, ok := resources[name]
		if !ok {
			t.Fatalf("%s is not registered", name)
		}

		for _, want := range []string{"allUsers", "Service/exposePublicly"} {
			if !strings.Contains(resource.Description, want) {
				t.Errorf("%s does not mention %q, so a configuration that trips the gate fails at apply with nothing here to explain it", name, want)
			}
		}
	}
}

// The generated descriptions cross-reference the sibling tiers by Terraform
// type name, which is built from typeName rather than from the prose kind. A
// parent that leaves it unset points users at a resource type that does not
// exist.
func TestIAMParentsCarryTheirTypeName(t *testing.T) {
	parents := map[string]iamParent{
		"cbws_project":                           projectIAMParent(),
		"cbws_service_account":                   serviceAccountIAMParent(),
		"cbws_service_management_service":        serviceIAMParent(),
		"cbws_service_management_service_global": serviceGlobalIAMParent(),
	}

	resources := ResourceMap()

	for prefix, parent := range parents {
		if parent.typeName == "" {
			t.Errorf("%s has no typeName, so its generated descriptions name a type that does not exist", prefix)

			continue
		}
		if got := "cbws_" + parent.typeName; got != prefix {
			t.Errorf("got type prefix %q, want %q", got, prefix)
		}
		for _, tier := range []string{"_iam_policy", "_iam_binding", "_iam_member"} {
			if _, ok := resources[prefix+tier]; !ok {
				t.Errorf("%s is not registered, so the description cross-references nothing", prefix+tier)
			}
		}
	}
}
