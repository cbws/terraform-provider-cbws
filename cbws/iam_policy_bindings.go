package cbws

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/genproto/googleapis/type/expr"
	"google.golang.org/protobuf/proto"
)

// The binding algebra the three IAM tiers are built from: everything that
// decides what a policy should say, separated from everything that talks to a
// server. Nothing here is a Terraform type, so it is testable without a
// provider and would move into a shared package unchanged.
//
// cbws-cli holds the same semantics in cmd/internal/iampolicy, which is not
// importable from here. The two must agree: a policy the CLI declines to edit
// must not be silently rewritten by Terraform, and vice versa.
//
// A binding's identity is its role together with its condition: IAM allows a
// role to be bound once unconditionally and again under one or more
// conditions, each a distinct grant. Everything here that looks a binding up
// therefore takes both.

// multipleBindingsError reports that a role is bound more than once under the
// same condition (or, for both unconditional, more than once with no
// condition at all) on the same resource.
//
// IAM allows this deliberately and production policies use it. The limitation
// is Terraform's: a _binding
// or _member resource is a single writer for one role and condition, so it has
// to edit exactly one of those bindings, and choosing silently would rewrite
// or discard a binding someone wrote deliberately, description and all.
//
// This surfaces at refresh as well as at create, so a resource that has been
// applying cleanly starts failing when a second matching binding appears out
// of band. That is intended rather than a regression: the alternative is to
// keep editing one arbitrary row of a policy that no longer means what the
// configuration says.
type multipleBindingsError struct {
	Role      string
	Condition *expr.Expr
	Bindings  []*policypb.Binding
}

func (e *multipleBindingsError) Error() string {
	var text strings.Builder

	where := "unconditionally"
	if e.Condition != nil {
		where = fmt.Sprintf("under the condition %q", e.Condition.GetExpression())
	}

	fmt.Fprintf(&text, "role %s is bound %d times %s, so it cannot be managed one role or one member at a time:", e.Role, len(e.Bindings), where)
	for _, binding := range e.Bindings {
		description := binding.GetDescription()
		if description == "" {
			description = "no description"
		}

		fmt.Fprintf(&text, "\n  - %s, %d member(s)", description, len(binding.GetMembers()))
	}
	text.WriteString("\n\nIAM allows a role to be bound more than once. Manage this policy with the authoritative *_iam_policy resource, which declares every binding and so can represent all of them.")

	return text.String()
}

// sameCondition reports whether two conditions say the same thing. A nil
// condition matches only another nil condition, which is what makes an
// unconditional binding and a conditional one for the same role distinct
// grants rather than the same one. Location is not compared, because nothing
// in this provider's schema sets it.
func sameCondition(a, b *expr.Expr) bool {
	if a == nil || b == nil {
		return a == b
	}

	return a.GetExpression() == b.GetExpression() &&
		a.GetTitle() == b.GetTitle() &&
		a.GetDescription() == b.GetDescription()
}

// conditionDigest renders a condition as a short token safe to embed in a
// Terraform ID, where the delimiter is a space and a CEL expression can
// contain anything else. Empty for no condition, so an unconditional binding's
// ID is exactly what it was before conditions existed.
func conditionDigest(condition *expr.Expr) string {
	if condition == nil {
		return ""
	}

	sum := sha256.Sum256([]byte(condition.GetExpression() + "\x00" + condition.GetTitle() + "\x00" + condition.GetDescription()))

	return hex.EncodeToString(sum[:8])
}

// bindingForRole returns the single binding for role under condition, or nil
// when nothing matches, which is what granting it for the first time looks
// like. More than one match is an error rather than a choice; see
// multipleBindingsError.
func bindingForRole(policy *policypb.Policy, role string, condition *expr.Expr) (*policypb.Binding, error) {
	var found []*policypb.Binding
	for _, binding := range policy.GetBindings() {
		if binding.GetRole() == role && sameCondition(binding.GetCondition(), condition) {
			found = append(found, binding)
		}
	}

	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	default:
		return nil, &multipleBindingsError{Role: role, Condition: condition, Bindings: found}
	}
}

// bindingForDigest is bindingForRole for a sliced tier's Read, which only has
// the digest a previous write folded into the Terraform ID, not the condition
// itself.
func bindingForDigest(policy *policypb.Policy, role, digest string) (*policypb.Binding, error) {
	var found []*policypb.Binding
	for _, binding := range policy.GetBindings() {
		if binding.GetRole() == role && conditionDigest(binding.GetCondition()) == digest {
			found = append(found, binding)
		}
	}

	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	default:
		return nil, &multipleBindingsError{Role: role, Bindings: found}
	}
}

// addMember grants member the role under condition, creating the binding when
// nothing matches yet, and reports whether the policy changed. A member that
// already holds the role under that condition is no change rather than an
// error, which is what makes the modifier idempotent and so safe to apply to
// the read-back policy.
//
// A nil condition only ever matches the unconditional binding, so a _member
// resource with no condition block never adds to, or reads as satisfied by, a
// conditional one.
func addMember(policy *policypb.Policy, role string, condition *expr.Expr, member string) (bool, error) {
	target, err := bindingForRole(policy, role, condition)
	if err != nil {
		return false, err
	}

	if target == nil {
		policy.Bindings = append(policy.GetBindings(), &policypb.Binding{
			Role:      role,
			Condition: condition,
			Members:   []string{member},
		})

		return true, nil
	}

	if slices.Contains(target.GetMembers(), member) {
		return false, nil
	}

	target.Members = append(target.GetMembers(), member)

	return true, nil
}

// removeMember revokes the role under condition from member, and removes the
// binding entirely when member was the last one holding it.
//
// Dropping the emptied binding is required, not tidiness: policy.proto states
// that "bindings with no members will result in an error", so writing the
// binding back empty fails the whole SetPolicy. Only a binding this call
// emptied is removed. A memberless binding that was already there is left
// alone, because a _member resource is non-authoritative and must not delete
// what it did not create.
func removeMember(policy *policypb.Policy, role string, condition *expr.Expr, member string) (bool, error) {
	target, err := bindingForRole(policy, role, condition)
	if err != nil {
		return false, err
	}

	if target == nil || !slices.Contains(target.GetMembers(), member) {
		return false, nil
	}

	target.Members = slices.DeleteFunc(target.GetMembers(), func(m string) bool {
		return m == member
	})

	if len(target.GetMembers()) == 0 {
		policy.Bindings = slices.DeleteFunc(policy.GetBindings(), func(b *policypb.Binding) bool {
			return b == target
		})
	}

	return true, nil
}

// setBindingMembers makes the binding for role under condition say exactly
// members, with description, and reports whether the policy changed. This is
// the authoritative tier for one role and condition: other roles, and other
// conditions on the same role, are untouched, but nothing else may hold this
// exact one.
//
// Members are compared as a set, so a policy that differs from members only in
// the order IAM returned them is no change and is not written back. An empty
// members list removes the binding, for the reason removeMember gives; the
// caller should prefer to reject that at schema validation time, where the
// error arrives at plan rather than at apply.
func setBindingMembers(policy *policypb.Policy, role string, condition *expr.Expr, description string, members []string) (bool, error) {
	target, err := bindingForRole(policy, role, condition)
	if err != nil {
		return false, err
	}

	if len(members) == 0 {
		if target == nil {
			return false, nil
		}

		policy.Bindings = slices.DeleteFunc(policy.GetBindings(), func(b *policypb.Binding) bool {
			return b == target
		})

		return true, nil
	}

	if target == nil {
		policy.Bindings = append(policy.GetBindings(), &policypb.Binding{
			Role:        role,
			Condition:   condition,
			Description: description,
			Members:     slices.Clone(members),
		})

		return true, nil
	}

	if target.GetDescription() == description && sameMembers(target.GetMembers(), members) {
		return false, nil
	}

	target.Description = description
	target.Members = slices.Clone(members)

	return true, nil
}

// setPolicyBindings replaces every binding on the policy, and reports whether
// that changed anything. This is the whole-policy tier, the only one that can
// represent a role bound more than once, and the only one that does not have to
// read the policy first to know what it should say.
//
// Bindings are compared as a set, and so are the members within each binding,
// so a policy IAM returned in a different order is no change. The caller must
// not pass a binding with no members; a schema MinItems is the place to catch
// that, because the API rejects it and only at apply time.
func setPolicyBindings(policy *policypb.Policy, bindings []*policypb.Binding) (bool, error) {
	if err := checkConditionsRepresentable(policy, bindings); err != nil {
		return false, err
	}

	if sameBindings(policy.GetBindings(), bindings) {
		return false, nil
	}

	// Cloned because the modifier runs a second time against the policy read
	// back after the write, and the two passes must not share mutable state
	// with each other or with the caller's configuration.
	cloned := make([]*policypb.Binding, 0, len(bindings))
	for _, binding := range bindings {
		cloned = append(cloned, proto.Clone(binding).(*policypb.Binding))
	}
	policy.Bindings = cloned

	return true, nil
}

// checkConditionsRepresentable refuses a write that could never retract a
// conditional binding IAM already stores. IAM keeps every stored binding that
// has a condition whenever none of the bindings in the request has one, so a
// configuration with no condition at all can declare the policy complete while
// a conditional binding survives untouched. Read would then keep finding it,
// and the plan it produces would never resolve.
//
// The alternative is to drop such bindings from state and go quiet about them,
// which is the wrong failure mode for a resource whose entire point is to
// declare the complete policy: it would make the resource lie about what it
// owns. Erroring instead asks the configuration to say what it means, either by
// adding the binding's `condition` block here or by stepping back from the
// whole-policy tier for it.
func checkConditionsRepresentable(policy *policypb.Policy, bindings []*policypb.Binding) error {
	if anyConditional(bindings) {
		return nil
	}

	var stray []*policypb.Binding
	for _, binding := range policy.GetBindings() {
		if binding.GetCondition() != nil {
			stray = append(stray, binding)
		}
	}
	if len(stray) == 0 {
		return nil
	}

	var text strings.Builder
	fmt.Fprintf(&text, "the policy carries %d binding(s) with a condition that this configuration does not declare:", len(stray))
	for _, binding := range stray {
		fmt.Fprintf(&text, "\n  - %s: %q", binding.GetRole(), binding.GetCondition().GetExpression())
	}
	text.WriteString("\n\nIAM keeps a stored binding that has a condition whenever none of the bindings being written has one, so this resource cannot remove or take over them while its own configuration has no condition at all. Add a `condition` block for each one, or manage them with the sliced *_iam_binding or *_iam_member resources instead.")

	return errors.New(text.String())
}

// anyConditional reports whether any binding in the list carries a condition.
func anyConditional(bindings []*policypb.Binding) bool {
	for _, binding := range bindings {
		if binding.GetCondition() != nil {
			return true
		}
	}

	return false
}

// sameMembers reports whether two member lists name the same principals,
// ignoring order. Members are compared as IAM spells them: no case folding and
// no normalising of the type prefix, because IAM's own comparison rules are not
// documented and guessing at them would silently merge two members it considers
// distinct.
func sameMembers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	sortedA := slices.Clone(a)
	sortedB := slices.Clone(b)
	slices.Sort(sortedA)
	slices.Sort(sortedB)

	return slices.Equal(sortedA, sortedB)
}

// sameBindings reports whether two binding lists say the same thing, ignoring
// the order of the bindings and of the members within them. Two bindings for
// one role are preserved as two, so this distinguishes policies that a map
// keyed by role could not; two bindings for one role under different
// conditions are distinguished the same way.
func sameBindings(a, b []*policypb.Binding) bool {
	if len(a) != len(b) {
		return false
	}

	return slices.Equal(canonicalBindings(a), canonicalBindings(b))
}

// canonicalBindings renders bindings as a sorted list of strings, one per
// binding, such that two lists compare equal exactly when they say the same
// thing. Quoting every field keeps a role containing a space from reading as a
// description, and a binding's condition is part of what it says, so two
// otherwise identical bindings under different conditions render as different
// entries.
func canonicalBindings(bindings []*policypb.Binding) []string {
	rendered := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		members := slices.Clone(binding.GetMembers())
		slices.Sort(members)

		condition := binding.GetCondition()
		rendered = append(rendered, fmt.Sprintf("%q %q %q %q %q %q",
			binding.GetRole(), binding.GetDescription(), members,
			condition.GetExpression(), condition.GetTitle(), condition.GetDescription()))
	}
	slices.Sort(rendered)

	return rendered
}
