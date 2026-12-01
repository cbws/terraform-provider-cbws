package cbws

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// dataSourceProject reads one project, so that a configuration can refer to a
// project it does not create.
//
// A project that another root module built, that the panel created, or that
// predates the provider entirely can only be referred to as a literal
// `projects/{project}` string today, and the organization and unique id the
// platform assigned to it are out of reach altogether. Reading the project
// resolves the reference at plan time and puts both where a configuration can
// use them.
func dataSourceProject() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a CBWS project, so that a configuration can refer to a project it " +
			"does not manage and fail at plan time if it cannot read one. With no arguments it " +
			"reads the provider's own `project`, which is the usual way to ask which project a " +
			"configuration is operating in.\n\n" +
			"A project that does not exist and a project the caller may not see are the same " +
			"answer here: the platform checks `projects.cbws.xyz/Project/get` on " +
			"`//projects.cbws.xyz/projects/{project}` before it looks the project up, and a name " +
			"that matches no project carries no policy and has no organization to inherit one " +
			"from, so both come back as `PermissionDenied`. That code is relayed unchanged rather " +
			"than reworded as a missing project, because a caller who reads it as a typo would be " +
			"looking in the wrong place: check the grant as well as the spelling. `NotFound` is " +
			"the narrower answer and means the name really is unclaimed.",

		ReadContext: withDiag(dataSourceProjectRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			// Defaulted from the provider's `project` through getProject, which
			// the compute image and machine type data sources deliberately do
			// not do. The reasoning there does not carry over: an image or a
			// machine size belongs to whichever project published it, so the
			// ambient project would resolve a name nobody meant. A project *is*
			// the ambient concept, the provider already carries one, and every
			// managed resource in this provider falls back to it, so a data
			// source that refused to would be the odd one out and would make
			// `data "cbws_project" "current" {}` impossible to write.
			//
			// The full `projects/{project}` name is not accepted as a second
			// input the way `name` is on the compute data sources. Those pair
			// it with ExactlyOneOf, which requires one of the two to be set in
			// the configuration, and that is exactly what an empty block has to
			// be allowed to leave out here.
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				// No validateProjectName here, unlike cbws_project. That
				// validator encodes the rules for a name being created;
				// this data source reads names that already exist, including
				// any the platform accepted under looser rules than it applies
				// today, and refusing to read one the API would happily serve
				// is the one failure a lookup must not have. The assembled
				// resource name is parsed instead, which is what rejects an
				// empty value or one carrying a slash.
				Description: "The short name of the project to read, for example `my-project`. " +
					"Defaults to the provider's `project`.",
			},
			"name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the project, `projects/{project}`.",
			},
			"display_name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The human-readable name of the project. Empty for a project that " +
					"was never given one.",
			},
			"organization": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The UUID of the organization that owns the project, without the " +
					"`organizations/` prefix, which is the form `cbws_project.organization` and " +
					"the provider's `organization` both take.",
			},
			"unique_id": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The UUID the platform assigned to the project.",
			},
		},
	}
}

// projectResourceName renders a project's resource name from its short name.
func projectResourceName(project string) string {
	return fmt.Sprintf("projects/%s", project)
}

// parseProjectName splits a project's resource name into the short name
// beneath it.
//
// The collection segment is matched literally rather than the segments merely
// counted, so a two-segment name of some other collection is refused instead of
// being taken apart into a short name that means nothing. An empty short name is
// refused too: the platform rejects `projects/` as a permission failure on a
// resource nobody owns, which reports a malformed request as though the caller's
// grants were at fault.
func parseProjectName(name string) (project string, err error) {
	split := strings.Split(name, "/")

	if len(split) != 2 || split[0] != "projects" || split[1] == "" {
		return "", status.Error(codes.InvalidArgument,
			"name should be in format of projects/{project}")
	}

	return split[1], nil
}

// parseOrganizationName splits an organization's resource name into the id
// beneath it, on the same terms as parseProjectName.
//
// The project resource reaches for this segment with an unguarded index, which
// panics on anything the service did not spell as expected. A data source that
// exists to make a project readable should say what it got instead.
func parseOrganizationName(name string) (organization string, err error) {
	split := strings.Split(name, "/")

	if len(split) != 2 || split[0] != "organizations" || split[1] == "" {
		return "", status.Error(codes.InvalidArgument,
			"name should be in format of organizations/{organization}")
	}

	return split[1], nil
}

func dataSourceProjectRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	// Parsing what was just assembled is what rejects a short name carrying a
	// slash or resolving to nothing: either one changes the segment count.
	// Worth doing on the way out rather than leaving to the API, because the
	// provider-level `project` getProject can return is not run through any
	// schema validator.
	name := projectResourceName(project)
	if _, err := parseProjectName(name); err != nil {
		return err
	}

	// No ReadMask. GetProjectRequest carries a name and nothing else, so there
	// is no mask to send and every field of the message comes back.
	p, err := config.clientProjects.GetProject(ctx, project)
	if err != nil {
		// The opposite of what the managed resource does with the same code. A
		// resource reads NotFound as drift and clears its ID; a data source has
		// no state to reconcile, and every reference to it is a reference to
		// something it could not read, so it has to fail the plan.
		//
		// Only NotFound is reworded, and it is the rarer of the two refusals a
		// missing project can produce. The permission check runs ahead of the
		// lookup, so an unclaimed name is denied rather than reported missing,
		// and a project the caller may not see is denied identically. Rewriting
		// a denial as "could not be found" would send a reader to check their
		// spelling when their grant is what is missing, so the code is left to
		// reach them.
		if isNotFound(err) {
			return fmt.Errorf("project %s could not be found: %w", name, err)
		}

		return err
	}

	// The name comes back off the message rather than from what was sent, and
	// the short name is split out of that, so the ID and the attributes can
	// only ever describe the project that was actually read.
	returnedName := p.GetName()

	returnedProject, err := parseProjectName(returnedName)
	if err != nil {
		return fmt.Errorf("project %s came back named %q: %w", name, returnedName, err)
	}

	organization, err := parseOrganizationName(p.GetOrganization())
	if err != nil {
		return fmt.Errorf("project %s came back in organization %q: %w", returnedName, p.GetOrganization(), err)
	}

	d.SetId(returnedName)

	if err := d.Set("name", returnedName); err != nil {
		return err
	}
	if err := d.Set("project", returnedProject); err != nil {
		return err
	}
	if err := d.Set("display_name", p.GetDisplayName()); err != nil {
		return err
	}
	if err := d.Set("organization", organization); err != nil {
		return err
	}

	return d.Set("unique_id", p.GetUniqueId())
}
