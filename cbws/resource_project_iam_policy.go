package cbws

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// resourceProjectIAMPolicy returns a *schema.Resource that allows a customer to
// declare a project's whole IAM policy.
//
// This is the authoritative IAM tier: it
// declares every binding on the project, so it needs nothing that is already
// there and does not have to merge with it. That is what made it the tier to
// build first.
//
// It is also the only tier that can represent a role bound more than once,
// which IAM allows and production policies use, because it declares the list
// rather than addressing one row of it.
//
// There is deliberately no `etag` attribute. IAM populates it and the write
// path round-trips it, which is what makes a write a compare-and-swap, but that
// is entirely internal to modifyPolicy: there is no way for a configuration to
// supply one, so the attribute could only ever be an output that changes on
// every apply. Read it with the `cbws_project_iam_policy` data source when it
// is actually wanted.
//
// Everything but the description is generated, so this is one call. The
// description is not shared because what a destroy costs is specific to the
// type: emptying a project's policy can leave nobody able to administer it.
func resourceProjectIAMPolicy() *schema.Resource {
	return iamPolicyResource(projectIAMParent(), projectIAMPolicyDescription)
}

const projectIAMPolicyDescription = "The complete IAM policy of a project, declaring every role " +
	"binding on it. This is authoritative: applying it replaces the project's existing policy, " +
	"including bindings made outside Terraform. Destroying it removes every binding, which leaves " +
	"the project reachable only to principals whose access is inherited from the organization; a " +
	"principal whose only access came from the policy it just emptied cannot get it back, or " +
	"delete the project. Because it declares the whole policy, it must not be combined with any " +
	"resource that manages part of the same project's policy, or the two will fight over what the " +
	"policy should say."
