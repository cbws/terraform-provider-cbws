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

func init() {
	resource.AddTestSweepers("Subnet", &resource.Sweeper{
		Name: "Subnet",
		// Ports first, since each holds an address allocated from a subnet.
		Dependencies: []string{"Port"},
		F:            testSweepSubnet,
	})
}

// testSweepSubnet removes test subnets.
//
// ListSubnets is scoped to a single private network, so the sweep walks every
// private network in the project first and lists each one's subnets. That is
// also why the PrivateNetwork sweeper declares this one as a dependency: the
// networks have to still be there for their subnets to be reachable.
func testSweepSubnet(region string) error {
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
		return nil
	}

	for _, parent := range privateNetworks {
		pageToken := ""
		for {
			response, err := config.clientVpc.UnderlyingClient().ListSubnets(ctx, &vpcpb.ListSubnetsRequest{
				Parent:    parent,
				PageSize:  subnetPageSize,
				PageToken: pageToken,
			})
			if err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error listing subnets of %s: %s", parent, err)

				break
			}

			for _, subnet := range response.Subnets {
				_, _, _, subnetID, ok := parseSubnetName(subnet.Name)
				if !ok {
					log.Printf("[INFO][SWEEPER_LOG] Not sweeping unparseable subnet name: %s", subnet.Name)

					continue
				}
				if !isSweepableTestResource(subnetID) {
					log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test subnet: %s", subnet.Name)

					continue
				}

				log.Printf("[INFO][SWEEPER_LOG] Sweeping subnet: %s", subnet.Name)

				operation, err := config.clientVpc.UnderlyingClient().DeleteSubnet(
					withIdempotencyKey(ctx), &vpcpb.DeleteSubnetRequest{Name: subnet.Name})
				if err != nil {
					log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete subnet %s: %s", subnet.Name, err)

					continue
				}
				if _, err := waitForOperation(ctx, config.clientVpc.Longrunning(), operation,
					config.synchronousTimeout(), fmt.Sprintf("deletion of subnet %s", subnet.Name)); err != nil {
					log.Printf("[INFO][SWEEPER_LOG] Error, failed waiting on subnet %s deletion: %s", subnet.Name, err)
				}
			}

			if response.NextPageToken == "" || response.NextPageToken == pageToken {
				break
			}
			pageToken = response.NextPageToken
		}
	}

	return nil
}

// subnetPageSize is the largest page the vpc service honours, matching
// privateNetworkPageSize: its List handler replaces any value above 25, and any
// zero value, with 10.
const subnetPageSize = 25

// TestAccSubnet_create covers a subnet created inside a private network and VPC
// the same configuration creates.
//
// The whole chain is in one configuration for the same reason the private
// network test builds its own VPC: the platform refuses to remove a parent that
// still holds children, so without the dependency edges the destroy fails
// partway up. It also has to be this way for the create to work at all, because
// a subnet needs its private network to carry a zone and only a private network
// this configuration made is guaranteed to have one.
func TestAccSubnet_create(t *testing.T) {
	t.Parallel()

	suffix := randInt(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, suffix)
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, suffix)
	subnetID := fmt.Sprintf("%s-sn-%d", testPrefix, suffix)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckSubnetDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccSubnet_create(vpcID, privateNetworkID, subnetID, "10.240.0.0/24"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckSubnetExists("cbws_vpc_subnet.acceptance"),
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "subnet_id", subnetID),
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "private_network", privateNetworkID),
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "vpc", vpcID),
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "prefix", "10.240.0.0/24"),
					// The point of the resource: the platform derives this and
					// the practitioner never writes it.
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "gateway", "10.240.0.1"),
					resource.TestCheckResourceAttrSet("cbws_vpc_subnet.acceptance", "name"),
					resource.TestCheckResourceAttrSet("cbws_vpc_subnet.acceptance", "parent"),
					resource.TestCheckResourceAttrSet("cbws_vpc_subnet.acceptance", "project"),
				),
			},
			{
				ResourceName:      "cbws_vpc_subnet.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccSubnet_hostAddressIsMasked pins the behaviour suppressEquivalentCIDR
// exists for. The service records the network rather than the host it was
// given, so a configuration written with a host address must converge rather
// than propose replacing the subnet on every plan. The empty follow-up plan is
// the assertion; resource.Test fails a step that leaves a non-empty one.
func TestAccSubnet_hostAddressIsMasked(t *testing.T) {
	t.Parallel()

	suffix := randInt(t)
	vpcID := fmt.Sprintf("%s-%d", testPrefix, suffix)
	privateNetworkID := fmt.Sprintf("%s-pn-%d", testPrefix, suffix)
	subnetID := fmt.Sprintf("%s-sn-%d", testPrefix, suffix)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckSubnetDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccSubnet_create(vpcID, privateNetworkID, subnetID, "10.241.0.37/24"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckSubnetExists("cbws_vpc_subnet.acceptance"),
					resource.TestCheckResourceAttr("cbws_vpc_subnet.acceptance", "gateway", "10.241.0.1"),
				),
			},
		},
	})
}

func testAccCheckSubnetExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}
		if _, _, _, _, ok := parseSubnetName(rs.Primary.ID); !ok {
			return fmt.Errorf("ID %q is not a subnet resource name", rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)

		if _, err := config.clientVpc.UnderlyingClient().GetSubnet(context.Background(),
			&vpcpb.GetSubnetRequest{Name: rs.Primary.ID}); err != nil {
			return fmt.Errorf("error reading subnet %s: %w", rs.Primary.ID, err)
		}

		return nil
	}
}

// testAccCheckSubnetDestroyed asserts the platform no longer serves the subnet.
//
// Reading the record is the whole assertion available through the public API,
// and here it is a strong one: DeleteSubnet releases the CIDR before dropping
// its own record, so a delete cannot report success while leaving the CIDR
// reserved.
func testAccCheckSubnetDestroyed(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_vpc_subnet" {
			continue
		}
		if rs.Primary.ID == "" {
			continue
		}

		_, err := config.clientVpc.UnderlyingClient().GetSubnet(context.Background(),
			&vpcpb.GetSubnetRequest{Name: rs.Primary.ID})
		if err == nil {
			return fmt.Errorf("%s: subnet %s still exists", name, rs.Primary.ID)
		}
		if !isNotFound(err) {
			return fmt.Errorf("%s: unexpected error checking subnet %s is gone: %w", name, rs.Primary.ID, err)
		}
	}

	return nil
}

func testAccSubnet_create(vpcID, privateNetworkID, subnetID, prefix string) string {
	return fmt.Sprintf(`
resource "cbws_vpc_vpc" "acceptance" {
  vpc_id = "%s"
}

resource "cbws_vpc_private_network" "acceptance" {
  vpc                = cbws_vpc_vpc.acceptance.vpc_id
  private_network_id = "%s"
  zone               = "%s"
}

resource "cbws_vpc_subnet" "acceptance" {
  vpc             = cbws_vpc_vpc.acceptance.vpc_id
  private_network = cbws_vpc_private_network.acceptance.private_network_id
  subnet_id       = "%s"
  prefix          = "%s"
}
`, vpcID, privateNetworkID, testAccZone, subnetID, prefix)
}
