package cbws

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the service account IAM trio, and the first coverage
// of the whole-policy tier anywhere.
//
// # Why this suite can do what the project one cannot
//
// cbws_project_iam_policy has no acceptance suite because destroying it empties
// the project's policy, and the acceptance account reaches its own test project
// only through that policy, so the destroy takes away the access needed to
// delete the project.
//
// A service account's policy is a different thing entirely. It says who may act
// on the account; it is not how anyone reaches the account. Deleting the
// account is authorized by the project's policy, which this never touches, so
// emptying an account's policy on destroy costs nothing and locks nobody out.
// That makes the authoritative tier testable here, including the duplicate-role
// round trip that only this tier can express.
//
// # No sweeper
//
// A policy is not an object of its own. It belongs to the account, goes away
// with it, and the ServiceAccount sweeper already covers the accounts.
//
// # What these need beyond the usual
//
// The project must have iam.cbws.xyz enabled before an account can exist in it,
// which the fixtures do. The caller must also hold
// iam.cbws.xyz/ServiceAccount/setIAMPolicy on the account, which it has through
// roles/owner on the project it created, inherited down to the account because
// CreateServiceAccount registers the parent link. Those two permissions were
// only created in production recently; before that both RPCs answered
// FailedPrecondition for everyone.

const (
	// testServiceAccountRole is impersonation: the right to mint a token for
	// the account and so to act as it. It is the reason an account carries a
	// policy at all, and it is a real role rather than an invented one.
	testServiceAccountRole = "services/iam.cbws.xyz/roles/service-account-token-generate"

	// testServiceAccountPolicyRole is the right to decide who else may. Used
	// as the second binding, so the whole-policy case declares two roles.
	testServiceAccountPolicyRole = "services/iam.cbws.xyz/roles/service-account-policy-admin"
)

// TestAccServiceAccountIAMMember_create covers the non-authoritative tier: one
// principal, one role, nothing said about anyone else.
func TestAccServiceAccountIAMMember_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	subject := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceAccountIAM_member(pid, org, subject, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_account_iam_member.acceptance", "role", testServiceAccountRole),
					resource.TestCheckResourceAttrPair(
						"cbws_service_account_iam_member.acceptance", "service_account_id",
						"cbws_service_account.subject", "name",
					),
					resource.TestCheckResourceAttrSet("cbws_service_account_iam_member.acceptance", "member"),
				),
			},
			// The ID is space-separated and carries a resource name, a role
			// with slashes and a member with a colon and an at sign, so an
			// import is the only thing that proves it parses back apart.
			{
				ResourceName:      "cbws_service_account_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccServiceAccountIAMBinding_create covers the per-role tier, including
// the in-place update that only it has: members and description change without
// replacing the resource, because the account and the role are what identify
// it.
func TestAccServiceAccountIAMBinding_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	subject := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	second := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceAccountIAM_binding(pid, org, subject, grantee, second),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_account_iam_binding.acceptance", "role", testServiceAccountRole),
					resource.TestCheckResourceAttr("cbws_service_account_iam_binding.acceptance", "members.#", "1"),
				),
			},
			{
				Config: testAccServiceAccountIAM_bindingUpdated(pid, org, subject, grantee, second),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_account_iam_binding.acceptance", "description", "Added by the acceptance suite"),
					resource.TestCheckResourceAttr("cbws_service_account_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_service_account_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccServiceAccountIAMPolicy_create covers the authoritative tier, which
// had no acceptance coverage at all until this suite.
//
// The second step is the case that matters most: a policy carrying two
// bindings for one role, which IAM allows and production policies use, and
// which the sliced tiers refuse precisely because they cannot represent it.
// Applying it and then planning clean is the assertion that matters, because a
// round trip that collapsed the two into one would leave such a policy
// unmanageable.
func TestAccServiceAccountIAMPolicy_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	subject := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	second := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceAccountIAM_policy(pid, org, subject, grantee, second),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(
						"cbws_service_account_iam_policy.acceptance", "id",
						"cbws_service_account.subject", "name",
					),
					resource.TestCheckResourceAttr("cbws_service_account_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			{
				Config: testAccServiceAccountIAM_policyDuplicateRole(pid, org, subject, grantee, second),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_account_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_service_account_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// testAccServiceAccountIAM_fixtures builds what every case needs: a project
// with iam.cbws.xyz enabled, the account whose policy is under test, and two
// more accounts to grant roles to.
//
// The members are service accounts the suite creates rather than a principal
// passed in by the environment, so this needs nothing beyond CBWS_ORG. IAM
// rejects a member it does not know, so an invented one would fail at apply.
func testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, second string) string {
	config := fmt.Sprintf(`
resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "Terraform Acceptance Tests"
  organization = "%s"
}

resource "cbws_project_service" "iam" {
  project = cbws_project.acceptance.project
  service = "iam.cbws.xyz"
}

resource "cbws_service_account" "subject" {
  depends_on = [cbws_project_service.iam]

  project    = cbws_project.acceptance.project
  account_id = "%s"
}

resource "cbws_service_account" "grantee" {
  depends_on = [cbws_project_service.iam]

  project    = cbws_project.acceptance.project
  account_id = "%s"
}
`, pid, org, subject, grantee)

	if second == "" {
		return config
	}

	return config + fmt.Sprintf(`
resource "cbws_service_account" "second" {
  depends_on = [cbws_project_service.iam]

  project    = cbws_project.acceptance.project
  account_id = "%s"
}
`, second)
}

func testAccServiceAccountIAM_member(pid, org, subject, grantee string) string {
	return testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, "") + fmt.Sprintf(`
resource "cbws_service_account_iam_member" "acceptance" {
  service_account_id = cbws_service_account.subject.name
  role               = "%s"
  member             = "serviceAccount:${cbws_service_account.grantee.email}"
}
`, testServiceAccountRole)
}

func testAccServiceAccountIAM_binding(pid, org, subject, grantee, second string) string {
	return testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, second) + fmt.Sprintf(`
resource "cbws_service_account_iam_binding" "acceptance" {
  service_account_id = cbws_service_account.subject.name
  role               = "%s"

  members = ["serviceAccount:${cbws_service_account.grantee.email}"]
}
`, testServiceAccountRole)
}

func testAccServiceAccountIAM_bindingUpdated(pid, org, subject, grantee, second string) string {
	return testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, second) + fmt.Sprintf(`
resource "cbws_service_account_iam_binding" "acceptance" {
  service_account_id = cbws_service_account.subject.name
  role               = "%s"
  description        = "Added by the acceptance suite"

  members = [
    "serviceAccount:${cbws_service_account.grantee.email}",
    "serviceAccount:${cbws_service_account.second.email}",
  ]
}
`, testServiceAccountRole)
}

func testAccServiceAccountIAM_policy(pid, org, subject, grantee, second string) string {
	return testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, second) + fmt.Sprintf(`
resource "cbws_service_account_iam_policy" "acceptance" {
  service_account_id = cbws_service_account.subject.name

  binding {
    role        = "%s"
    description = "Who may run as this account"
    members     = ["serviceAccount:${cbws_service_account.grantee.email}"]
  }

  binding {
    role        = "%s"
    description = "Who may change who runs as it"
    members     = ["serviceAccount:${cbws_service_account.second.email}"]
  }
}
`, testServiceAccountRole, testServiceAccountPolicyRole)
}

func testAccServiceAccountIAM_policyDuplicateRole(pid, org, subject, grantee, second string) string {
	return testAccServiceAccountIAM_fixtures(pid, org, subject, grantee, second) + fmt.Sprintf(`
resource "cbws_service_account_iam_policy" "acceptance" {
  service_account_id = cbws_service_account.subject.name

  binding {
    role        = "%s"
    description = "The first of two bindings for one role"
    members     = ["serviceAccount:${cbws_service_account.grantee.email}"]
  }

  binding {
    role        = "%s"
    description = "The second of two bindings for one role"
    members     = ["serviceAccount:${cbws_service_account.second.email}"]
  }
}
`, testServiceAccountRole, testServiceAccountRole)
}
