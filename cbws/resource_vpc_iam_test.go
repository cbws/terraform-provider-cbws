package cbws

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
)

// Acceptance coverage for the two vpc IAM families.
//
// # What these are for
//
// A private network's policy is what makes a segment shareable: CreatePort
// checks `PrivateNetwork/attach` against the network being attached to, so a
// network carrying another project's machines is opened by a binding here or on
// the VPC above it. Writing those bindings from a repository rather than by
// hand is the whole point of the resources.
//
// # No sweeper
//
// A policy is not an object of its own. It belongs to the VPC or the network
// and goes away with it, and the Vpc and PrivateNetwork sweepers already cover
// those.
//
// # What these need beyond the usual
//
// The acceptance identity has to hold Vpc/setIAMPolicy, Vpc/getIAMPolicy and
// the PrivateNetwork pair on the objects the suite creates, which are in
// $CBWS_PROJECT because that is where the vpc service is enabled. The
// permissions exist as rows but no service-scoped role carries them, so the
// grant has to come from a base role on that project.
//
// The grantees are service accounts in a project the suite creates, so a run
// leaves nothing behind that another run could collide with, and so that a
// member string is real rather than invented: IAM stores what it is given but
// the roles have to exist.

const (
	// testVpcIAMRole is granted by the cases below. A real platform role rather
	// than an invented one, because SetPolicy rejects a role it does not know.
	testVpcIAMRole = "services/vpc.cbws.cloud/roles/port-admin"

	// testVpcIAMSecondRole is the second role, so the whole-policy cases
	// declare two bindings rather than one.
	testVpcIAMSecondRole = "services/vpc.cbws.cloud/roles/hypervisor"
)

// TestAccVpcIAMMember_create covers the non-authoritative tier on a VPC: one
// principal, one role, nothing said about anyone else.
func TestAccVpcIAMMember_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckVpcDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccVpcIAM_member(vpcID, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_member.acceptance", "vpc_id", vpcID),
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_member.acceptance", "role", testVpcIAMRole),
					resource.TestCheckResourceAttrSet("cbws_vpc_vpc_iam_member.acceptance", "project"),
					resource.TestCheckResourceAttrSet("cbws_vpc_vpc_iam_member.acceptance", "member"),
				),
			},
			// The ID is space-separated and carries a resource name, a role
			// with slashes and a member with a colon and an at sign, so an
			// import is the only thing that proves it parses back apart.
			{
				ResourceName:      "cbws_vpc_vpc_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccVpcIAMBinding_create covers the per-role tier on a VPC: authoritative
// for one role, blind to the rest of the policy.
func TestAccVpcIAMBinding_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	first := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	second := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckVpcDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccVpcIAM_binding(vpcID, pid, org, first, second, false),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_binding.acceptance", "members.#", "1"),
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_binding.acceptance", "description", "Terraform acceptance"),
				),
			},
			// Adding a member rewrites the binding rather than adding to it,
			// which is what "authoritative for one role" means and what the
			// read-modify-write cycle has to get right.
			{
				Config: testAccVpcIAM_binding(vpcID, pid, org, first, second, true),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_vpc_vpc_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccVpcIAMPolicy_create covers the authoritative tier, which replaces the
// VPC's whole policy.
//
// Safe on a VPC the suite created: the account's access to it comes from the
// project above, so emptying the VPC's own policy on destroy takes nothing away
// that the run still needs.
func TestAccVpcIAMPolicy_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckVpcDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccVpcIAM_policy(vpcID, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_policy.acceptance", "vpc_id", vpcID),
					resource.TestCheckResourceAttr("cbws_vpc_vpc_iam_policy.acceptance", "binding.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_vpc_vpc_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccPrivateNetworkIAMMember_create covers the non-authoritative tier on a
// private network, which is the grant a shared segment is actually made of.
func TestAccPrivateNetworkIAMMember_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPrivateNetworkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccPrivateNetworkIAM_member(vpcID, privateNetworkID, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_member.acceptance", "private_network_id", privateNetworkID),
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_member.acceptance", "vpc", vpcID),
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_member.acceptance", "role", testVpcIAMRole),
					// The case this suite exists for. The two families look
					// like siblings and write different policies, and a binding
					// that landed on the VPC would satisfy every attribute
					// check above while granting the role on every segment in
					// the VPC.
					testAccCheckPrivateNetworkPolicyStaysOffItsVpc("cbws_vpc_private_network_iam_member.acceptance"),
				),
			},
			{
				ResourceName:      "cbws_vpc_private_network_iam_member.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccPrivateNetworkIAMBinding_create covers the per-role tier on a private
// network.
func TestAccPrivateNetworkIAMBinding_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	first := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	second := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPrivateNetworkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccPrivateNetworkIAM_binding(vpcID, privateNetworkID, pid, org, first, second, false),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_binding.acceptance", "members.#", "1"),
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_binding.acceptance", "description", "Terraform acceptance"),
				),
			},
			{
				Config: testAccPrivateNetworkIAM_binding(vpcID, privateNetworkID, pid, org, first, second, true),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_binding.acceptance", "members.#", "2"),
				),
			},
			{
				ResourceName:      "cbws_vpc_private_network_iam_binding.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccPrivateNetworkIAMPolicy_create covers the authoritative tier on a
// private network, and reads the VPC's policy back to show the two are
// separate: declaring the whole policy of a segment must leave the VPC above it
// untouched.
func TestAccPrivateNetworkIAMPolicy_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, randInt(t))
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	grantee := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPrivateNetworkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccPrivateNetworkIAM_policy(vpcID, privateNetworkID, pid, org, grantee),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_policy.acceptance", "private_network_id", privateNetworkID),
					resource.TestCheckResourceAttr("cbws_vpc_private_network_iam_policy.acceptance", "binding.#", "2"),
					testAccCheckVpcPolicyIsEmpty("cbws_vpc_private_network_iam_policy.acceptance"),
				),
			},
			{
				ResourceName:      "cbws_vpc_private_network_iam_policy.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// testAccCheckPrivateNetworkPolicyStaysOffItsVpc reads both policies back and
// asserts the grant is on the segment and not on the VPC above it.
//
// Through the updaters the provider itself uses, so the assertion cannot drift
// from what a refresh would see, and reading rather than trusting state because
// state records what the provider believes it wrote.
func testAccCheckPrivateNetworkPolicyStaysOffItsVpc(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}

		networkName, role, _, member, err := parseIAMMemberID(rs.Primary.ID)
		if err != nil {
			return err
		}

		project, vpcID, _, err := parsePrivateNetworkPolicyName(networkName)
		if err != nil {
			return err
		}

		config := testAccProvider.Meta().(*Config)
		ctx := context.Background()

		networkPolicy, err := newPrivateNetworkPolicyUpdater(config, networkName).GetPolicy(ctx)
		if err != nil {
			return fmt.Errorf("error reading the policy of private network %s: %w", networkName, err)
		}
		if !policyGrants(networkPolicy, role, member) {
			return fmt.Errorf("private network %s does not grant %s to %s, so the write did not reach the policy it names",
				networkName, role, member)
		}

		vpcName := vpcPolicyName(project, vpcID)

		vpcPolicy, err := newVpcPolicyUpdater(config, vpcName).GetPolicy(ctx)
		if err != nil {
			return fmt.Errorf("error reading the policy of VPC %s: %w", vpcName, err)
		}
		if policyGrants(vpcPolicy, role, member) {
			return fmt.Errorf("VPC %s grants %s to %s, so a binding written on one private network reached every network in the VPC",
				vpcName, role, member)
		}

		return nil
	}
}

// testAccCheckVpcPolicyIsEmpty asserts that declaring a private network's whole
// policy wrote nothing to the VPC above it. The VPC is created by the same
// configuration and nothing else binds on it, so any binding at all is the
// authoritative write having landed one level too high.
func testAccCheckVpcPolicyIsEmpty(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}

		project, vpcID, _, err := parsePrivateNetworkPolicyName(rs.Primary.ID)
		if err != nil {
			return err
		}

		name := vpcPolicyName(project, vpcID)

		policy, err := newVpcPolicyUpdater(testAccProvider.Meta().(*Config), name).GetPolicy(context.Background())
		if err != nil {
			return fmt.Errorf("error reading the policy of VPC %s: %w", name, err)
		}
		if len(policy.GetBindings()) != 0 {
			return fmt.Errorf("VPC %s carries %d binding(s), so the private network's policy was written to the VPC",
				name, len(policy.GetBindings()))
		}

		return nil
	}
}

func policyGrants(policy *policypb.Policy, role, member string) bool {
	for _, binding := range policy.GetBindings() {
		if binding.GetRole() == role && slices.Contains(binding.GetMembers(), member) {
			return true
		}
	}

	return false
}

// The fixtures build the VPC objects in the provider's project, which is where
// the vpc service is enabled, and mint the principals they grant to in a
// project of their own.
func testAccVpcIAM_base(vpcID, pid, org string, accounts ...string) string {
	config := fmt.Sprintf(`
resource "cbws_vpc_vpc" "acceptance" {
  vpc_id = "%s"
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
`, vpcID, pid, org)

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

func testAccPrivateNetworkIAM_base(vpcID, privateNetworkID, pid, org string, accounts ...string) string {
	return testAccVpcIAM_base(vpcID, pid, org, accounts...) + fmt.Sprintf(`
resource "cbws_vpc_private_network" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = "%s"
  zone               = "%s"
}
`, privateNetworkID, testAccZone)
}

func testAccVpcIAM_member(vpcID, pid, org, grantee string) string {
	return testAccVpcIAM_base(vpcID, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_vpc_vpc_iam_member" "acceptance" {
  vpc_id = cbws_vpc_vpc.acceptance.vpc_id
  role   = "%s"
  member = "serviceAccount:${cbws_service_account.grantee0.email}"
}
`, testVpcIAMRole)
}

func testAccVpcIAM_binding(vpcID, pid, org, first, second string, both bool) string {
	members := "\"serviceAccount:${cbws_service_account.grantee0.email}\""
	if both {
		members += ", \"serviceAccount:${cbws_service_account.grantee1.email}\""
	}

	return testAccVpcIAM_base(vpcID, pid, org, first, second) + fmt.Sprintf(`
resource "cbws_vpc_vpc_iam_binding" "acceptance" {
  vpc_id      = cbws_vpc_vpc.acceptance.vpc_id
  role        = "%s"
  description = "Terraform acceptance"
  members     = [%s]
}
`, testVpcIAMRole, members)
}

func testAccVpcIAM_policy(vpcID, pid, org, grantee string) string {
	return testAccVpcIAM_base(vpcID, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_vpc_vpc_iam_policy" "acceptance" {
  vpc_id = cbws_vpc_vpc.acceptance.vpc_id

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }
}
`, testVpcIAMRole, testVpcIAMSecondRole)
}

func testAccPrivateNetworkIAM_member(vpcID, privateNetworkID, pid, org, grantee string) string {
	return testAccPrivateNetworkIAM_base(vpcID, privateNetworkID, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_vpc_private_network_iam_member" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = cbws_vpc_private_network.acceptance.private_network_id
  role               = "%s"
  member             = "serviceAccount:${cbws_service_account.grantee0.email}"
}
`, testVpcIAMRole)
}

func testAccPrivateNetworkIAM_binding(vpcID, privateNetworkID, pid, org, first, second string, both bool) string {
	members := "\"serviceAccount:${cbws_service_account.grantee0.email}\""
	if both {
		members += ", \"serviceAccount:${cbws_service_account.grantee1.email}\""
	}

	return testAccPrivateNetworkIAM_base(vpcID, privateNetworkID, pid, org, first, second) + fmt.Sprintf(`
resource "cbws_vpc_private_network_iam_binding" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = cbws_vpc_private_network.acceptance.private_network_id
  role               = "%s"
  description        = "Terraform acceptance"
  members            = [%s]
}
`, testVpcIAMRole, members)
}

func testAccPrivateNetworkIAM_policy(vpcID, privateNetworkID, pid, org, grantee string) string {
	return testAccPrivateNetworkIAM_base(vpcID, privateNetworkID, pid, org, grantee) + fmt.Sprintf(`
resource "cbws_vpc_private_network_iam_policy" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = cbws_vpc_private_network.acceptance.private_network_id

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }

  binding {
    role    = "%s"
    members = ["serviceAccount:${cbws_service_account.grantee0.email}"]
  }
}
`, testVpcIAMRole, testVpcIAMSecondRole)
}
