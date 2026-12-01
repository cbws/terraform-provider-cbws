package cbws

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// serviceAccountPolicyUpdater is the policyUpdater for a service account's own
// IAM policy, shared by every cbws_service_account_iam_* resource.
//
// A service account is both an identity and a resource. Everywhere else in this
// provider it is the identity: the thing that appears in a policy as
// `serviceAccount:{email}`. Here it is the resource, and its policy is what
// grants other principals rights over it, impersonation above all. The two are
// easy to confuse in a configuration, which is why the resource descriptions
// say which one they mean.
//
// Unlike the project, IAM owns this policy on its own public surface rather
// than proxying to the backchannel, so these calls go through the IAM client.
type serviceAccountPolicyUpdater struct {
	config *Config

	// name is the full resource name, projects/{project}/serviceAccounts/{email}.
	name string
}

func newServiceAccountPolicyUpdater(config *Config, name string) serviceAccountPolicyUpdater {
	return serviceAccountPolicyUpdater{config: config, name: name}
}

func (u serviceAccountPolicyUpdater) GetPolicy(ctx context.Context) (*policypb.Policy, error) {
	return u.config.clientIAM.GetPolicy(ctx, u.name)
}

func (u serviceAccountPolicyUpdater) SetPolicy(ctx context.Context, policy *policypb.Policy) error {
	_, err := u.config.clientIAM.SetPolicy(ctx, u.name, policy)

	return err
}

func (u serviceAccountPolicyUpdater) MutexKey() string {
	return "iam-policy/" + u.name
}

func (u serviceAccountPolicyUpdater) DescribeResource() string {
	return fmt.Sprintf("service account %q", u.name)
}

// parseServiceAccountPolicyName validates a service account's resource name and
// splits it into the project and the email, which is the form the rest of the
// provider uses.
func parseServiceAccountPolicyName(name string) (project, email string, err error) {
	split := strings.Split(name, "/")

	if len(split) != 4 || split[0] != "projects" || split[2] != "serviceAccounts" || split[1] == "" || split[3] == "" {
		return "", "", status.Error(codes.InvalidArgument,
			"service_account_id should be in format of projects/{project}/serviceAccounts/{email}")
	}

	return split[1], split[3], nil
}

// serviceAccountIAMParent plugs the service account into the generated tiers.
//
// It identifies itself by one attribute holding the whole resource name, rather
// than by a project plus a short name as cbws_service_account does. Two reasons:
// the account is usually referenced as `cbws_service_account.x.name`, which is
// exactly this string, and a single attribute leaves no way to state a project
// that disagrees with the one inside the name.
func serviceAccountIAMParent() iamParent {
	return iamParent{
		kind:     "service account",
		typeName: "service_account",

		schema: map[string]*schema.Schema{
			"service_account_id": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				ValidateFunc: func(value interface{}, key string) ([]string, []error) {
					if _, _, err := parseServiceAccountPolicyName(value.(string)); err != nil {
						return nil, []error{err}
					}

					return nil, nil
				},
				Description: "The service account whose own IAM policy this manages, by its full " +
					"resource name, `projects/{project}/serviceAccounts/{email}`. This is the " +
					"`name` attribute of a `cbws_service_account`. Note that this is the account " +
					"as a resource, being granted to others; to grant the account itself a role " +
					"on something, use that resource's IAM resources with a " +
					"`serviceAccount:{email}` member.",
			},
		},

		name: func(d *schema.ResourceData, _ *Config) (string, error) {
			name := d.Get("service_account_id").(string)
			if _, _, err := parseServiceAccountPolicyName(name); err != nil {
				return "", err
			}

			return name, nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			if _, _, err := parseServiceAccountPolicyName(name); err != nil {
				return err
			}

			return d.Set("service_account_id", name)
		},

		validateName: func(name string) error {
			_, _, err := parseServiceAccountPolicyName(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			return newServiceAccountPolicyUpdater(config, name)
		},
	}
}

// resourceServiceAccountIAMPolicy is the authoritative tier for a service
// account, generated like the project's and differing only in what a destroy
// costs.
func resourceServiceAccountIAMPolicy() *schema.Resource {
	return iamPolicyResource(serviceAccountIAMParent(), serviceAccountIAMPolicyDescription)
}

const serviceAccountIAMPolicyDescription = "The complete IAM policy of a service account, declaring " +
	"every role binding on the account itself. This is authoritative: applying it replaces the " +
	"account's existing policy, including bindings made outside Terraform, and destroying it " +
	"removes every binding. Note what this policy is: it grants other principals rights over the " +
	"account, such as impersonating it, and says nothing about what the account can do. It must " +
	"not be combined with any resource that manages part of the same account's policy, or the two " +
	"will fight over what the policy should say."
