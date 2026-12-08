package cbws

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// Acceptance coverage for a service's *global* IAM policy, the second of the
// two policies a service has.
//
// # Why this suite exists separately
//
// The definition policy governs the registry entry. This one is inherited by
// every resource the service owns, in every consumer's project. They are
// reached through one proxy and their resources differ by a `/globalPolicy`
// suffix, so the failure this suite is built to catch is not a broken write but
// a write that lands on the wrong policy and succeeds. See
// TestAccSMServiceGlobalIAM_policiesStayApart, which is the case that would
// notice.
//
// # What these need beyond the usual
//
// Everything the definition suite needs, plus
// `services/servicemanagement.cbws.xyz/roles/service-global-policy-admin` on
// the producer project: the global policy is checked with
// Service/getGlobalIAMPolicy and Service/setGlobalIAMPolicy, which
// service-registrar deliberately does not hold. Holding one policy's permission
// says nothing about the other's, which is the point of them being separate.
//
// Nothing here binds `allUsers`. That needs Service/exposePublicly on
// servicemanagement.cbws.xyz's own service resource, which the `service-publisher`
// role grants and no test identity holds, and it would be a grant to every
// principal on the platform even on a test service. The gate is covered by the
// resource documentation instead.

// TestAccSMServiceGlobalIAMMember_create covers the non-authoritative tier.
func TestAccSMServiceGlobalIAMMember_create(t *testing.T) {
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
				Config: testAccServiceManagementServiceGlobalIAM_member(service, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_member.acceptance", "service", service),
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_member.acceptance", "role", testServicePermissionCheckRole),
					resource.TestCheckResourceAttrSet("cbws_service_management_service_global_iam_member.acceptance", "member"),
				),
			},
			// The ID carries the `/globalPolicy` resource, a role with slashes
			// and a member with a colon and an at sign, space-separated. An
			// import is the only thing that proves it parses back apart into
			// the *global* policy rather than the definition's.
			{
				ResourceName:      "cbws_service_management_service_global_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSMServiceGlobalIAMBinding_create covers the per-role tier.
func TestAccSMServiceGlobalIAMBinding_create(t *testing.T) {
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
				Config: testAccServiceManagementServiceGlobalIAM_binding(service, pid, org, first, second, false),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_binding.acceptance", "members.#", "1"),
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_binding.acceptance", "description", "Terraform acceptance"),
				),
			},
			{
				Config: testAccServiceManagementServiceGlobalIAM_binding(service, pid, org, first, second, true),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_service_management_service_global_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSMServiceGlobalIAMPolicy_create covers the authoritative tier.
//
// Safe only because the service is one this test registered and nothing has
// enabled: on a real service this resource replaces a policy every consumer of
// that service is relying on.
func TestAccSMServiceGlobalIAMPolicy_create(t *testing.T) {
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
				Config: testAccServiceManagementServiceGlobalIAM_policy(service, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_policy.acceptance", "service", service),
					resource.TestCheckResourceAttr("cbws_service_management_service_global_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			// The adoption path this resource exists for: import, and then an
			// empty plan is what says the state matches what IAM holds. An
			// apply would adopt and correct in the same step, so the import is
			// the only place a hand-made policy can be checked before it is
			// overwritten.
			{
				ResourceName:      "cbws_service_management_service_global_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSMServiceGlobalIAM_policiesStayApart is the case this suite is for.
//
// One configuration grants one role on the definition policy and a different
// role on the global policy of the same service, and then both policies are
// read back from the API. A resource that built the wrong resource name would
// pass every attribute check above, because the state it writes is its own
// configuration; only reading both policies can tell where the binding landed.
func TestAccSMServiceGlobalIAM_policiesStayApart(t *testing.T) {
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
				Config: testAccServiceManagementServiceGlobalIAM_bothPolicies(service, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					// The definition policy carries the binding role and not
					// the global one...
					testAccCheckServicePolicyRoles(service, false,
						[]string{testServiceConsumerRole},
						[]string{testServicePermissionCheckRole}),
					// ...and the global policy the other way round.
					testAccCheckServicePolicyRoles(service, true,
						[]string{testServicePermissionCheckRole},
						[]string{testServiceConsumerRole}),
				),
			},
		},
	})
}

// testAccCheckServicePolicyRoles reads one of a service's two policies and
// asserts which roles it does and does not bind.
func testAccCheckServicePolicyRoles(serviceName string, global bool, present, absent []string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		config := testAccProvider.Meta().(*Config)

		resourceName := service_management.ResourceName(serviceName)
		label := "definition"
		if global {
			resourceName = service_management.GlobalPolicyResourceName(serviceName)
			label = "global"
		}

		policy, err := config.clientServiceManagement.GetPolicy(context.Background(), resourceName)
		if err != nil {
			return fmt.Errorf("could not read the %s policy of %s: %w", label, serviceName, err)
		}

		bound := boundRoles(policy)

		for _, role := range present {
			if !slices.Contains(bound, role) {
				return fmt.Errorf("the %s policy of %s does not bind %s, so the grant landed somewhere else; it binds %v",
					label, serviceName, role, bound)
			}
		}
		for _, role := range absent {
			if slices.Contains(bound, role) {
				return fmt.Errorf("the %s policy of %s binds %s, which belongs to the other policy, so a write landed on the wrong one",
					label, serviceName, role)
			}
		}

		return nil
	}
}

func boundRoles(policy *policypb.Policy) []string {
	roles := make([]string, 0, len(policy.GetBindings()))
	for _, binding := range policy.GetBindings() {
		roles = append(roles, binding.GetRole())
	}

	return roles
}

func testAccServiceManagementServiceGlobalIAM_member(service, pid, org, grantee string) string {
	return testAccServiceManagementServiceIAM_base(service, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_service_management_service_global_iam_member" "acceptance" {
  service = cbws_service_management_service.acceptance.service_name
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.grantee0.email}"
}
`, testServicePermissionCheckRole)
}

func testAccServiceManagementServiceGlobalIAM_binding(service, pid, org, first, second string, both bool) string {
	members := "\"serviceAccount:${cbws_service_account.grantee0.email}\""
	if both {
		members += ", \"serviceAccount:${cbws_service_account.grantee1.email}\""
	}

	return testAccServiceManagementServiceIAM_base(service, pid, org, first, second) + fmt.Sprintf(`
resource "cbws_service_management_service_global_iam_binding" "acceptance" {
  service     = cbws_service_management_service.acceptance.service_name
  role        = "%s"
  description = "Terraform acceptance"
  members     = [%s]
}
`, testServicePermissionCheckRole, members)
}

func testAccServiceManagementServiceGlobalIAM_policy(service, pid, org, grantee string) string {
	return testAccServiceManagementServiceIAM_base(service, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_service_management_service_global_iam_policy" "acceptance" {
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
`, testServicePermissionCheckRole, testServiceConsumerRole)
}

// One service, both policies, a different role in each, so that a binding
// landing on the wrong policy is visible as the wrong role in the wrong place
// rather than as two identical policies.
func testAccServiceManagementServiceGlobalIAM_bothPolicies(service, pid, org, grantee string) string {
	return testAccServiceManagementServiceIAM_base(service, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_service_management_service_iam_member" "definition" {
  service = cbws_service_management_service.acceptance.service_name
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.grantee0.email}"
}

resource "cbws_service_management_service_global_iam_member" "global" {
  service = cbws_service_management_service.acceptance.service_name
  role    = "%s"
  member  = "serviceAccount:${cbws_service_account.grantee0.email}"
}
`, testServiceConsumerRole, testServicePermissionCheckRole)
}
