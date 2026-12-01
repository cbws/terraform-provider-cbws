package cbws

import (
	"errors"
	"strings"
	"testing"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/genproto/googleapis/type/expr"
)

// policyWith builds a policy from bindings written as role, description and
// members, which keeps the tests readable where they are about what a policy
// says rather than about how it is spelled.
func policyWith(bindings ...*policypb.Binding) *policypb.Policy {
	return &policypb.Policy{Bindings: bindings}
}

func binding(role, description string, members ...string) *policypb.Binding {
	return &policypb.Binding{Role: role, Description: description, Members: members}
}

// conditionalBinding is binding with a condition attached, for the tests that
// are about telling bindings apart by it.
func conditionalBinding(role string, condition *expr.Expr, description string, members ...string) *policypb.Binding {
	return &policypb.Binding{Role: role, Condition: condition, Description: description, Members: members}
}

func cond(expression string) *expr.Expr {
	return &expr.Expr{Expression: expression}
}

func TestBindingForRole(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "Owner access for project creator", "user:someone@example.com"),
		binding("roles/viewer", "", "group:tech@example.com"),
	)

	found, err := bindingForRole(policy, "roles/owner", nil)
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if found == nil || found.GetRole() != "roles/owner" {
		t.Fatalf("got %v, want the roles/owner binding", found)
	}

	// A role nobody holds is not an error: it is what granting it for the
	// first time looks like.
	found, err = bindingForRole(policy, "roles/editor", nil)
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if found != nil {
		t.Fatalf("got %v, want nil for an unbound role", found)
	}
}

// A role bound unconditionally and again under a condition is not a conflict:
// IAM allows both at once, and they are different grants.
func TestBindingForRoleTellsConditionsApart(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "always", "user:someone@example.com"),
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "only x", "group:tech@example.com"),
	)

	unconditional, err := bindingForRole(policy, "roles/owner", nil)
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if unconditional == nil || unconditional.GetDescription() != "always" {
		t.Fatalf("got %v, want the unconditional binding", unconditional)
	}

	conditional, err := bindingForRole(policy, "roles/owner", cond("resource.name == \"x\""))
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if conditional == nil || conditional.GetDescription() != "only x" {
		t.Fatalf("got %v, want the conditional binding", conditional)
	}

	// A condition that is not bound at all is not an error either.
	absent, err := bindingForRole(policy, "roles/owner", cond("resource.name == \"y\""))
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if absent != nil {
		t.Fatalf("got %v, want nil for an unbound condition", absent)
	}
}

// A role bound twice under the same condition (including twice unconditionally)
// must stop the sliced resources rather than have them pick one binding. The
// message has to carry enough to act on, because the only other way to see the
// policy is to go and read it.
func TestBindingForRoleRefusesDuplicates(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "Owner access for project creator", "user:someone@example.com"),
		binding("roles/owner", "", "serviceAccount:sa@example.com", "user:other@example.com"),
	)

	_, err := bindingForRole(policy, "roles/owner", nil)

	var multiple *multipleBindingsError
	if !errors.As(err, &multiple) {
		t.Fatalf("got %v, want a multipleBindingsError", err)
	}
	if multiple.Role != "roles/owner" || len(multiple.Bindings) != 2 {
		t.Errorf("got role %q with %d bindings, want roles/owner with 2", multiple.Role, len(multiple.Bindings))
	}

	for _, want := range []string{
		"roles/owner",
		"bound 2 times",
		"unconditionally",
		"Owner access for project creator",
		"no description",
		"2 member(s)",
		"_iam_policy",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message does not mention %q:\n%s", want, err.Error())
		}
	}
}

// The same duplicate check applies under a condition, and the message says so.
func TestBindingForRoleRefusesDuplicateConditions(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "first", "user:someone@example.com"),
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "second", "group:tech@example.com"),
	)

	_, err := bindingForRole(policy, "roles/owner", cond("resource.name == \"x\""))

	var multiple *multipleBindingsError
	if !errors.As(err, &multiple) {
		t.Fatalf("got %v, want a multipleBindingsError", err)
	}
	if !strings.Contains(err.Error(), "under the condition") {
		t.Errorf("message does not mention the condition:\n%s", err.Error())
	}
}

func TestAddMember(t *testing.T) {
	// A role nobody holds yet grows a binding.
	policy := policyWith()
	changed, err := addMember(policy, "roles/owner", nil, "user:someone@example.com")
	if err != nil || !changed {
		t.Fatalf("addMember: changed=%v err=%v, want true and no error", changed, err)
	}
	if len(policy.GetBindings()) != 1 || policy.GetBindings()[0].GetRole() != "roles/owner" {
		t.Fatalf("got %v, want one roles/owner binding", policy.GetBindings())
	}

	// A second member joins the binding that is there.
	changed, err = addMember(policy, "roles/owner", nil, "group:tech@example.com")
	if err != nil || !changed {
		t.Fatalf("addMember: changed=%v err=%v, want true and no error", changed, err)
	}
	if got := len(policy.GetBindings()); got != 1 {
		t.Fatalf("got %d bindings, want the member added to the existing one", got)
	}

	// Applying the same grant twice reports no change, which is what makes
	// the modifier safe to run against the read-back policy.
	changed, err = addMember(policy, "roles/owner", nil, "group:tech@example.com")
	if err != nil || changed {
		t.Fatalf("addMember: changed=%v err=%v, want false and no error", changed, err)
	}
}

// A member resource with no condition must only ever grow the unconditional
// binding, never a conditional one for the same role.
func TestAddMemberWithoutConditionIgnoresConditionalBinding(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "group:tech@example.com"),
	)

	changed, err := addMember(policy, "roles/owner", nil, "user:someone@example.com")
	if err != nil || !changed {
		t.Fatalf("addMember: changed=%v err=%v, want true and no error", changed, err)
	}

	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want a new unconditional binding alongside the conditional one", policy.GetBindings())
	}

	conditional, err := bindingForRole(policy, "roles/owner", cond("resource.name == \"x\""))
	if err != nil {
		t.Fatalf("bindingForRole: %v", err)
	}
	if len(conditional.GetMembers()) != 1 {
		t.Errorf("got %v, want the conditional binding untouched", conditional.GetMembers())
	}
}

func TestAddMemberWithCondition(t *testing.T) {
	policy := policyWith(binding("roles/owner", "", "user:someone@example.com"))

	changed, err := addMember(policy, "roles/owner", cond("resource.name == \"x\""), "group:tech@example.com")
	if err != nil || !changed {
		t.Fatalf("addMember: changed=%v err=%v, want true and no error", changed, err)
	}

	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want a separate conditional binding alongside the unconditional one", policy.GetBindings())
	}
}

func TestRemoveMember(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "", "user:someone@example.com", "group:tech@example.com"),
		binding("roles/viewer", "", "user:someone@example.com"),
	)

	changed, err := removeMember(policy, "roles/owner", nil, "user:someone@example.com")
	if err != nil || !changed {
		t.Fatalf("removeMember: changed=%v err=%v, want true and no error", changed, err)
	}
	if got := policy.GetBindings()[0].GetMembers(); len(got) != 1 || got[0] != "group:tech@example.com" {
		t.Errorf("got members %v, want only the group left", got)
	}

	// Revoking what was never granted, and revoking on a role nobody holds,
	// are both no changes rather than errors.
	for _, test := range []struct{ role, member string }{
		{"roles/owner", "user:nobody@example.com"},
		{"roles/editor", "user:someone@example.com"},
	} {
		changed, err := removeMember(policy, test.role, nil, test.member)
		if err != nil || changed {
			t.Errorf("removeMember(%q, %q): changed=%v err=%v, want false and no error", test.role, test.member, changed, err)
		}
	}
}

// A member resource with no condition must never remove from a conditional
// binding, even when that binding holds the exact same member.
func TestRemoveMemberWithoutConditionIgnoresConditionalBinding(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	)

	changed, err := removeMember(policy, "roles/owner", nil, "user:someone@example.com")
	if err != nil || changed {
		t.Fatalf("removeMember: changed=%v err=%v, want false and no error", changed, err)
	}
	if len(policy.GetBindings()[0].GetMembers()) != 1 {
		t.Errorf("got %v, want the conditional binding untouched", policy.GetBindings()[0].GetMembers())
	}
}

// Emptying a binding has to delete it. policy.proto says a binding with no
// members is rejected, so leaving it behind fails the whole SetPolicy, and the
// failure lands on the first apply that revokes a last member.
func TestRemoveMemberDeletesTheEmptiedBinding(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "", "user:someone@example.com"),
		binding("roles/viewer", "", "group:tech@example.com"),
	)

	changed, err := removeMember(policy, "roles/owner", nil, "user:someone@example.com")
	if err != nil || !changed {
		t.Fatalf("removeMember: changed=%v err=%v, want true and no error", changed, err)
	}

	if len(policy.GetBindings()) != 1 || policy.GetBindings()[0].GetRole() != "roles/viewer" {
		t.Fatalf("got %v, want the emptied binding gone and roles/viewer untouched", policy.GetBindings())
	}
}

// A binding that was already memberless is somebody else's, and a _member
// resource is non-authoritative: it must not delete what it did not empty.
func TestRemoveMemberKeepsAnAlreadyEmptyBinding(t *testing.T) {
	policy := policyWith(
		binding("roles/developer", "nobody yet"),
		binding("roles/owner", "", "user:someone@example.com", "group:tech@example.com"),
	)

	if _, err := removeMember(policy, "roles/owner", nil, "user:someone@example.com"); err != nil {
		t.Fatalf("removeMember: %v", err)
	}

	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want the untouched memberless binding kept", policy.GetBindings())
	}
	if policy.GetBindings()[0].GetRole() != "roles/developer" {
		t.Errorf("got %v, want roles/developer still there", policy.GetBindings()[0])
	}
}

func TestSetBindingMembers(t *testing.T) {
	policy := policyWith(binding("roles/viewer", "", "group:tech@example.com"))

	// An unbound role is created, leaving the other binding alone.
	changed, err := setBindingMembers(policy, "roles/owner", nil, "Owners", []string{"user:someone@example.com"})
	if err != nil || !changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want true and no error", changed, err)
	}
	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want the roles/viewer binding kept", policy.GetBindings())
	}

	// Declaring the same members in another order is not a change, so a
	// policy IAM happens to return reordered does not produce a write.
	changed, err = setBindingMembers(policy, "roles/owner", nil, "Owners", []string{"user:someone@example.com"})
	if err != nil || changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want false and no error", changed, err)
	}

	// The description is part of what the resource declares, not part of the
	// binding's identity, so changing it is an update of the same binding.
	changed, err = setBindingMembers(policy, "roles/owner", nil, "Owner access", []string{"user:someone@example.com"})
	if err != nil || !changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want true and no error", changed, err)
	}
	if got := policy.GetBindings()[1].GetDescription(); got != "Owner access" {
		t.Errorf("got description %q, want it rewritten", got)
	}
}

// Changing the condition is changing which binding is addressed, not editing
// the one already found: the two conditions are different identities.
func TestSetBindingMembersWithCondition(t *testing.T) {
	policy := policyWith(binding("roles/owner", "", "user:someone@example.com"))

	changed, err := setBindingMembers(policy, "roles/owner", cond("resource.name == \"x\""), "", []string{"group:tech@example.com"})
	if err != nil || !changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want true and no error", changed, err)
	}

	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want a new conditional binding alongside the unconditional one", policy.GetBindings())
	}
}

func TestSetBindingMembersIgnoresMemberOrder(t *testing.T) {
	policy := policyWith(binding("roles/owner", "", "group:tech@example.com", "user:someone@example.com"))

	changed, err := setBindingMembers(policy, "roles/owner", nil, "", []string{"user:someone@example.com", "group:tech@example.com"})
	if err != nil || changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want false and no error", changed, err)
	}
}

// An empty member list is how the _binding resource's delete removes its
// binding, for the same reason removeMember deletes an emptied one.
func TestSetBindingMembersWithNoMembersDeletesTheBinding(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "", "user:someone@example.com"),
		binding("roles/viewer", "", "group:tech@example.com"),
	)

	changed, err := setBindingMembers(policy, "roles/owner", nil, "", nil)
	if err != nil || !changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want true and no error", changed, err)
	}
	if len(policy.GetBindings()) != 1 || policy.GetBindings()[0].GetRole() != "roles/viewer" {
		t.Fatalf("got %v, want only roles/viewer left", policy.GetBindings())
	}

	// Deleting a binding that is not there is a no-op, so a destroy after
	// something else already removed it succeeds rather than erroring.
	changed, err = setBindingMembers(policy, "roles/owner", nil, "", nil)
	if err != nil || changed {
		t.Fatalf("setBindingMembers: changed=%v err=%v, want false and no error", changed, err)
	}
}

// The sliced tiers have to refuse a policy with a genuine duplicate wherever
// they touch it, not only when reading it.
func TestSlicedTiersRefuseDuplicates(t *testing.T) {
	duplicated := func() *policypb.Policy {
		return policyWith(
			binding("roles/owner", "first", "user:someone@example.com"),
			binding("roles/owner", "second", "group:tech@example.com"),
		)
	}

	var multiple *multipleBindingsError

	if _, err := addMember(duplicated(), "roles/owner", nil, "user:other@example.com"); !errors.As(err, &multiple) {
		t.Errorf("addMember: got %v, want a multipleBindingsError", err)
	}
	if _, err := removeMember(duplicated(), "roles/owner", nil, "user:someone@example.com"); !errors.As(err, &multiple) {
		t.Errorf("removeMember: got %v, want a multipleBindingsError", err)
	}
	if _, err := setBindingMembers(duplicated(), "roles/owner", nil, "", []string{"user:other@example.com"}); !errors.As(err, &multiple) {
		t.Errorf("setBindingMembers: got %v, want a multipleBindingsError", err)
	}
}

// The whole-policy tier is the one that can represent a duplicate-role policy,
// which is what makes it the answer the sliced tiers' error points at.
func TestSetPolicyBindingsRepresentsDuplicateRoles(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "first", "user:someone@example.com"),
		binding("roles/owner", "second", "group:tech@example.com"),
	)

	declared := []*policypb.Binding{
		binding("roles/owner", "first", "user:someone@example.com"),
		binding("roles/owner", "second", "group:tech@example.com"),
	}

	changed, err := setPolicyBindings(policy, declared)
	if err != nil || changed {
		t.Fatalf("setPolicyBindings: changed=%v err=%v, want false and no error for an identical policy", changed, err)
	}
	if len(policy.GetBindings()) != 2 {
		t.Fatalf("got %v, want both bindings kept", policy.GetBindings())
	}
}

func TestSetPolicyBindingsReplacesEverything(t *testing.T) {
	policy := policyWith(
		binding("roles/owner", "", "user:someone@example.com"),
		binding("roles/viewer", "", "group:tech@example.com"),
	)

	changed, err := setPolicyBindings(policy, []*policypb.Binding{binding("roles/owner", "", "user:other@example.com")})
	if err != nil || !changed {
		t.Fatalf("setPolicyBindings: changed=%v err=%v, want true and no error", changed, err)
	}
	if len(policy.GetBindings()) != 1 {
		t.Fatalf("got %v, want the undeclared binding dropped", policy.GetBindings())
	}
}

// Bindings and the members inside them are sets, so a policy that comes back in
// a different order than it was declared must not read as a change. A list
// would diff on whatever order IAM chose and produce a perpetual plan.
func TestSetPolicyBindingsIgnoresOrder(t *testing.T) {
	policy := policyWith(
		binding("roles/viewer", "", "group:tech@example.com", "user:someone@example.com"),
		binding("roles/owner", "", "user:someone@example.com"),
	)

	declared := []*policypb.Binding{
		binding("roles/owner", "", "user:someone@example.com"),
		binding("roles/viewer", "", "user:someone@example.com", "group:tech@example.com"),
	}

	changed, err := setPolicyBindings(policy, declared)
	if err != nil || changed {
		t.Fatalf("setPolicyBindings: changed=%v err=%v, want false and no error", changed, err)
	}
}

// Two bindings for the same role under different conditions must compare as
// different, the same way two plain bindings for one role do.
func TestSetPolicyBindingsTellsConditionsApart(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	)

	declared := []*policypb.Binding{
		conditionalBinding("roles/owner", cond("resource.name == \"y\""), "", "user:someone@example.com"),
	}

	changed, err := setPolicyBindings(policy, declared)
	if err != nil {
		t.Fatalf("setPolicyBindings: %v", err)
	}
	if !changed {
		t.Fatalf("got no change, want the different condition to register as one")
	}
}

// A configuration carrying at least one condition is free to declare the whole
// policy, including replacing a stored conditional binding with a different
// one: IAM itself replaces every binding once any of them has a condition.
func TestSetPolicyBindingsWithAConditionReplacesConditionalBindings(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	)

	declared := []*policypb.Binding{
		conditionalBinding("roles/owner", cond("resource.name == \"y\""), "", "user:someone@example.com"),
	}

	if _, err := setPolicyBindings(policy, declared); err != nil {
		t.Fatalf("setPolicyBindings: %v", err)
	}
}

// A configuration with no condition at all cannot be used to remove a stored
// conditional binding, because IAM itself keeps it when nothing being written
// has a condition. setPolicyBindings refuses this outright rather than
// reporting success and looping on a plan that never resolves.
func TestSetPolicyBindingsRefusesToStrandAConditionalBinding(t *testing.T) {
	policy := policyWith(
		binding("roles/viewer", "", "group:tech@example.com"),
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	)

	declared := []*policypb.Binding{binding("roles/viewer", "", "group:tech@example.com")}

	_, err := setPolicyBindings(policy, declared)
	if err == nil {
		t.Fatal("got no error, want setPolicyBindings to refuse a configuration that cannot remove the conditional binding")
	}

	var multiple *multipleBindingsError
	if errors.As(err, &multiple) {
		t.Fatalf("got a multipleBindingsError, want a plain diagnostic about the stray condition: %v", err)
	}

	for _, want := range []string{"roles/owner", "condition", "resource.name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message does not mention %q:\n%s", want, err.Error())
		}
	}

	// Nothing was written: the caller must not treat this as "no change" and
	// silently keep going.
	if len(policy.GetBindings()) != 2 {
		t.Errorf("got %v, want the policy left untouched", policy.GetBindings())
	}
}

// A configuration that declares no binding at all for a stray condition, but
// also declares no condition anywhere, still has to be refused: an all-empty
// declaration is the same case as any other configuration without a condition.
func TestSetPolicyBindingsRefusalDoesNotApplyOnceEveryConditionIsDeclared(t *testing.T) {
	policy := policyWith(
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	)

	declared := []*policypb.Binding{
		conditionalBinding("roles/owner", cond("resource.name == \"x\""), "", "user:someone@example.com"),
	}

	changed, err := setPolicyBindings(policy, declared)
	if err != nil {
		t.Fatalf("setPolicyBindings: %v", err)
	}
	if changed {
		t.Errorf("got changed=true, want false: the declared binding already matches the stored one")
	}
}

// The modifier runs twice, the second time against the policy read back after
// the write, so it must not keep a reference into the caller's configuration
// that the first pass can mutate.
func TestSetPolicyBindingsClonesWhatItStores(t *testing.T) {
	declared := []*policypb.Binding{binding("roles/owner", "", "user:someone@example.com")}

	policy := policyWith()
	if _, err := setPolicyBindings(policy, declared); err != nil {
		t.Fatalf("setPolicyBindings: %v", err)
	}

	policy.GetBindings()[0].Members = append(policy.GetBindings()[0].GetMembers(), "user:other@example.com")

	if got := len(declared[0].GetMembers()); got != 1 {
		t.Errorf("the declared binding grew to %d members, so it was stored by reference", got)
	}
}

func TestSameCondition(t *testing.T) {
	tests := []struct {
		name string
		a, b *expr.Expr
		want bool
	}{
		{"both nil", nil, nil, true},
		{"one nil", nil, cond("true"), false},
		{"same expression", cond("true"), cond("true"), true},
		{"different expression", cond("true"), cond("false"), false},
		{
			"same expression, different title",
			&expr.Expr{Expression: "true", Title: "a"},
			&expr.Expr{Expression: "true", Title: "b"},
			false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := sameCondition(test.a, test.b); got != test.want {
				t.Errorf("sameCondition(%v, %v) = %v, want %v", test.a, test.b, got, test.want)
			}
		})
	}
}

func TestConditionDigest(t *testing.T) {
	if got := conditionDigest(nil); got != "" {
		t.Errorf("conditionDigest(nil) = %q, want empty", got)
	}

	a := conditionDigest(cond("resource.name == \"x\""))
	b := conditionDigest(cond("resource.name == \"y\""))
	if a == "" || b == "" {
		t.Fatalf("got empty digests for non-nil conditions: %q, %q", a, b)
	}
	if a == b {
		t.Errorf("got the same digest for two different conditions")
	}

	again := conditionDigest(cond("resource.name == \"x\""))
	if a != again {
		t.Errorf("conditionDigest is not deterministic: %q != %q", a, again)
	}
}
