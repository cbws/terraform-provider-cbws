package cbws

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
)

// dataSourceProjectIAMAllowedPermissions answers "of these permissions, which
// do I hold on this project", using the TestPermissions RPC the Projects
// service already exposes.
//
// Two deliberate departures from the GCP equivalent.
//
// The name. GCP's nearest data source is `testable_permissions`, but that one
// answers a different question: which
// permissions *can* be set on a resource. This RPC returns the subset of the
// permissions you asked about that the caller is allowed, so "testable" would
// describe the wrong thing to anyone who knows the GCP one and nothing at all
// to anyone who does not.
//
// The scope. TestPermissions is a Projects RPC taking a project, and by the
// provider's naming rule, a read scoped to a concrete resource takes
// that resource's name rather than the generic `cbws_iam_` prefix. There is no
// generic public surface to hang a parentless version on: the public IAM
// service exposes no TestPermissions at all.
//
// Note what makes this unlike every other data source here: the answer depends
// on who is asking. Two operators planning the same configuration can get
// different results, so it belongs in a precondition or an output, not in
// anything that decides what gets created.
//
// # Permissions are named the other way round here
//
// TestPermissions takes a permission *reference*, `{service}/{Type}/{action}`,
// not a permission's resource name. The same permission is
// `compute.cbws.cloud/Machine/create` to this call and
// `services/compute.cbws.cloud/permissions/Machine.create` to GetPermission and
// to a role's permission list. Sending the resource name is an InvalidArgument
// that names every offending entry at once, which is a good error but an
// apply-time one, so validatePermissionReference catches it at plan time and
// the `cbws_iam_permission` data source exposes `reference` to convert between
// the two.
//
// A permission the platform has never heard of is a FailedPrecondition rather
// than an omission from the answer. That is deliberate on the server side and
// is what makes `allowed` unambiguous: anything missing from it is held by
// nobody, not misspelled.
//
// # It answers about this project and nothing else
//
// The subtle way to misread the result. A service is free to check a permission
// against whichever resource it is really about, and several do: compute checks
// `compute.cbws.cloud/Image/use` against the image's own resource name, and
// images live in another project. So
// asking about that permission here returns a confident negative for a
// principal who can use the image perfectly well, because the question asked
// was about the wrong resource.
//
// There is no generic form of this taking an arbitrary `//...` resource. That
// is the backchannel surface, which is producer-facing and not exposed here, so
// a permission checked against something other than a project cannot be
// preflighted at all today.
func dataSourceProjectIAMAllowedPermissions() *schema.Resource {
	return &schema.Resource{
		Description: "Reports which of the given permissions the caller holds **on a project**. The " +
			"answer depends on the credentials Terraform is running as, so two operators can get " +
			"different results for the same configuration: use it for preconditions, assertions " +
			"and debugging, not to decide what to create. It also answers only about the project " +
			"named, so a permission that its service checks against some other resource comes " +
			"back absent however much access the caller has. `compute.cbws.cloud/Image/use` is " +
			"the one to watch: compute checks it against the image, which usually lives in " +
			"another project entirely.",

		ReadContext: withDiag(dataSourceProjectIAMAllowedPermissionsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateProjectName(),
				Description:  "The project to test against. Defaults to the provider's `project`.",
			},
			"permissions": {
				Type:     schema.TypeSet,
				Required: true,
				MinItems: 1,
				Elem: &schema.Schema{
					Type:         schema.TypeString,
					ValidateFunc: validatePermissionReference(),
				},
				Description: "The permissions to ask about, each written as a permission " +
					"reference, `{service}/{Type}/{action}`, for example " +
					"`compute.cbws.cloud/Machine/create`. Note that this is not the same spelling " +
					"as a permission's resource name, " +
					"`services/compute.cbws.cloud/permissions/Machine.create`, which is what " +
					"`cbws_iam_permission` takes and what a role lists; that data source's " +
					"`reference` attribute converts one to the other. Wildcards are refused, and " +
					"asking about a permission that does not exist is an error rather than a " +
					"negative answer.",
			},
			"allowed": {
				Type:     schema.TypeSet,
				Computed: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
				Description: "The subset of `permissions` the caller holds, spelled as they were " +
					"asked about. A permission missing from this set is one the caller does not " +
					"hold: it cannot be one that does not exist, because that is reported as an " +
					"error instead.",
			},
		},
	}
}

func dataSourceProjectIAMAllowedPermissionsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	// Reached through the underlying client because the SDK wraps GetIAMPolicy
	// and SetIAMPolicy but not TestPermissions.
	response, err := config.clientProjects.UnderlyingClient().TestPermissions(ctx, &policypb.TestPermissionsRequest{
		Resource:    projectPolicyID(project),
		Permissions: expandStringSet(d.Get("permissions").(*schema.Set)),
	})
	if err != nil {
		return err
	}

	d.SetId(projectPolicyID(project))

	if err := d.Set("project", project); err != nil {
		return err
	}

	return d.Set("allowed", response.GetPermissions())
}
