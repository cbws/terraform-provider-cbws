package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The delimiter is the whole reason these IDs are not AIP resource names, so
// the cases that would break a slash-delimited or colon-delimited one are the
// cases worth pinning: a role that contains slashes, and a member that contains
// both a colon and an at sign.
func TestIAMTierIDsRoundTrip(t *testing.T) {
	t.Run("binding", func(t *testing.T) {
		id := iamBindingID("projects/my-project", "services/compute.cbws.cloud/roles/admin", nil)

		parentName, role, digest, err := parseIAMBindingID(id)
		if err != nil {
			t.Fatalf("parseIAMBindingID(%q): %v", id, err)
		}
		if parentName != "projects/my-project" || role != "services/compute.cbws.cloud/roles/admin" || digest != "" {
			t.Errorf("got (%q, %q, %q), want the parts back unchanged and no digest", parentName, role, digest)
		}
	})

	t.Run("member", func(t *testing.T) {
		id := iamMemberID("projects/my-project", "roles/owner", nil, "serviceAccount:service-test@compute.agent.cbws.cloud")

		parentName, role, digest, member, err := parseIAMMemberID(id)
		if err != nil {
			t.Fatalf("parseIAMMemberID(%q): %v", id, err)
		}
		if parentName != "projects/my-project" || role != "roles/owner" || digest != "" {
			t.Errorf("got (%q, %q, %q), want the parent and role back unchanged and no digest", parentName, role, digest)
		}
		if member != "serviceAccount:service-test@compute.agent.cbws.cloud" {
			t.Errorf("got member %q, want it back unchanged", member)
		}
	})
}

func TestParseIAMBindingIDRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"no role":                  "projects/my-project",
		"a member as well":         "projects/my-project roles/owner user:someone@example.com",
		"slash delimited":          "projects/my-project/roles/owner",
		"empty parent":             " roles/owner",
		"empty role":               "projects/my-project ",
		"empty":                    "",
		"project policy resource ": "projects/my-project",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			_, _, _, err := parseIAMBindingID(id)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", id, got)
			}
			if !strings.Contains(err.Error(), "{parent} {role}") {
				t.Errorf("error should state the expected format, got: %v", err)
			}
		})
	}
}

func TestParseIAMMemberIDRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"no member":        "projects/my-project roles/owner",
		"no role":          "projects/my-project",
		"an extra field":   "projects/my-project roles/owner user:someone@example.com extra",
		"empty member":     "projects/my-project roles/owner ",
		"empty":            "",
		"slash delimited":  "projects/my-project/roles/owner/user:someone@example.com",
		"comma delimited ": "projects/my-project,roles/owner,user:someone@example.com",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			_, _, _, _, err := parseIAMMemberID(id)
			if err == nil {
				t.Fatalf("expected %q to be rejected", id)
			}
			if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", id, got)
			}
		})
	}
}

// A condition is folded into the role token as a digest rather than carried in
// full, since a CEL expression can contain a space and can be arbitrarily
// long. The round trip recovers the role and the digest, not the condition
// itself; recovering the condition is Read's job, matching the digest against
// the policy.
func TestIAMBindingIDRoundTripsAConditionAsADigest(t *testing.T) {
	condition := cond("resource.name == \"x\"")
	id := iamBindingID("projects/my-project", "roles/owner", condition)

	parentName, role, digest, err := parseIAMBindingID(id)
	if err != nil {
		t.Fatalf("parseIAMBindingID(%q): %v", id, err)
	}
	if parentName != "projects/my-project" || role != "roles/owner" {
		t.Errorf("got (%q, %q), want the parent and bare role back", parentName, role)
	}
	if digest == "" || digest != conditionDigest(condition) {
		t.Errorf("got digest %q, want %q", digest, conditionDigest(condition))
	}

	// An unconditional binding's ID is unchanged: no trailing "()" and no
	// digest to parse back.
	plain := iamBindingID("projects/my-project", "roles/owner", nil)
	if plain != "projects/my-project roles/owner" {
		t.Errorf("got %q, want the unconditional ID unchanged", plain)
	}
}

// Every parent-identifying attribute has to be ForceNew in both tiers: a grant
// on a different parent is a different grant, and an in-place update would
// leave the old one behind.
func TestIAMTiersForceNewOnIdentity(t *testing.T) {
	parent := projectIAMParent()

	binding := iamBindingResource(parent)
	for _, name := range []string{"project", "role", "condition"} {
		if !binding.Schema[name].ForceNew {
			t.Errorf("binding %q should be ForceNew", name)
		}
	}
	// The two that make up what the binding says rather than which binding it
	// is, and so are updated in place.
	for _, name := range []string{"description", "members"} {
		if binding.Schema[name].ForceNew {
			t.Errorf("binding %q should not be ForceNew", name)
		}
	}

	member := iamMemberResource(parent)
	for _, name := range []string{"project", "role", "member", "condition"} {
		if !member.Schema[name].ForceNew {
			t.Errorf("member %q should be ForceNew", name)
		}
	}

	// A member resource has nothing that can change in place, so it must not
	// offer an update at all.
	if member.UpdateContext != nil {
		t.Error("the member tier should have no UpdateContext, since every attribute is ForceNew")
	}
	if binding.UpdateContext == nil {
		t.Error("the binding tier should have an UpdateContext, since members and description change in place")
	}
}

func TestIAMBindingRequiresAMember(t *testing.T) {
	binding := iamBindingResource(projectIAMParent())

	if binding.Schema["members"].MinItems != 1 {
		t.Error("members should require at least one element, because the API rejects a binding with none")
	}
}

// The mixing rules are the part of these resources that bites hardest when it
// is not known, and the schema Description is what the generated documentation
// is made from, so they have to be there and not only on the issue.
func TestIAMTiersDocumentTheMixingRules(t *testing.T) {
	parent := projectIAMParent()

	binding := iamBindingResource(parent)
	for _, want := range []string{"authoritative", "cbws_project_iam_member", "whole-policy"} {
		if !strings.Contains(strings.ToLower(binding.Description), want) {
			t.Errorf("the binding description does not mention %q:\n%s", want, binding.Description)
		}
	}

	member := iamMemberResource(parent)
	for _, want := range []string{"without claiming anything about who else", "cbws_project_iam_binding", "whole-policy"} {
		if !strings.Contains(member.Description, want) {
			t.Errorf("the member description does not mention %q:\n%s", want, member.Description)
		}
	}
}

func TestMergeIAMSchema(t *testing.T) {
	parent := map[string]*schema.Schema{"project": {Type: schema.TypeString}}
	tier := map[string]*schema.Schema{"role": {Type: schema.TypeString}}

	merged := mergeIAMSchema(parent, tier)
	if len(merged) != 2 || merged["project"] == nil || merged["role"] == nil {
		t.Fatalf("got %v, want both attributes", merged)
	}

	// The inputs must not be touched, since projectIAMParent() hands out a
	// fresh map per call but the tier maps are literals in one expression.
	if len(parent) != 1 || len(tier) != 1 {
		t.Error("mergeIAMSchema modified one of its inputs")
	}
}

// The parent plugs a resource type into the generated tiers, and the two
// directions have to agree: a name built from the attributes must parse back
// into the same attributes.
func TestProjectIAMParentRoundTripsItsName(t *testing.T) {
	parent := projectIAMParent()
	resource := iamBindingResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"project": "my-project"})

	name, err := parent.name(d, &Config{})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/my-project" {
		t.Fatalf("got %q, want projects/my-project", name)
	}

	blank := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	if err := parent.setName(blank, name); err != nil {
		t.Fatalf("setName: %v", err)
	}
	if got := blank.Get("project").(string); got != "my-project" {
		t.Errorf("got %q, want the project recovered from the name", got)
	}

	if err := parent.setName(blank, "my-project"); err == nil {
		t.Error("setName should reject a name that is not a project resource name")
	}
}

// The provider-level project is the fallback, as it is for every other
// project-scoped resource, so a configuration that sets it once at the provider
// does not have to repeat it on every grant.
func TestProjectIAMParentFallsBackToTheProviderProject(t *testing.T) {
	parent := projectIAMParent()
	resource := iamMemberResource(parent)

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})

	name, err := parent.name(d, &Config{Project: "from-the-provider"})
	if err != nil {
		t.Fatalf("name: %v", err)
	}
	if name != "projects/from-the-provider" {
		t.Errorf("got %q, want the provider-level project used", name)
	}
}

// Whichever resource reaches a policy, the lock has to be the same one, or two
// tiers in one configuration would serialise against nothing.
func TestIAMTiersShareTheWholePolicyMutexKey(t *testing.T) {
	parent := projectIAMParent()

	fromTier := parent.updater(&Config{}, "projects/my-project").MutexKey()
	fromWholePolicy := newProjectPolicyUpdater(&Config{}, "my-project").MutexKey()

	if fromTier != fromWholePolicy {
		t.Errorf("got %q and %q, want one key per policy", fromTier, fromWholePolicy)
	}
}
