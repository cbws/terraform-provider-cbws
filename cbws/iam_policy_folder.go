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

// folderPolicyUpdater is the policyUpdater for a folder's IAM policy, shared by
// every cbws_folder_iam_* resource.
//
// The calls go to the folders service, which checks the caller's permission on
// the folder before handing the write to IAM, the same way projects does for a
// project's policy. A binding here reaches every folder and project inside the
// folder.
type folderPolicyUpdater struct {
	config *Config
	folder string
}

func (u folderPolicyUpdater) GetPolicy(ctx context.Context) (*policypb.Policy, error) {
	return u.config.clientProjects.GetFolderIAMPolicy(ctx, u.folder)
}

func (u folderPolicyUpdater) SetPolicy(ctx context.Context, policy *policypb.Policy) error {
	_, err := u.config.clientProjects.SetFolderIAMPolicy(ctx, u.folder, policy)

	return err
}

func (u folderPolicyUpdater) MutexKey() string {
	return "iam-policy/" + folderPolicyID(u.folder)
}

func (u folderPolicyUpdater) DescribeResource() string {
	return fmt.Sprintf("folder %q", folderPolicyID(u.folder))
}

// folderPolicyID is the Terraform ID of a folder's policy, which is the
// folder's own resource name, as for a project's.
func folderPolicyID(folder string) string {
	return "folders/" + folder
}

// parseFolderPolicyID recovers the folder's id from a Terraform ID, and is what
// makes an import of `folders/{folder}` work.
func parseFolderPolicyID(id string) (string, error) {
	split := strings.Split(id, "/")

	if len(split) != 2 || split[0] != "folders" || split[1] == "" {
		return "", status.Error(codes.InvalidArgument, "id should be in format of folders/{folder}")
	}

	return split[1], nil
}

// folderIAMParent plugs the folder into the generated sliced tiers. The folder
// is named by its resource name rather than its bare id, so that
// `cbws_folder.example.name` can be passed as is.
func folderIAMParent() iamParent {
	return iamParent{
		kind:     "folder",
		typeName: "folder",

		schema: map[string]*schema.Schema{
			"folder": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRegexp(`^folders/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`),
				// Shared by all three tiers, so the wording has to fit a whole
				// policy, a single role and a single member alike.
				Description: "The folder whose IAM policy this resource manages, `folders/{folder}`, " +
					"such as `cbws_folder.example.name`. Every folder and project inside it inherits " +
					"the policy. Changing this moves the declaration to the new folder and leaves the " +
					"old folder's policy as it stands.",
			},
		},

		name: func(d *schema.ResourceData, _ *Config) (string, error) {
			return d.Get("folder").(string), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			if _, err := parseFolderPolicyID(name); err != nil {
				return err
			}

			return d.Set("folder", name)
		},

		validateName: func(name string) error {
			_, err := parseFolderPolicyID(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			// As for a project: a malformed name here is a provider bug, kept
			// visible as a failed request rather than a write elsewhere.
			folder := name
			if parsed, err := parseFolderPolicyID(name); err == nil {
				folder = parsed
			}

			return folderPolicyUpdater{config: config, folder: folder}
		},
	}
}

// resourceFolderIAMPolicy returns a *schema.Resource that declares a folder's
// whole IAM policy, generated as the project's is.
func resourceFolderIAMPolicy() *schema.Resource {
	return iamPolicyResource(folderIAMParent(), folderIAMPolicyDescription)
}

const folderIAMPolicyDescription = "The complete IAM policy of a folder, declaring every role " +
	"binding on it. This is authoritative: applying it replaces the folder's existing policy, " +
	"including bindings made outside Terraform. Every folder and project inside the folder " +
	"inherits these bindings, so destroying it removes access from everything below the folder " +
	"that depended on them. Because it declares the whole policy, it must not be combined with " +
	"any resource that manages part of the same folder's policy, or the two will fight over what " +
	"the policy should say."
