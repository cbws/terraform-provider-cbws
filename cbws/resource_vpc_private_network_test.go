package cbws

import (
	"context"
	"fmt"
	"log"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// privateNetworkPageSize is the largest page the vpc service honours. It
// replaces anything larger, and an unset value, with a smaller page of its own.
const privateNetworkPageSize = 25

func init() {
	resource.AddTestSweepers("PrivateNetwork", &resource.Sweeper{
		Name: "PrivateNetwork",
		// Subnets and ports first: the platform refuses to remove a private
		// network that still holds a subnet, so sweeping in the other order
		// leaves both behind, and a port attaches to the network it names.
		Dependencies: []string{"Subnet", "Port"},
		F:            testSweepPrivateNetwork,
	})
}

// testSweepPrivateNetwork removes test private networks.
//
// It walks every VPC in the project through listPrivateNetworksForSweep,
// because the acceptance configurations put their private networks in a VPC
// they create themselves rather than in "default". Matching on the short name
// parsed out of each result's own resource name is the guard that keeps it off
// anything but test resources.
func testSweepPrivateNetwork(region string) error {
	config, err := sharedConfigForRegion(region)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error getting shared config for region: %s", err)
		return err
	}

	ctx := context.Background()
	if err := config.LoadAndValidate(ctx); err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error loading: %s", err)
		return err
	}

	project := getTestProjectFromEnv()

	privateNetworks, err := listPrivateNetworksForSweep(ctx, config, project)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing private networks: %s", err)

		// Log and continue, as the sibling sweepers do. An account that cannot
		// list the project's VPCs cannot have created a private network inside
		// one, so a listing failure means there is nothing to clean rather than
		// a leak to report.
		return nil
	}

	for _, name := range privateNetworks {
		_, _, privateNetworkID, ok := parsePrivateNetworkName(name)
		if !ok {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping unparseable private network name: %s", name)

			continue
		}
		if !isSweepableTestResource(privateNetworkID) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test private network: %s", name)

			continue
		}

		log.Printf("[INFO][SWEEPER_LOG] Sweeping private network: %s", name)

		operation, err := config.clientVpc.UnderlyingClient().DeletePrivateNetwork(
			withIdempotencyKey(ctx), &vpcpb.DeletePrivateNetworkRequest{Name: name})
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete private network %s: %s", name, err)

			continue
		}
		if _, err := waitForOperation(ctx, config.clientVpc.Longrunning(), operation,
			config.synchronousTimeout(), fmt.Sprintf("deletion of private network %s", name)); err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed waiting on private network %s deletion: %s", name, err)
		}
	}

	return nil
}

// listPrivateNetworksForSweep returns the resource names of every private
// network in the project, which is what both this sweep and the subnet sweep
// have to walk.
//
// ListPrivateNetworks is scoped to the VPC its parent names, so no single
// parent covers the project, and a parent naming a VPC that does not exist
// answers with an empty page rather than an error. Enumerating the VPCs first
// is therefore the only way to reach a private network outside "default", which
// is where the acceptance configurations put theirs.
func listPrivateNetworksForSweep(ctx context.Context, config *Config, project string) ([]string, error) {
	vpcs, err := listVpcsForSweep(ctx, config, project)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, parent := range vpcs {
		pageToken := ""
		for {
			response, err := config.clientVpc.UnderlyingClient().ListPrivateNetworks(ctx, &vpcpb.ListPrivateNetworksRequest{
				Parent:    parent,
				PageSize:  privateNetworkPageSize,
				PageToken: pageToken,
			})
			if err != nil {
				// One unreadable VPC is not a reason to leave the rest of the
				// project unswept.
				log.Printf("[INFO][SWEEPER_LOG] Error listing private networks of %s: %s", parent, err)

				break
			}

			for _, pn := range response.PrivateNetworks {
				names = append(names, pn.Name)
			}

			if response.NextPageToken == "" || response.NextPageToken == pageToken {
				break
			}
			pageToken = response.NextPageToken
		}
	}

	return names, nil
}

// TestAccPrivateNetwork_create covers a private network created inside a VPC
// the same configuration creates, which is both the shape a real configuration
// takes and the only way the teardown succeeds at all: the platform refuses to
// delete a VPC that still holds private networks, so without the dependency edge
// the destroy step fails on the VPC. That makes this case the regression test
// for the ordering, not just an illustration of it.
func TestAccPrivateNetwork_create(t *testing.T) {
	t.Parallel()

	suffix := randInt(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, suffix)
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, suffix)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPrivateNetworkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccPrivateNetwork_create(vpcID, privateNetworkID),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckPrivateNetworkExists("cbws_vpc_private_network.acceptance"),
					resource.TestCheckResourceAttr("cbws_vpc_private_network.acceptance", "private_network_id", privateNetworkID),
					resource.TestCheckResourceAttr("cbws_vpc_private_network.acceptance", "vpc", vpcID),
					resource.TestCheckResourceAttr("cbws_vpc_private_network.acceptance", "zone", testAccZone),
					resource.TestCheckResourceAttrSet("cbws_vpc_private_network.acceptance", "name"),
					resource.TestCheckResourceAttrSet("cbws_vpc_private_network.acceptance", "parent"),
					resource.TestCheckResourceAttrSet("cbws_vpc_private_network.acceptance", "project"),
				),
			},
			{
				ResourceName:      "cbws_vpc_private_network.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccPrivateNetwork_defaultVpc pins the documented default: a configuration
// that names no VPC lands in "default". It needs that VPC to exist already, so
// unlike the test above it does not create one.
func TestAccPrivateNetwork_defaultVpc(t *testing.T) {
	t.Parallel()

	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckPrivateNetworkDestroyed,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "cbws_vpc_private_network" "acceptance" {
  private_network_id = "%s"
  zone               = "%s"
}
`, privateNetworkID, testAccZone),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckPrivateNetworkExists("cbws_vpc_private_network.acceptance"),
					resource.TestCheckResourceAttr("cbws_vpc_private_network.acceptance", "vpc", defaultVpcName),
				),
			},
		},
	})
}

func testAccCheckPrivateNetworkExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		if _, _, _, ok := parsePrivateNetworkName(rs.Primary.ID); !ok {
			return fmt.Errorf("ID %q is not a private network resource name", rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)

		// Through the same helper Read uses, deliberately, so the assertion
		// cannot drift from what the provider itself would see.
		pn, err := readPrivateNetwork(context.Background(), config, rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("error reading private network %s: %w", rs.Primary.ID, err)
		}
		if pn == nil {
			return fmt.Errorf("private network %s not found", rs.Primary.ID)
		}

		return nil
	}
}

// testAccCheckPrivateNetworkDestroyed asserts the platform no longer lists the
// private network.
//
// The record going away now means the network underneath went with it:
// DeletePrivateNetwork deprovisions before it touches its own record, so a
// delete cannot report success while leaving anything behind. This check still
// only reads the record, because that is all the public API exposes. It goes
// through readPrivateNetwork, so a "gone" verdict is the same one Read would
// reach.
func testAccCheckPrivateNetworkDestroyed(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_vpc_private_network" {
			continue
		}
		if rs.Primary.ID == "" {
			continue
		}

		if _, _, _, ok := parsePrivateNetworkName(rs.Primary.ID); !ok {
			continue
		}

		pn, err := readPrivateNetwork(context.Background(), config, rs.Primary.ID)
		if err != nil {
			return fmt.Errorf("%s: unexpected error checking private network %s is gone: %w", name, rs.Primary.ID, err)
		}
		if pn != nil {
			return fmt.Errorf("%s: private network %s still exists", name, rs.Primary.ID)
		}
	}

	return nil
}

// testAccZone is the zone the acceptance configurations place their private
// networks in. Required by the service, and a real site rather than a made-up
// one, because the service resolves it against network inventory and refuses a
// zone it does not know.
const testAccZone = "nl-ein-1"

func testAccPrivateNetwork_create(vpcID, privateNetworkID string) string {
	return fmt.Sprintf(`
resource "cbws_vpc_vpc" "acceptance" {
  vpc_id = "%s"
}

resource "cbws_vpc_private_network" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = "%s"
  zone               = "%s"
}
`, vpcID, privateNetworkID, testAccZone)
}
