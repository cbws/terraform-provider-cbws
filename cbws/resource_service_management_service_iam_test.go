package cbws

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the service definition IAM trio.
//
// # What these are for
//
// A service's policy is how a producer delegates its own service: who may
// administer the definition, and which principals may bind the service into
// their projects. It does not go through IAM's own surface but through Service
// Management's proxy, which checks the caller's permission on the named service
// before it forwards the call to IAM.
//
// # No sweeper
//
// A policy is not an object of its own. It belongs to the definition and goes
// away with it, and the ServiceManagementService sweeper already covers those.
//
// # What these need beyond the usual
//
// The acceptance identity has to hold Service/setIAMPolicy and
// Service/getIAMPolicy on the definitions it creates. It gets them the same way
// it gets them on a service account: creating the definition parents its IAM
// resource to the producer project, so a grant on that project reaches the
// service. It also needs Service/create on that project, which is what the
// service-registrar role holds, and servicemanagement.cbws.xyz enabled on it.

const (
	// testServiceConsumerRole lets a project bind the service, which is the
	// per-service grant the whole registry exists to express.
	testServiceConsumerRole = "services/servicemanagement.cbws.xyz/roles/service-consumer"

	// testServicePermissionCheckRole is the second role, so the whole-policy
	// case declares two bindings rather than one.
	testServicePermissionCheckRole = "services/servicemanagement.cbws.xyz/roles/service-permission-check"
)

// TestAccSMServiceIAMMember_create covers the non-authoritative tier: one
// principal, one role, nothing said about anyone else.
func TestAccSMServiceIAMMember_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	service := fmt.Sprintf("%s-%d.%s", testPrefix, randInt(t), testServiceDomain)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceManagementServiceIAM_member(service, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_member.acceptance", "service", service),
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_member.acceptance", "role", testServiceConsumerRole),
					resource.TestCheckResourceAttrSet("cbws_service_management_service_iam_member.acceptance", "member"),
				),
			},
			// The ID is space-separated and carries a resource name, a role
			// with slashes and a member with a colon and an at sign, so an
			// import is the only thing that proves it parses back apart.
			{
				ResourceName:      "cbws_service_management_service_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSMServiceIAMBinding_create covers the per-role tier: authoritative for
// one role, blind to the rest of the policy.
func TestAccSMServiceIAMBinding_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	service := fmt.Sprintf("%s-%d.%s", testPrefix, randInt(t), testServiceDomain)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	first := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	second := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceManagementServiceIAM_binding(service, pid, org, first, second, false),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_binding.acceptance", "members.#", "1"),
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_binding.acceptance", "description", "Terraform acceptance"),
				),
			},
			// Adding a member rewrites the binding rather than adding to it,
			// which is what "authoritative for one role" means and what the
			// read-modify-write cycle has to get right.
			{
				Config: testAccServiceManagementServiceIAM_binding(service, pid, org, first, second, true),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_service_management_service_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSMServiceIAMPolicy_create covers the authoritative tier, which
// replaces the whole policy.
//
// Safe on a definition this test created and nothing has enabled: the binding
// that makes destroying a real service's policy dangerous, service-controller
// for the service's own account, is not on a definition nobody serves yet.
func TestAccSMServiceIAMPolicy_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	service := fmt.Sprintf("%s-%d.%s", testPrefix, randInt(t), testServiceDomain)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceManagementServiceIAM_policy(service, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_policy.acceptance", "service", service),
					resource.TestCheckResourceAttr("cbws_service_management_service_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_service_management_service_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The fixtures all register a definition and mint the principals they grant to
// in a project of their own, so a run leaves nothing behind that another run
// could collide with.
func testAccServiceManagementServiceIAM_base(service, pid, org string, accounts ...string) string {
	config := fmt.Sprintf(`
resource "cbws_service_management_service" "acceptance" {
  service_name = "%s"
  title        = "Terraform acceptance"
}

resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "Terraform acceptance"
  organization = "%s"
}

resource "cbws_project_service" "iam" {
  project = cbws_project.acceptance.project
  service = "iam.cbws.xyz"
}
`, service, pid, org)

	for index, account := range accounts {
		config += fmt.Sprintf(`
resource "cbws_service_account" "grantee%d" {
  project    = cbws_project.acceptance.project
  account_id = "%s"

  depends_on = [cbws_project_service.iam]
}
`, index, account)
	}

	return config
}

func testAccServiceManagementServiceIAM_member(service, pid, org, grantee string) string {
	return testAccServiceManagementServiceIAM_base(service, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_service_management_service_iam_member" "acceptance" {
  service = cbws_service_management_service.acceptance.service_name
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.grantee0.email}"
}
`, testServiceConsumerRole)
}

func testAccServiceManagementServiceIAM_binding(service, pid, org, first, second string, both bool) string {
	members := "\"serviceAccount:${cbws_service_account.grantee0.email}\""
	if both {
		members += ", \"serviceAccount:${cbws_service_account.grantee1.email}\""
	}

	return testAccServiceManagementServiceIAM_base(service, pid, org, first, second) + fmt.Sprintf(`
resource "cbws_service_management_service_iam_binding" "acceptance" {
  service     = cbws_service_management_service.acceptance.service_name
  role        = "%s"
  description = "Terraform acceptance"
  members     = [%s]
}
`, testServiceConsumerRole, members)
}

func testAccServiceManagementServiceIAM_policy(service, pid, org, grantee string) string {
	return testAccServiceManagementServiceIAM_base(service, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_service_management_service_iam_policy" "acceptance" {
  service = cbws_service_management_service.acceptance.service_name

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }
}
`, testServiceConsumerRole, testServicePermissionCheckRole)
}
