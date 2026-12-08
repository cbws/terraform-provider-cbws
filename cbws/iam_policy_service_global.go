package cbws

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// A service has two IAM policies, and this file is the second one.
//
// The *definition* policy, in iam_policy_service.go, governs the registry entry:
// who may administer the definition and who may bind the service into a
// project. It reaches one resource, the definition itself.
//
// The *global* policy, here, is inherited by every resource that service owns,
// in every consumer's project. It is how a producer says "every image this
// service produces is readable by these principals" without writing a binding
// per resource, and a mistake in it is visible to every customer of the
// service at once.
//
// They are reached through one proxy and differ only by a `/globalPolicy`
// suffix on the resource, which is exactly why the two families are kept
// visibly apart here: the resources look like siblings and are not equally
// dangerous. Service Management checks a different permission for each,
// Service/setGlobalIAMPolicy rather than Service/setIAMPolicy, so holding one
// says nothing about holding the other.

// newServiceGlobalPolicyUpdater builds the policyUpdater for a service's global
// policy. The same updater the definition policy uses, differing only in the
// resource it names and how it reads in an error, because the proxy is what
// makes the two calls different and it decides from the name.
func newServiceGlobalPolicyUpdater(config *Config, name string) servicePolicyUpdater {
	return servicePolicyUpdater{
		config:   config,
		describe: fmt.Sprintf("the global policy of service %q", name),
		name:     name,
	}
}

// serviceGlobalIAMParent plugs a service's global policy into the generated
// tiers.
//
// It identifies itself by the API hostname, like the definition family, and
// builds the `/globalPolicy` resource from it. The suffix never appears in a
// configuration: a resource type that says "global" in its name is clearer than
// an attribute the reader has to notice, and it leaves no way to point a
// definition-policy resource at the global policy by editing one string.
func serviceGlobalIAMParent() iamParent {
	return iamParent{
		kind:     "service's global policy",
		typeName: "service_management_service_global",
		note:     serviceGlobalIAMNote,

		schema: map[string]*schema.Schema{
			"service": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateServiceHostname(),
				Description: "The service whose global IAM policy this manages, by its API " +
					"hostname, for example `compute.cbws.cloud`. This is the `service_name` " +
					"attribute of a `cbws_service_management_service`.",
			},
		},

		name: func(d *schema.ResourceData, _ *Config) (string, error) {
			return service_management.GlobalPolicyResourceName(d.Get("service").(string)), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			serviceName, err := service_management.ServiceNameFromGlobalPolicyResource(name)
			if err != nil {
				return err
			}

			return d.Set("service", serviceName)
		},

		validateName: func(name string) error {
			_, err := service_management.ServiceNameFromGlobalPolicyResource(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			return newServiceGlobalPolicyUpdater(config, name)
		},
	}
}

// serviceGlobalIAMNote is what the shared tier wording does not say about this
// parent: the reach, because the template's "authoritative for one role" reads
// the same for a project as for a grant across every consumer's project.
//
// The allUsers gate is appended rather than restated. It applies to both of a
// service's policies, so one sentence in one place is what keeps the two
// families from drifting into saying different things about one check.
const serviceGlobalIAMNote = "Mind the reach: this is not the policy of the service definition but of " +
	"every resource the service owns, in every consumer's project, so a binding here grants that " +
	"role across the whole platform rather than inside one project. To manage who may administer " +
	"the definition itself, or bind the service into a project, use the " +
	"`cbws_service_management_service_iam_*` resources instead. " + serviceAllUsersNote

// resourceServiceManagementServiceGlobalIAMPolicy is the authoritative tier for
// a service's global policy.
func resourceServiceManagementServiceGlobalIAMPolicy() *schema.Resource {
	return iamPolicyResource(serviceGlobalIAMParent(), serviceGlobalIAMPolicyDescription)
}

const serviceGlobalIAMPolicyDescription = "The complete global IAM policy of a service: every role " +
	"binding inherited by every resource that service owns, in every consumer's project. This is " +
	"authoritative, and the blast radius is the whole platform rather than one project. Applying " +
	"it replaces the service's existing global policy, including bindings made outside Terraform, " +
	"and destroying it removes every binding, which takes away access that consumers are relying " +
	"on right now. A global policy can already hold bindings made outside Terraform, so import " +
	"the policy and confirm an empty plan before changing anything, because an apply " +
	"adopts what is there and then corrects it to match the configuration in the same step. It " +
	"must not be combined with any resource that manages part of the same global policy. Note " +
	"that this is not the policy of the service definition, which is " +
	"`cbws_service_management_service_iam_policy`, and that a binding naming `allUsers` needs " +
	"`Service/exposePublicly` on `services/servicemanagement.cbws.xyz`."
