package cbws

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/genproto/googleapis/type/expr"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The two sliced IAM tiers, generated once for any resource type that carries a
// policy.
//
// These are written generically: three
// tiers times every policy-bearing type is a lot of near-identical CRUD, and
// the differences between types are small and nameable. A type supplies an
// iamParent saying how to find its policy and how to spell itself, and gets
// _iam_binding and _iam_member from here. The whole-policy tier is not
// generated, because it carries type-specific documentation about what it
// replaces and is short enough not to benefit.

// iamParent is everything the sliced tiers need to know about the resource
// whose policy they manage.
type iamParent struct {
	// kind names the parent in generated documentation and error messages,
	// for example "project". Lower case, singular. Prose, so it may contain
	// spaces.
	kind string

	// note is appended to both generated tier descriptions, for a parent whose
	// reach or preconditions the shared wording does not cover. Empty for a
	// parent the template already describes correctly.
	//
	// It exists because the sliced tiers read as siblings across types while
	// not being equally dangerous: the same sentence about "authoritative for
	// one role" means one project for one parent and every consumer's project
	// for another, and a reader has no way to tell from the template.
	note string

	// typeName is the parent's half of this family's Terraform type names,
	// the `project` of `cbws_project_iam_member`. Separate from kind because
	// the two only coincide for single-word parents: a generated description
	// that cross-references a sibling tier built the type name out of kind,
	// and so told service account users to avoid `cbws_service
	// account_iam_member`, which is not a resource type.
	typeName string

	// schema holds the attributes that identify the parent, merged into both
	// tiers' schemas. Every one of them must be ForceNew: a binding on a
	// different parent is a different binding.
	schema map[string]*schema.Schema

	// name resolves those attributes to the parent's AIP-122 resource name,
	// for example "projects/example". It is where a provider-level default
	// such as getProject is applied.
	name func(d *schema.ResourceData, config *Config) (string, error)

	// setName writes the parent attributes back into state from a resource
	// name, and reports InvalidArgument if the name is not one this parent
	// could have produced. Read calls it with the name recovered from the
	// Terraform ID, which is what lets import and refresh share a path.
	setName func(d *schema.ResourceData, name string) error

	// validateName reports whether a string is a resource name this parent
	// could have produced, without writing anything. It is what lets an
	// importer reject a malformed ID before any API call, so the mistake is
	// reported as itself rather than as a failed request.
	validateName func(name string) error

	// updater builds the policyUpdater for a parent resource name.
	updater func(config *Config, name string) policyUpdater
}

// iamBindingID and iamMemberID build the Terraform IDs of the sliced tiers.
//
// Space-separated, which is what upstream does and is not an accident here
// either. Every other ID in this provider is an AIP resource name, but a
// binding is not an API resource and has no name of its own, and the parts it
// would have to be assembled from rule out the obvious delimiters: a role
// contains slashes (`roles/owner`, `services/x/roles/y`) and a member contains
// a colon and an at sign (`user:someone@example.com`). A space is the one
// character none of them can contain, so it is the only delimiter that parses
// back unambiguously.
//
// A condition is folded into the role token as `{role}({condition-digest})`
// rather than added as a field, which keeps an unconditional binding's ID
// exactly what it was before conditions existed. The digest, not the condition
// itself, is what travels: a CEL expression can be arbitrarily long and can
// contain a space, so it cannot be a token of this ID. Read recovers the full
// condition from the policy by matching the digest, the same way it already
// recovers every other attribute from the parent and the role.
func iamBindingID(parentName, role string, condition *expr.Expr) string {
	return parentName + " " + roleToken(role, condition)
}

func iamMemberID(parentName, role string, condition *expr.Expr, member string) string {
	return parentName + " " + roleToken(role, condition) + " " + member
}

// roleToken renders a role and its condition as the one space-free token the
// sliced tiers' IDs carry in place of the role.
func roleToken(role string, condition *expr.Expr) string {
	digest := conditionDigest(condition)
	if digest == "" {
		return role
	}

	return role + "(" + digest + ")"
}

// splitRoleToken reverses roleToken. A role contains neither parenthesis, so
// the last `(` marks the start of a digest rather than part of the role name.
func splitRoleToken(token string) (role, digest string) {
	if i := strings.LastIndex(token, "("); i != -1 && strings.HasSuffix(token, ")") {
		return token[:i], token[i+1 : len(token)-1]
	}

	return token, ""
}

func parseIAMBindingID(id string) (parentName, role, digest string, err error) {
	parts := strings.Split(id, " ")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", status.Error(codes.InvalidArgument, "id should be in format of {parent} {role}, for example \"projects/my-project roles/owner\" or \"projects/my-project roles/owner(a1b2c3d4e5f6a7b8)\" for a conditional binding")
	}

	role, digest = splitRoleToken(parts[1])

	return parts[0], role, digest, nil
}

func parseIAMMemberID(id string) (parentName, role, digest, member string, err error) {
	parts := strings.Split(id, " ")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", "", status.Error(codes.InvalidArgument, "id should be in format of {parent} {role} {member}, for example \"projects/my-project roles/owner user:someone@example.com\"")
	}

	role, digest = splitRoleToken(parts[1])

	return parts[0], role, digest, parts[2], nil
}

// describe appends the parent's note to a generated tier description, and is a
// no-op for a parent that has none.
func (p iamParent) describe(description string) string {
	if p.note == "" {
		return description
	}

	return description + " " + p.note
}

// mergeIAMSchema combines the parent-identifying attributes with a tier's own.
// The tier's own attributes win, which never happens in practice and is only
// defined so that the result does not depend on map iteration order.
func mergeIAMSchema(parent map[string]*schema.Schema, tier map[string]*schema.Schema) map[string]*schema.Schema {
	merged := make(map[string]*schema.Schema, len(parent)+len(tier))
	for name, attribute := range parent {
		merged[name] = attribute
	}
	for name, attribute := range tier {
		merged[name] = attribute
	}

	return merged
}

// iamBindingResource generates the per-role tier for a parent: authoritative
// for one role, and blind to every other role on the same policy.
func iamBindingResource(parent iamParent) *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: parent.describe(fmt.Sprintf(
			"Authoritative for one role on a %s: it declares exactly who holds that role, and "+
				"leaves every other role on the policy alone. Only one of these may exist per "+
				"role, and it must not be combined with a `cbws_%s_iam_member` for the same "+
				"role, or with the whole-policy resource at all, since each would keep "+
				"overwriting the other. Applying it takes over any existing binding for the "+
				"role, including its description.",
			parent.kind, parent.typeName,
		)),

		CreateContext: withDiag(iamBindingWrite(parent)),
		ReadContext:   withDiag(iamBindingRead(parent)),
		UpdateContext: withDiag(iamBindingWrite(parent)),
		DeleteContext: withDiag(iamBindingDelete(parent)),

		Importer: &schema.ResourceImporter{
			StateContext: iamImportState(iamBindingRead(parent), func(id string) error {
				_, _, _, err := parseIAMBindingID(id)

				return err
			}),
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: mergeIAMSchema(parent.schema, map[string]*schema.Schema{
			"role": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The role this binding grants, for example `roles/owner`.",
			},
			"description": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "Free text recording why the binding exists. Note that this resource " +
					"owns the binding outright, so applying it overwrites a description written " +
					"elsewhere, and leaving it unset clears one.",
			},
			"members": {
				Type:     schema.TypeSet,
				Required: true,
				MinItems: 1,
				Elem:     &schema.Schema{Type: schema.TypeString},
				Description: "The principals holding the role, each written as IAM spells it, for " +
					"example `user:someone@example.com`. Anyone holding the role who is not " +
					"listed here loses it. A binding with no members is rejected by the API, so " +
					"at least one is required; destroy the resource to remove the role entirely.",
			},
			"condition": conditionSchema(true),
		}),
	}
}

// iamMemberResource generates the per-member tier: one principal holding one
// role, blind to everyone else holding it.
func iamMemberResource(parent iamParent) *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: parent.describe(fmt.Sprintf(
			"Grants one principal one role on a %s, without claiming anything about who else "+
				"holds it. Several of these can manage the same role independently, which is "+
				"what makes it the tier to reach for by default. It must not be combined with a "+
				"`cbws_%s_iam_binding` for the same role, or with the whole-policy resource at "+
				"all, since those declare the full membership of the role and would keep "+
				"removing this grant.",
			parent.kind, parent.typeName,
		)),

		CreateContext: withDiag(iamMemberCreate(parent)),
		ReadContext:   withDiag(iamMemberRead(parent)),
		DeleteContext: withDiag(iamMemberDelete(parent)),

		Importer: &schema.ResourceImporter{
			StateContext: iamImportState(iamMemberRead(parent), func(id string) error {
				_, _, _, _, err := parseIAMMemberID(id)

				return err
			}),
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: mergeIAMSchema(parent.schema, map[string]*schema.Schema{
			"role": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The role granted, for example `roles/owner`.",
			},
			"member": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				Description: "The principal granted the role, written as IAM spells it, for " +
					"example `user:someone@example.com`, `group:tech@example.com` or " +
					"`serviceAccount:service-test@compute.agent.cbws.cloud`.",
			},
			"condition": conditionSchema(true),
		}),
	}
}

// iamImportState validates a sliced tier's ID before anything reaches the API,
// so a malformed one is reported as the mistake it is rather than as a failed
// request, and then hands over to Read, which recovers every attribute from
// the ID.
func iamImportState(read crudFunc, validate func(id string) error) schema.StateContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
		if err := validate(d.Id()); err != nil {
			return nil, err
		}

		if err := read(ctx, d, meta); err != nil {
			return nil, err
		}

		if d.Id() == "" {
			return nil, fmt.Errorf("no such IAM binding, so there is nothing to import")
		}

		return []*schema.ResourceData{d}, nil
	}
}

// iamBindingWrite serves both Create and Update, which differ only in whether
// an ID is already set. Both declare the same thing, and setBindingMembers does
// not care whether the binding was there.
func iamBindingWrite(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, err := parent.name(d, config)
		if err != nil {
			return err
		}

		role := d.Get("role").(string)
		description := d.Get("description").(string)
		members := expandStringSet(d.Get("members").(*schema.Set))
		condition := expandCondition(d.Get("condition"))

		_, err = modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return setBindingMembers(policy, role, condition, description, members)
		})
		if err != nil {
			return err
		}

		d.SetId(iamBindingID(parentName, role, condition))

		return iamBindingRead(parent)(ctx, d, meta)
	}
}

func iamBindingRead(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, role, digest, err := parseIAMBindingID(d.Id())
		if err != nil {
			return err
		}

		policy, err := iamReadPolicy(ctx, parent, config, parentName, d)
		if err != nil || policy == nil {
			return err
		}

		// A duplicate binding is reported rather than worked around, at
		// refresh as much as at create. See multipleBindingsError: a resource
		// that has been applying cleanly starts failing when a second binding
		// matching its role and condition appears out of band, and that is the
		// intended outcome.
		binding, err := bindingForDigest(policy, role, digest)
		if err != nil {
			return err
		}
		if binding == nil {
			log.Printf("[WARN] Removing the %s binding for %s on %s because it is not bound", parent.kind, role, parentName)
			d.SetId("")

			return nil
		}

		if err := parent.setName(d, parentName); err != nil {
			return err
		}
		if err := d.Set("role", role); err != nil {
			return err
		}
		if err := d.Set("description", binding.GetDescription()); err != nil {
			return err
		}
		if err := d.Set("condition", flattenCondition(binding.GetCondition())); err != nil {
			return err
		}

		return d.Set("members", binding.GetMembers())
	}
}

func iamBindingDelete(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, role, _, err := parseIAMBindingID(d.Id())
		if err != nil {
			return err
		}

		// An empty member list is how setBindingMembers removes a binding, for
		// the reason the API gives: a binding with no members is rejected.
		// Delete reads the condition from state rather than the digest alone,
		// because setBindingMembers needs the real condition to find the
		// binding and to recreate it correctly if a concurrent writer resurrects
		// it with members before the delete lands.
		condition := expandCondition(d.Get("condition"))

		_, err = modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return setBindingMembers(policy, role, condition, "", nil)
		})
		if err != nil {
			if isNotFound(err) {
				log.Printf("[WARN] The %s %s is already gone, so its binding for %s is too", parent.kind, parentName, role)
				d.SetId("")

				return nil
			}

			return err
		}

		d.SetId("")

		return nil
	}
}

func iamMemberCreate(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, err := parent.name(d, config)
		if err != nil {
			return err
		}

		role := d.Get("role").(string)
		member := d.Get("member").(string)
		condition := expandCondition(d.Get("condition"))

		_, err = modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return addMember(policy, role, condition, member)
		})
		if err != nil {
			return err
		}

		d.SetId(iamMemberID(parentName, role, condition, member))

		return iamMemberRead(parent)(ctx, d, meta)
	}
}

func iamMemberRead(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, role, digest, member, err := parseIAMMemberID(d.Id())
		if err != nil {
			return err
		}

		policy, err := iamReadPolicy(ctx, parent, config, parentName, d)
		if err != nil || policy == nil {
			return err
		}

		binding, err := bindingForDigest(policy, role, digest)
		if err != nil {
			return err
		}
		if binding == nil || !slices.Contains(binding.GetMembers(), member) {
			log.Printf("[WARN] Removing %s from %s on %s because it does not hold the role", member, role, parentName)
			d.SetId("")

			return nil
		}

		if err := parent.setName(d, parentName); err != nil {
			return err
		}
		if err := d.Set("role", role); err != nil {
			return err
		}
		if err := d.Set("condition", flattenCondition(binding.GetCondition())); err != nil {
			return err
		}

		return d.Set("member", member)
	}
}

func iamMemberDelete(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, role, _, member, err := parseIAMMemberID(d.Id())
		if err != nil {
			return err
		}

		condition := expandCondition(d.Get("condition"))

		_, err = modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return removeMember(policy, role, condition, member)
		})
		if err != nil {
			if isNotFound(err) {
				log.Printf("[WARN] The %s %s is already gone, so %s no longer holds %s on it", parent.kind, parentName, member, role)
				d.SetId("")

				return nil
			}

			return err
		}

		d.SetId("")

		return nil
	}
}

// iamReadPolicy reads the parent's policy for a Read function, and reports the
// parent being gone the way a refresh wants it: by clearing the ID and
// returning a nil policy with no error, which the caller passes straight on.
func iamReadPolicy(ctx context.Context, parent iamParent, config *Config, parentName string, d *schema.ResourceData) (*policypb.Policy, error) {
	policy, err := parent.updater(config, parentName).GetPolicy(ctx)
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing the IAM binding because the %s %s is gone", parent.kind, parentName)
			d.SetId("")

			return nil, nil
		}

		return nil, err
	}

	return policy, nil
}
