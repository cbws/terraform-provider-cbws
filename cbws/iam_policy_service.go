package cbws

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// servicePolicyUpdater is the policyUpdater for a service definition's own IAM
// policy, shared by every cbws_service_management_service_iam_* resource.
//
// It goes through Service Management rather than through IAM, which is the
// whole reason these resources can exist at all. The policy itself lives in
// IAM, and IAM offers no customer-facing surface for a policy on an arbitrary
// resource, so a producer running Terraform cannot write it there.
// Service Management proxies the pair for //servicemanagement.cbws.xyz/services/*,
// checking the caller's permission on the named service before forwarding, the
// way projects.cbws.xyz and iam.cbws.xyz proxy for their own resources.
//
// The policy of a service is what says who may administer it and, importantly,
// which principals hold service-controller on it, which is how the service's
// own account is allowed to serve. That last part makes the authoritative tier
// sharp here: a policy resource that does not carry that binding forward takes
// the service's own access away.
type servicePolicyUpdater struct {
	config *Config

	// name is the resource the policy hangs off: services/{service} for the
	// definition's own policy, services/{service}/globalPolicy for the global
	// one. The proxy tells them apart by that suffix and checks a different
	// permission for each.
	name string

	// describe is how the resource reads in an error message. A field rather
	// than something derived from name, because "service
	// \"services/x/globalPolicy\"" is not what the global policy is called.
	describe string
}

func newServicePolicyUpdater(config *Config, name string) servicePolicyUpdater {
	return servicePolicyUpdater{
		config:   config,
		describe: fmt.Sprintf("service %q", name),
		name:     name,
	}
}

func (u servicePolicyUpdater) GetPolicy(ctx context.Context) (*policypb.Policy, error) {
	return u.config.clientServiceManagement.GetPolicy(ctx, u.name)
}

func (u servicePolicyUpdater) SetPolicy(ctx context.Context, policy *policypb.Policy) error {
	_, err := u.config.clientServiceManagement.SetPolicy(ctx, u.name, policy)

	return err
}

// MutexKey is the same shape the other updaters use, and deliberately keys on
// the resource rather than on the route to it. Two resources aimed at one
// service's policy have to serialise against each other even if a future
// updater reaches that policy by a different RPC.
func (u servicePolicyUpdater) MutexKey() string {
	return "iam-policy/" + u.name
}

func (u servicePolicyUpdater) DescribeResource() string {
	return u.describe
}

// serviceIAMParent plugs a service definition into the generated tiers.
//
// It identifies itself by the API hostname rather than by the full resource
// name, matching the `service_name` attribute of the definition itself. The resource name is one
// `services/` prefix away and is built in one place, in the client package.
func serviceIAMParent() iamParent {
	return iamParent{
		kind:     "service",
		typeName: "service_management_service",
		note:     serviceAllUsersNote,

		schema: map[string]*schema.Schema{
			"service": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateServiceHostname(),
				Description: "The service whose IAM policy this manages, by its API hostname, for " +
					"example `compute.cbws.cloud`. This is the `service_name` attribute of a " +
					"`cbws_service_management_service`. Note that this is the policy of the " +
					"service definition, which says who may administer the service and whose " +
					"accounts may serve it; it is not the policy of any project that has the " +
					"service enabled.",
			},
		},

		name: func(d *schema.ResourceData, _ *Config) (string, error) {
			return service_management.ResourceName(d.Get("service").(string)), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			serviceName, err := service_management.ServiceNameFromResource(name)
			if err != nil {
				return err
			}

			return d.Set("service", serviceName)
		},

		validateName: func(name string) error {
			_, err := service_management.ServiceNameFromResource(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			return newServicePolicyUpdater(config, name)
		},
	}
}

// serviceAllUsersNote documents the one refusal a configuration cannot see
// coming, on either of a service's two policies.
//
// Service Management checks for a member naming everyone in SetPolicy itself,
// before it forwards anything, and it does so whichever policy was named: the
// check is on what the policy says, not on which policy it is. So this belongs
// on the definition family as much as on the global one: making a service
// public means writing `allUsers` into the *definition* policy.
//
// It is a PermissionDenied from the API rather than a provider-side validation,
// so a configuration that trips it plans clean and fails at apply, with nothing
// in this provider to explain why.
const serviceAllUsersNote = "Note that a member of `allUsers` is refused unless the caller holds " +
	"`Service/exposePublicly` on `services/servicemanagement.cbws.xyz`, which the " +
	"`service-publisher` role grants. That check is the API's and applies to either of a service's " +
	"two policies, so it surfaces as a permission error at apply rather than at plan."

// resourceServiceManagementServiceIAMPolicy is the authoritative tier for a
// service definition.
func resourceServiceManagementServiceIAMPolicy() *schema.Resource {
	return iamPolicyResource(serviceIAMParent(), serviceIAMPolicyDescription+" "+serviceAllUsersNote)
}

const serviceIAMPolicyDescription = "The complete IAM policy of a service definition, declaring " +
	"every role binding on the service itself. This is authoritative: applying it replaces the " +
	"service's existing policy, including bindings made outside Terraform, and destroying it " +
	"removes every binding. Take that seriously here. A service's policy is what grants " +
	"service-controller to the service's own account, so a configuration that does not declare " +
	"that binding takes the service's own access away on the first apply. It must not be " +
	"combined with any resource that manages part of the same service's policy, or the two will " +
	"fight over what the policy should say."
