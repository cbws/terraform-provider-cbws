package cbws

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the cbws_project data source.
//
// It creates nothing, so there is no sweeper and nothing to leak. What it proves
// is the part the unit tests cannot: that the projects client reaches
// GetProject, that the four fields of the message land on the four attributes,
// that an empty block really does resolve to the provider's project, and that a
// project the run cannot read fails the plan rather than the apply.
//
// The subject is the project the suite is already configured against, because a
// data source has nothing to build and so nothing else to read.

// TestAccProjectDataSource_byProject reads the configured project by name.
func TestAccProjectDataSource_byProject(t *testing.T) {
	t.Parallel()

	project := getTestProjectFromEnv()
	name := fmt.Sprintf("projects/%s", project)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectDataSource_byProject(project),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_project.acceptance", "project", project),
					resource.TestCheckResourceAttr(
						"data.cbws_project.acceptance", "name", name),
					// The ID is the resource name, matching cbws_project, so
					// the two are interchangeable wherever one is referenced.
					resource.TestCheckResourceAttr(
						"data.cbws_project.acceptance", "id", name),
					// Both UUIDs are assigned by the platform, so their values
					// are not the suite's to pin; their shape is. An empty one
					// would mean the attribute was never filled in.
					resource.TestMatchResourceAttr(
						"data.cbws_project.acceptance", "unique_id",
						regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)),
					// Bare, without the organizations/ prefix: that is the form
					// cbws_project.organization and the provider argument take,
					// and the split is the one thing the read does to the
					// message rather than handing it on.
					resource.TestMatchResourceAttr(
						"data.cbws_project.acceptance", "organization",
						regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)),
				),
			},
		},
	})
}

// TestAccProjectDataSource_defaultsToTheProviderProject is the decision this
// data source makes differently from cbws_compute_image and
// cbws_compute_machine_type, so it is checked against the live service rather
// than only against the schema: an empty block reads the project the provider is
// configured with.
func TestAccProjectDataSource_defaultsToTheProviderProject(t *testing.T) {
	t.Parallel()

	project := getTestProjectFromEnv()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectDataSource_current(),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_project.current", "project", project),
					resource.TestCheckResourceAttr(
						"data.cbws_project.current", "name", fmt.Sprintf("projects/%s", project)),
				),
			},
		},
	})
}

// TestAccProjectDataSource_unreadable is the case the whole feature is for. A
// project the run cannot read has to stop the plan, so the step expects an error
// and never reaches an apply.
//
// The pattern accepts either refusal on purpose, because the platform answers
// both and which one arrives is not the provider's to decide. GetProject checks
// projects.cbws.xyz/Project/get on //projects.cbws.xyz/projects/{project} before
// it looks the project up, and a name that matches no project carries no policy
// and has no organization to inherit one from, so an unclaimed name is denied
// rather than reported missing. NotFound is what a caller who somehow holds the
// permission anyway would see. The project name is matched in either case: that
// is what has to reach the reader, and it is what a refusal rewritten into
// something generic would lose.
//
// The two branches are spelled separately because the name falls on opposite
// sides of the wording: a denial names the resource last, after "denied on",
// while the provider's own not-found message names the project first.
// Whitespace is matched loosely because Terraform wraps a diagnostic across
// lines.
func TestAccProjectDataSource_unreadable(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectDataSource_byProject("tf-test-no-such-project"),
				ExpectError: regexp.MustCompile(
					`(?s)(denied\s+on\s+\S*tf-test-no-such-project` +
						`|tf-test-no-such-project.*could\s+not\s+be\s+found)`),
			},
		},
	})
}

func testAccProjectDataSource_byProject(project string) string {
	return fmt.Sprintf(`
data "cbws_project" "acceptance" {
  project = "%s"
}
`, project)
}

func testAccProjectDataSource_current() string {
	return `
data "cbws_project" "current" {}
`
}
