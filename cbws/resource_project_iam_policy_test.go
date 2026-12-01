package cbws

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// testIAMMemberEnvVar names the principal the acceptance policies grant owner
// to. It has to be the identity the tests themselves run as: the policy is
// authoritative, so applying it replaces the binding the project was created
// with, and a policy that does not name the caller would take away its own
// ability to read the policy back, let alone destroy the project afterwards.
//
// There is no way to derive it from the credentials yet. A `cbws_iam_caller`
// style data source would remove the need for this, and is worth having for
// that reason alone.
//
// # Do not set this against the current test account
//
// The suite cannot run safely yet, and the reason is a property of the account
// rather than of the tests. CBWS policies inherit from the organization, but
// the acceptance account deliberately holds only createProject there: that is
// what makes it owner of the projects it creates without giving it read access
// to every other project in the organization. So it has no inherited access to
// fall back on, and the final destroy, which empties the policy before deleting
// the project, takes away the access needed to delete the project. The run
// would end with a tf-test project that neither the test nor the sweeper can
// remove.
//
// Moving the acceptance estate to a dedicated organization is what unblocks
// this: in an organization containing nothing else, the account can
// hold owner at the organization without that meaning anything about real
// projects, and the inherited access survives the destroy.
//
// Until then this variable is left unset, every case below skips, and the CI
// job is a deliberate no-op rather than coverage.
const testIAMMemberEnvVar = "CBWS_TEST_IAM_MEMBER"

// getTestIAMMemberFromEnv skips the suite when the member is not configured,
// the same way getTestOrgFromEnv does for the organization.
func getTestIAMMemberFromEnv(t *testing.T) string {
	skipIfEnvNotSet(t, testIAMMemberEnvVar)

	return os.Getenv(testIAMMemberEnvVar)
}

// No sweeper. A policy is not an object of its own: it belongs to a project and
// goes away with it, so the Project sweeper already covers everything this
// suite can leave behind.

// TestAccProjectIAMPolicy_create walks the whole-policy tier through the cases
// the sliced tiers cannot do, against a project the test creates itself so that
// nothing it rewrites was anybody else's.
//
// Skipped until then, for the reason testIAMMemberEnvVar gives: the
// destroy at the end empties the policy and only then deletes the project, and
// the current acceptance account has no inherited access to survive that.
func TestAccProjectIAMPolicy_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	member := getTestIAMMemberFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			// One binding, replacing whatever the project was created with.
			{
				Config: testAccProjectIAMPolicy_single(pid, org, member),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_policy.acceptance", "id", fmt.Sprintf("projects/%s", pid)),
					resource.TestCheckResourceAttr("cbws_project_iam_policy.acceptance", "project", pid),
					resource.TestCheckResourceAttr("cbws_project_iam_policy.acceptance", "binding.#", "1"),
				),
			},
			// A second binding is an in-place update rather than a
			// replacement, since only `project` is ForceNew.
			{
				Config: testAccProjectIAMPolicy_twoRoles(pid, org, member),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			// The case that only this tier can express: one role bound twice,
			// told apart by its description. IAM allows it and production
			// policies use it, so a round trip that collapses the two into one
			// would make those policies unmanageable.
			{
				Config: testAccProjectIAMPolicy_duplicateRole(pid, org, member),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			// Re-importing what was just applied is what catches Read and the
			// configuration disagreeing about the policy, which would otherwise
			// show up as a permanent diff on somebody else's plan.
			{
				ResourceName:      "cbws_project_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccProjectIAMPolicy_project(pid, org string) string {
	return fmt.Sprintf(`
resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "Terraform Acceptance Tests"
  organization = "%s"
}
`, pid, org)
}

func testAccProjectIAMPolicy_single(pid, org, member string) string {
	return testAccProjectIAMPolicy_project(pid, org) + fmt.Sprintf(`
resource "cbws_project_iam_policy" "acceptance" {
  project = cbws_project.acceptance.project

  binding {
    role    = "roles/owner"
    members = ["%s"]
  }
}
`, member)
}

func testAccProjectIAMPolicy_twoRoles(pid, org, member string) string {
	return testAccProjectIAMPolicy_project(pid, org) + fmt.Sprintf(`
resource "cbws_project_iam_policy" "acceptance" {
  project = cbws_project.acceptance.project

  binding {
    role    = "roles/owner"
    members = ["%s"]
  }

  binding {
    role        = "roles/tech-support"
    description = "Added by the acceptance suite"
    members     = ["%s"]
  }
}
`, member, member)
}

func testAccProjectIAMPolicy_duplicateRole(pid, org, member string) string {
	return testAccProjectIAMPolicy_project(pid, org) + fmt.Sprintf(`
resource "cbws_project_iam_policy" "acceptance" {
  project = cbws_project.acceptance.project

  binding {
    role        = "roles/owner"
    description = "The first of two bindings for one role"
    members     = ["%s"]
  }

  binding {
    role        = "roles/owner"
    description = "The second of two bindings for one role"
    members     = ["%s"]
  }
}
`, member, member)
}
