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

// projectPolicyUpdater is the policyUpdater for a project's IAM policy, shared
// by every cbws_project_iam_* resource.
//
// Projects owns the policy in the sense that matters here: it enforces the
// `projects/` pattern, qualifies the resource into its own namespace and checks
// setIAMPolicy against itself before handing the write to IAM, which is only
// storage. That is why the resources are named after the project rather than
// after IAM, and why they go through the Projects client rather than the
// backchannel.
type projectPolicyUpdater struct {
	config  *Config
	project string
}

func newProjectPolicyUpdater(config *Config, project string) projectPolicyUpdater {
	return projectPolicyUpdater{config: config, project: project}
}

func (u projectPolicyUpdater) GetPolicy(ctx context.Context) (*policypb.Policy, error) {
	return u.config.clientProjects.GetIAMPolicy(ctx, u.project)
}

func (u projectPolicyUpdater) SetPolicy(ctx context.Context, policy *policypb.Policy) error {
	_, err := u.config.clientProjects.SetIAMPolicy(ctx, u.project, policy)

	return err
}

// MutexKey names the policy rather than the resource that reaches it, so that a
// future cbws_iam_policy addressing the same project over the backchannel would
// take the same lock.
func (u projectPolicyUpdater) MutexKey() string {
	return "iam-policy/" + projectPolicyID(u.project)
}

func (u projectPolicyUpdater) DescribeResource() string {
	return fmt.Sprintf("project %q", u.project)
}

// projectPolicyID is the Terraform ID of a project's policy, which is the
// project's own AIP-122 resource name: the policy is an attribute of the
// project rather than a resource with a name of its own.
func projectPolicyID(project string) string {
	return "projects/" + project
}

// parseProjectPolicyID recovers the project from a Terraform ID, and is what
// makes an import of `projects/{project}` work.
func parseProjectPolicyID(id string) (string, error) {
	split := strings.Split(id, "/")

	if len(split) != 2 || split[0] != "projects" || split[1] == "" {
		return "", status.Error(codes.InvalidArgument, "id should be in format of projects/{project}")
	}

	return split[1], nil
}

// projectIAMParent plugs the project into the generated sliced tiers. The
// whole-policy resource is written out by hand next door, because its
// documentation is specific to what replacing a project's policy means.
func projectIAMParent() iamParent {
	return iamParent{
		kind:     "project",
		typeName: "project",

		schema: map[string]*schema.Schema{
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ForceNew:     true,
				ValidateFunc: validateProjectName(),
				// Shared by all three tiers, so the wording has to fit a whole
				// policy, a single role and a single member alike.
				Description: "The project whose IAM policy this resource manages. Defaults to the " +
					"provider's `project`. Changing this moves the declaration to the new project " +
					"and leaves the old project's policy as it stands.",
			},
		},

		name: func(d *schema.ResourceData, config *Config) (string, error) {
			project, err := getProject(d, config)
			if err != nil {
				return "", err
			}

			return projectPolicyID(project), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			project, err := parseProjectPolicyID(name)
			if err != nil {
				return err
			}

			return d.Set("project", project)
		},

		validateName: func(name string) error {
			_, err := parseProjectPolicyID(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			// The name has already been through parseProjectPolicyID, either
			// in setName or in the importer, so anything malformed here would
			// be a provider bug rather than user input. Falling back to the
			// whole name keeps that bug visible as a failed request naming a
			// nonsense project, instead of a silent write to the wrong one.
			project := name
			if parsed, err := parseProjectPolicyID(name); err == nil {
				project = parsed
			}

			return newProjectPolicyUpdater(config, project)
		},
	}
}
