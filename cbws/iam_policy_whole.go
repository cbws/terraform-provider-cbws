package cbws

import (
	"context"
	"log"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/genproto/googleapis/type/expr"
)

// The authoritative tier, generated for any parent the same way the sliced ones
// are.
//
// It was written out by hand while the project was the only type that had one,
// on the grounds that its documentation is specific to what replacing that
// type's policy means. That still holds for the prose, which is why the
// description is a parameter, but nothing else about it turned out to be
// type-specific: the ID is the parent's resource name, and the CRUD is four
// calls to setPolicyBindings.

// iamPolicyResource generates the whole-policy tier for a parent. The
// description is supplied by the caller because what it means to replace this
// type's policy, and what is lost when the resource is destroyed, differs
// enough between types to be worth saying in full each time.
func iamPolicyResource(parent iamParent, description string) *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: description,

		CreateContext: withDiag(iamPolicyWrite(parent)),
		ReadContext:   withDiag(iamPolicyRead(parent)),
		UpdateContext: withDiag(iamPolicyWrite(parent)),
		DeleteContext: withDiag(iamPolicyDelete(parent)),

		Importer: &schema.ResourceImporter{
			StateContext: iamImportState(iamPolicyRead(parent), parent.validateName),
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: mergeIAMSchema(parent.schema, map[string]*schema.Schema{
			"binding": {
				Type:     schema.TypeSet,
				Required: true,
				MinItems: 1,
				Description: "The role bindings that make up the policy. A set rather than a list, " +
					"so the order IAM returns them in is not a change, and a role may appear in " +
					"more than one binding, which IAM allows and the sliced resources cannot " +
					"represent. Declaring no bindings at all is rejected here rather than at " +
					"apply, because it is almost always a mistake; destroy the resource if " +
					"removing every binding is what you mean. IAM keeps a stored binding that " +
					"has a `condition` whenever none of the bindings being written has one, so a " +
					"configuration with no condition at all cannot take over or remove one that " +
					"exists outside it; applying such a configuration against a policy that " +
					"carries one fails rather than looping on a plan that never resolves.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"role": {
							Type:        schema.TypeString,
							Required:    true,
							Description: "The role granted, for example `roles/owner`.",
						},
						"description": {
							Type:     schema.TypeString,
							Optional: true,
							Description: "Free text recording why the binding exists. Part of what " +
								"the binding says rather than part of what identifies it, so two " +
								"bindings for one role are told apart by it.",
						},
						"members": {
							Type:     schema.TypeSet,
							Required: true,
							MinItems: 1,
							Elem:     &schema.Schema{Type: schema.TypeString},
							Description: "The principals holding the role, each written as IAM " +
								"spells it, for example `user:someone@example.com`, " +
								"`group:tech@example.com` or " +
								"`serviceAccount:service-test@compute.agent.cbws.cloud`. A binding " +
								"with no members is rejected by the API, so at least one is " +
								"required.",
						},
						"condition": conditionSchema(false),
					},
				},
			},
		}),
	}
}

// iamPolicyWrite serves Create and Update, which declare the same thing and
// differ only in whether an ID is already set.
//
// The write goes through modifyPolicy even though an authoritative write needs
// nothing that is already there. Three of the four things that cycle does are
// worth having anyway: the per-policy mutex, so this does not fight a sliced
// resource in the same configuration; the etag it carries, which makes the
// write a compare-and-swap rather than an overwrite of whatever arrived in
// between; and skipping the write entirely when the policy already says this,
// which keeps a no-op apply from touching the policy at all.
func iamPolicyWrite(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName, err := parent.name(d, config)
		if err != nil {
			return err
		}

		bindings := expandPolicyBindings(d.Get("binding"))

		_, err = modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return setPolicyBindings(policy, bindings)
		})
		if err != nil {
			return err
		}

		// Set after the write rather than before it, the opposite of the
		// compute-machine create. There is no half-built object to lose track
		// of: the policy belongs to something that already exists, so a failed
		// write leaves nothing behind, and recording the resource anyway would
		// mean a later destroy emptying a policy this never wrote.
		d.SetId(parentName)

		return iamPolicyRead(parent)(ctx, d, meta)
	}
}

func iamPolicyRead(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		// The ID is the parent's resource name, so Read needs nothing from the
		// attributes and an import goes down the same path as a refresh.
		parentName := d.Id()
		if err := parent.setName(d, parentName); err != nil {
			return err
		}

		policy, err := iamReadPolicy(ctx, parent, config, parentName, d)
		if err != nil || policy == nil {
			return err
		}

		return d.Set("binding", flattenPolicyBindings(policy.GetBindings()))
	}
}

// iamPolicyDelete removes every binding, which is what destroying an
// authoritative declaration means and is as destructive as it sounds: the
// caller's own grant goes with the rest. What survives is whatever the
// resource's parent in the IAM hierarchy grants, which for a principal that had
// no inherited access is nothing at all, including the access needed to put the
// policy back. Each type's description says so in its own terms.
func iamPolicyDelete(parent iamParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		parentName := d.Id()
		if err := parent.validateName(parentName); err != nil {
			return err
		}

		_, err := modifyPolicy(ctx, parent.updater(config, parentName), func(policy *policypb.Policy) (bool, error) {
			return setPolicyBindings(policy, nil)
		})
		if err != nil {
			// A parent that is already gone took its policy with it, so there
			// is nothing left to empty.
			if isNotFound(err) {
				log.Printf("[WARN] The IAM policy of %s %s is already gone", parent.kind, parentName)
				d.SetId("")

				return nil
			}

			return err
		}

		d.SetId("")

		return nil
	}
}

// expandPolicyBindings converts the `binding` attribute into the protobuf the
// API takes. Sets rather than lists throughout, so nothing here depends on
// ordering.
func expandPolicyBindings(raw interface{}) []*policypb.Binding {
	set, ok := raw.(*schema.Set)
	if !ok {
		return nil
	}

	bindings := make([]*policypb.Binding, 0, set.Len())
	for _, element := range set.List() {
		declared, ok := element.(map[string]interface{})
		if !ok {
			continue
		}

		members := declared["members"].(*schema.Set)
		bindings = append(bindings, &policypb.Binding{
			Role:        declared["role"].(string),
			Description: declared["description"].(string),
			Members:     expandStringSet(members),
			Condition:   expandCondition(declared["condition"]),
		})
	}

	return bindings
}

// flattenPolicyBindings converts what the API returned into the `binding`
// attribute, and serves the policy data source as well.
func flattenPolicyBindings(bindings []*policypb.Binding) []interface{} {
	flattened := make([]interface{}, 0, len(bindings))
	for _, binding := range bindings {
		members := make([]interface{}, 0, len(binding.GetMembers()))
		for _, member := range binding.GetMembers() {
			members = append(members, member)
		}

		flattened = append(flattened, map[string]interface{}{
			"role":        binding.GetRole(),
			"description": binding.GetDescription(),
			"members":     members,
			"condition":   flattenCondition(binding.GetCondition()),
		})
	}

	return flattened
}

// conditionSchema returns the `condition` block shared by the sliced IAM tiers
// and the authoritative policy's `binding` block. It is marked INTERNAL on the
// wire (`cbws.iam.policy.v1alpha1.Binding.condition`), so it is not part of the
// surface CBWS customers see documented.
//
// forceNew is set for the sliced tiers, where the condition is part of which
// binding the resource addresses, the same as role: changing it has to
// replace the resource rather than edit the binding it already found. The
// authoritative tier declares the whole policy on every apply regardless, so
// it leaves the fields open to update in place.
func conditionSchema(forceNew bool) *schema.Schema {
	return &schema.Schema{
		Type:     schema.TypeList,
		Optional: true,
		MaxItems: 1,
		ForceNew: forceNew,
		Description: "Restricts the binding to permission checks for which the expression " +
			"evaluates to true. A binding without this block grants its role unconditionally.",
		Elem: &schema.Resource{
			Schema: map[string]*schema.Schema{
				"expression": {
					Type:        schema.TypeString,
					Required:    true,
					ForceNew:    forceNew,
					Description: "A CEL expression. IAM rejects one that does not compile or does not return a boolean.",
				},
				"title": {
					Type:        schema.TypeString,
					Optional:    true,
					ForceNew:    forceNew,
					Description: "A short name for the expression, at most 255 characters.",
				},
				"description": {
					Type:        schema.TypeString,
					Optional:    true,
					ForceNew:    forceNew,
					Description: "A longer description of the expression, at most 1024 characters.",
				},
			},
		},
	}
}

// expandCondition converts the `condition` attribute into the protobuf the API
// takes, or nil for a binding with no condition block.
func expandCondition(raw interface{}) *expr.Expr {
	list, ok := raw.([]interface{})
	if !ok || len(list) == 0 || list[0] == nil {
		return nil
	}

	declared, ok := list[0].(map[string]interface{})
	if !ok {
		return nil
	}

	return &expr.Expr{
		Expression:  declared["expression"].(string),
		Title:       declared["title"].(string),
		Description: declared["description"].(string),
	}
}

// flattenCondition converts what the API returned into the `condition`
// attribute, nil for an unconditional binding so the block is absent rather
// than present and empty.
func flattenCondition(condition *expr.Expr) []interface{} {
	if condition == nil {
		return nil
	}

	return []interface{}{map[string]interface{}{
		"expression":  condition.GetExpression(),
		"title":       condition.GetTitle(),
		"description": condition.GetDescription(),
	}}
}

func expandStringSet(set *schema.Set) []string {
	values := make([]string, 0, set.Len())
	for _, element := range set.List() {
		value, ok := element.(string)
		if !ok {
			continue
		}

		values = append(values, value)
	}

	return values
}
