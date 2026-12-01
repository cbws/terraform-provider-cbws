package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParseServiceAccountPolicyName(t *testing.T) {
	project, email, err := parseServiceAccountPolicyName("projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz")
	if err != nil {
		t.Fatalf("parseServiceAccountPolicyName: %v", err)
	}
	if project != "my-project" {
		t.Errorf("got project %q, want my-project", project)
	}
	if email != "deployer@my-project.iam-sa.cbws.xyz" {
		t.Errorf("got email %q, want it back whole", email)
	}
}

func TestParseServiceAccountPolicyNameRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"a bare email":       "deployer@my-project.iam-sa.cbws.xyz",
		"a member string":    "serviceAccount:deployer@my-project.iam-sa.cbws.xyz",
		"a project name":     "projects/my-project",
		"wrong collection":   "projects/my-project/serviceaccounts/deployer@my-project.iam-sa.cbws.xyz",
		"no email":           "projects/my-project/serviceAccounts/",
		"no project":         "projects//serviceAccounts/deployer@my-project.iam-sa.cbws.xyz",
		"a machine resource": "projects/my-project/machines/web-01",
		"empty":              "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			_, _, err := parseServiceAccountPolicyName(name)
			if err == nil {
				t.Fatalf("expected %q to be rejected", name)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", name, got)
			}
		})
	}
}

// The parent has to round-trip its own name, or an import would write something
// Read cannot use.
func TestServiceAccountIAMParentRoundTripsItsName(t *testing.T) {
	parent := serviceAccountIAMParent()
	resource := iamBindingResource(parent)

	name := "projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz"

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"service_account_id": name})

	got, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if got != name {
		t.Errorf("got %q, want the name unchanged", got)
	}

	blank := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(blank, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := blank.Get("service_account_id").(string); got != name {
		t.Errorf("got %q, want the name recovered", got)
	}
}

// A bare email is what someone reaches for first, so it has to fail at plan
// time with a message naming the shape, not at apply with a server error.
func TestServiceAccountIDIsValidatedAtPlanTime(t *testing.T) {
	resource := iamMemberResource(serviceAccountIAMParent())

	validate := resource.Schema["service_account_id"].ValidateFunc
	if validate == nil {
		t.Fatal("service_account_id should be validated")
	}

	if _, errs := validate("deployer@my-project.iam-sa.cbws.xyz", "service_account_id"); len(errs) == 0 {
		t.Error("expected a bare email to be rejected")
	}
	if _, errs := validate("projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz", "service_account_id"); len(errs) != 0 {
		t.Errorf("expected a resource name to be accepted, got %v", errs)
	}
}

// The account-as-resource and the account-as-identity are the two things a
// reader will confuse, so every one of the three resources has to say which it
// means.
func TestServiceAccountIAMResourcesDistinguishResourceFromIdentity(t *testing.T) {
	parent := serviceAccountIAMParent()

	attribute := iamBindingResource(parent).Schema["service_account_id"].Description
	for _, want := range []string{"as a resource", "serviceAccount:"} {
		if !strings.Contains(attribute, want) {
			t.Errorf("the service_account_id description does not mention %q:\n%s", want, attribute)
		}
	}

	policy := resourceServiceAccountIAMPolicy()
	for _, want := range []string{"impersonating it", "says nothing about what the account can do"} {
		if !strings.Contains(policy.Description, want) {
			t.Errorf("the policy description does not mention %q:\n%s", want, policy.Description)
		}
	}
}

// Every tier aimed at one account's policy has to take the same lock, and two
// accounts must not share one.
func TestServiceAccountPolicyMutexKeys(t *testing.T) {
	parent := serviceAccountIAMParent()

	first := parent.updater(&Config{}, "projects/p/serviceAccounts/a@p.iam-sa.cbws.xyz").MutexKey()
	same := newServiceAccountPolicyUpdater(&Config{}, "projects/p/serviceAccounts/a@p.iam-sa.cbws.xyz").MutexKey()
	other := parent.updater(&Config{}, "projects/p/serviceAccounts/b@p.iam-sa.cbws.xyz").MutexKey()

	if first != same {
		t.Errorf("got %q and %q, want one key per policy", first, same)
	}
	if first == other {
		t.Errorf("two accounts share the key %q", first)
	}

	// And it must not collide with the project that contains them, whose
	// policy is a different policy entirely.
	if project := newProjectPolicyUpdater(&Config{}, "p").MutexKey(); project == first {
		t.Errorf("an account and its project share the key %q", project)
	}
}

// The three tiers are generated, so the thing worth checking is that the parent
// was wired into all of them rather than each one's CRUD.
func TestServiceAccountIAMResourcesAreAllRegistered(t *testing.T) {
	resources, err := ResourceMapWithErrors()
	if err != nil {
		t.Fatalf("ResourceMapWithErrors: %v", err)
	}

	for _, name := range []string{
		"cbws_service_account_iam_policy",
		"cbws_service_account_iam_binding",
		"cbws_service_account_iam_member",
	} {
		resource, ok := resources[name]
		if !ok {
			t.Errorf("%s is not registered", name)

			continue
		}
		if resource.Schema["service_account_id"] == nil {
			t.Errorf("%s does not identify its service account", name)
		}
	}
}
