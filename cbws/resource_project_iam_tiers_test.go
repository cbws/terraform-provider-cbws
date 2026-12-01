package cbws

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the sliced tiers.
//
// Unlike the whole-policy suite, these can run against the normal acceptance
// account, and the difference is the point of the tiers: they touch only the
// role they name. Every case below builds its own project, grants a role to a
// service account it also builds, and never goes near `roles/owner`, so the
// binding the project was created with, which is the account's own access,
// survives the whole run including the destroy.
//
// Two things are deliberately not covered here:
//
//   - The duplicate-role refusal. Producing a policy with one role bound twice
//     needs the whole-policy resource, and putting that in the same state is
//     both the mixing this documentation warns against and a destroy that
//     empties the policy, which this account cannot survive. It is covered by
//     unit tests instead, at every entry point, in iam_policy_bindings_test.go.
//   - A _member removing the last member of a role. The destroy does exactly
//     that on every run, so it is covered implicitly; what it cannot show is
//     the binding being deleted rather than written back empty, which is again
//     a unit test.

// testIAMRole is granted by the cases below. It is a real platform role rather
// than an invented one, because SetPolicy rejects a role it does not know, and
// deliberately not roles/owner, which is the role the acceptance account's own
// access to the project is made of.
const testIAMRole = "roles/tech-support"

func TestAccProjectIAMMember_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	account := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectIAMMember_one(pid, org, account),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_member.acceptance", "project", pid),
					resource.TestCheckResourceAttr("cbws_project_iam_member.acceptance", "role", testIAMRole),
					resource.TestCheckResourceAttrSet("cbws_project_iam_member.acceptance", "member"),
				),
			},
			// The ID is space-separated rather than a resource name, so an
			// import is the only thing that proves it parses back into the
			// attributes Read needs.
			{
				ResourceName:      "cbws_project_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The case the mutex exists for: several members of one role, in one state,
// applied in one run. Without serialising the read-modify-write cycles, each
// would read the policy before the others wrote and the last would win.
func TestAccProjectIAMMember_severalOnOneRole(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	account := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectIAMMember_several(pid, org, account),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_member.first", "role", testIAMRole),
					resource.TestCheckResourceAttr("cbws_project_iam_member.second", "role", testIAMRole),
					resource.TestCheckResourceAttr("cbws_project_iam_member.third", "role", testIAMRole),
				),
			},
		},
	})
}

func TestAccProjectIAMBinding_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	account := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectIAMBinding_one(pid, org, account),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_binding.acceptance", "role", testIAMRole),
					resource.TestCheckResourceAttr("cbws_project_iam_binding.acceptance", "members.#", "1"),
				),
			},
			// Members and description change in place, since only the project
			// and the role identify the binding.
			{
				Config: testAccProjectIAMBinding_described(pid, org, account),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_project_iam_binding.acceptance", "description", "Added by the acceptance suite"),
					resource.TestCheckResourceAttr("cbws_project_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_project_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// testAccProjectIAMFixtures builds the project and the service account every
// case grants a role to. The service account is what supplies a member string
// the platform will accept: IAM rejects a principal it does not know, so an
// invented one would fail at apply.
func testAccProjectIAMFixtures(pid, org, account string) string {
	return fmt.Sprintf(`
resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "Terraform Acceptance Tests"
  organization = "%s"
}

resource "cbws_project_service" "iam" {
  project = cbws_project.acceptance.project
  service = "iam.cbws.xyz"
}

resource "cbws_service_account" "acceptance" {
  depends_on = [cbws_project_service.iam]

  account_id = "%s"
  project    = cbws_project.acceptance.project
}
`, pid, org, account)
}

func testAccProjectIAMMember_one(pid, org, account string) string {
	return testAccProjectIAMFixtures(pid, org, account) + fmt.Sprintf(`
resource "cbws_project_iam_member" "acceptance" {
  project = cbws_project.acceptance.project
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.acceptance.email}"
}
`, testIAMRole)
}

func testAccProjectIAMMember_several(pid, org, account string) string {
	return testAccProjectIAMFixtures(pid, org, account) + fmt.Sprintf(`
resource "cbws_service_account" "second" {
  depends_on = [cbws_project_service.iam]

  account_id = "%s-2"
  project    = cbws_project.acceptance.project
}

resource "cbws_service_account" "third" {
  depends_on = [cbws_project_service.iam]

  account_id = "%s-3"
  project    = cbws_project.acceptance.project
}

resource "cbws_project_iam_member" "first" {
  project = cbws_project.acceptance.project
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.acceptance.email}"
}

resource "cbws_project_iam_member" "second" {
  project = cbws_project.acceptance.project
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.second.email}"
}

resource "cbws_project_iam_member" "third" {
  project = cbws_project.acceptance.project
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.third.email}"
}
`, account, account, testIAMRole, testIAMRole, testIAMRole)
}

func testAccProjectIAMBinding_one(pid, org, account string) string {
	return testAccProjectIAMFixtures(pid, org, account) + fmt.Sprintf(`
resource "cbws_project_iam_binding" "acceptance" {
  project = cbws_project.acceptance.project
  role    = "%s"
  members = ["serviceAccount:${cbws_service_account.acceptance.email}"]
}
`, testIAMRole)
}

func testAccProjectIAMBinding_described(pid, org, account string) string {
	return testAccProjectIAMFixtures(pid, org, account) + fmt.Sprintf(`
resource "cbws_service_account" "second" {
  depends_on = [cbws_project_service.iam]

  account_id = "%s-2"
  project    = cbws_project.acceptance.project
}

resource "cbws_project_iam_binding" "acceptance" {
  project     = cbws_project.acceptance.project
  role        = "%s"
  description = "Added by the acceptance suite"

  members = [
    "serviceAccount:${cbws_service_account.acceptance.email}",
    "serviceAccount:${cbws_service_account.second.email}",
  ]
}
`, account, testIAMRole)
}
