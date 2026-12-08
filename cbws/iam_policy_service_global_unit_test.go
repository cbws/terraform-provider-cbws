package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestServiceGlobalIAMParentRoundTripsItsName(t *testing.T) {
	parent := serviceGlobalIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"service": "widgets.example.com"})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "services/widgets.example.com/globalPolicy" {
		t.Fatalf("got %q, want services/widgets.example.com/globalPolicy", name)
	}

	empty := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(empty, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := empty.Get("service").(string); got != "widgets.example.com" {
		t.Errorf("got service %q, want the hostname back", got)
	}
}

// The two families differ by one suffix, so the interesting property is that
// neither accepts the other's name. A global resource that took a definition
// name would write the wrong policy, and the write would succeed.
func TestServiceIAMParentsDoNotAcceptEachOthersNames(t *testing.T) {
	definition := "services/widgets.example.com"
	global := definition + "/globalPolicy"

	if err := serviceIAMParent().validateName(global); err == nil {
		t.Error("the definition parent accepted a global policy name, so a definition-policy resource could be pointed at the global policy")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}

	if err := serviceGlobalIAMParent().validateName(definition); err == nil {
		t.Error("the global parent accepted a definition name, so a global-policy resource could be pointed at the definition policy")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}
}

func TestServiceGlobalIAMParentRejectsOtherNames(t *testing.T) {
	parent := serviceGlobalIAMParent()

	rejected := map[string]string{
		"a bare hostname":     "widgets.example.com",
		"the IAM spelling":    "//widgets.example.com/global",
		"a truncated suffix":  "services/widgets.example.com/global",
		"the wrong case":      "services/widgets.example.com/globalpolicy",
		"no service":          "services//globalPolicy",
		"just the collection": "globalPolicy",
		"empty":               "",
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

// The two policies must not share a mutex key. They are different policies, and
// a shared key would serialise writes that have no reason to wait for each
// other; more importantly, an equal key would mean the two updaters disagree
// about which policy they are holding.
func TestServiceGlobalPolicyUpdaterKeysOnItsOwnResource(t *testing.T) {
	global := newServiceGlobalPolicyUpdater(&Config{}, "services/widgets.example.com/globalPolicy")
	definition := newServicePolicyUpdater(&Config{}, "services/widgets.example.com")

	if got, want := global.MutexKey(), "iam-policy/services/widgets.example.com/globalPolicy"; got != want {
		t.Errorf("got mutex key %q, want %q", got, want)
	}
	if global.MutexKey() == definition.MutexKey() {
		t.Error("the global and definition policies share a mutex key, so the two updaters cannot tell their policies apart")
	}

	// The error text a failed cycle prints. "service
	// \"services/x/globalPolicy\"" would name a service that does not exist.
	if got := global.DescribeResource(); !strings.Contains(got, "global policy") {
		t.Errorf("got %q, want it to say which of the two policies failed", got)
	}
}

// Both halves of the note are things that bite silently, so the generated
// descriptions have to carry them: the reach, which the shared template words
// identically for a project, and the allUsers gate, which is an API-side
// permission check with no plan-time signal.
func TestServiceGlobalIAMTiersWarnAboutReachAndAllUsers(t *testing.T) {
	resources := ResourceMap()

	for _, name := range []string{
		"cbws_service_management_service_global_iam_policy",
		"cbws_service_management_service_global_iam_binding",
		"cbws_service_management_service_global_iam_member",
	} {
		resource, ok := resources[name]
		if !ok {
			t.Fatalf("%s is not registered", name)
		}

		for _, want := range []string{"every consumer's project", "allUsers"} {
			if !strings.Contains(resource.Description, want) {
				t.Errorf("%s description does not mention %q, and a reader has no other way to learn it", name, want)
			}
		}
	}

	// The definition family must not have grown the warning: it would be
	// wrong there, and its absence is what keeps the two readable apart.
	definition := resources["cbws_service_management_service_iam_binding"]
	if strings.Contains(definition.Description, "every consumer's project") {
		t.Error("the definition policy description claims the global policy's reach")
	}
}
