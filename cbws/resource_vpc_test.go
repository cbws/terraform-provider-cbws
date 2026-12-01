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
	resource.AddTestSweepers("Vpc", &resource.Sweeper{
		Name: "Vpc",
		F:    testSweepVpc,
		// Sweep the children first, which is required rather than merely tidy:
		// DeleteVpc refuses with FailedPrecondition while the VPC still holds
		// private networks, so without this the VPC sweep fails on exactly the
		// VPCs that most need sweeping.
		Dependencies: []string{"PrivateNetwork"},
	})
}

func testSweepVpc(region string) error {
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

	response, err := config.clientVpc.UnderlyingClient().ListVpcs(ctx, &vpcpb.ListVpcsRequest{
		Parent: fmt.Sprintf("projects/%s", project),
	})
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing VPCs: %s", err)
		return nil
	}

	for _, v := range response.Vpcs {
		_, vpcID, ok := parseVpcName(v.Name)
		if !ok {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping unparseable VPC name: %s", v.Name)

			continue
		}
		if !isSweepableTestResource(vpcID) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test VPC: %s", v.Name)

			continue
		}

		log.Printf("[INFO][SWEEPER_LOG] Sweeping VPC: %s", v.Name)

		// The service rejects a mutating call with no Idempotency-Key, so the
		// sweeper needs one just as the resource does.
		operation, err := config.clientVpc.UnderlyingClient().DeleteVpc(
			withIdempotencyKey(ctx), &vpcpb.DeleteVpcRequest{Name: v.Name})
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete VPC %s: %s", v.Name, err)

			continue
		}
		if _, err := waitForOperation(ctx, config.clientVpc.Longrunning(), operation,
			config.synchronousTimeout(), fmt.Sprintf("deletion of VPC %s", v.Name)); err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed waiting on VPC %s deletion: %s", v.Name, err)
		}
	}

	return nil
}

// listVpcsForSweep returns the resource names of every VPC in the project.
//
// The private network sweep needs it because ListPrivateNetworks is scoped to
// the VPC its parent names, so the project's private networks can only be
// reached one VPC at a time.
func listVpcsForSweep(ctx context.Context, config *Config, project string) ([]string, error) {
	var names []string

	pageToken := ""
	for {
		response, err := config.clientVpc.UnderlyingClient().ListVpcs(ctx, &vpcpb.ListVpcsRequest{
			Parent:    fmt.Sprintf("projects/%s", project),
			PageToken: pageToken,
		})
		if err != nil {
			return nil, err
		}

		for _, v := range response.Vpcs {
			names = append(names, v.Name)
		}

		if response.NextPageToken == "" || response.NextPageToken == pageToken {
			return names, nil
		}
		pageToken = response.NextPageToken
	}
}

// TestAccVpc_create covers the whole lifecycle of a VPC: create, read back, and
// re-import.
//
// ImportStateVerify is the part worth keeping. It is what catches Read failing
// to set an attribute Create sets, which is how `machine_id` and `project` came
// to be missing on an imported machine; both resources here derive those
// from the resource name in Read for exactly that reason.
func TestAccVpc_create(t *testing.T) {
	t.Parallel()

	vpcID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckVpcDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccVpc_create(vpcID),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckVpcExists("cbws_vpc_vpc.acceptance"),
					resource.TestCheckResourceAttr("cbws_vpc_vpc.acceptance", "vpc_id", vpcID),
					resource.TestCheckResourceAttrSet("cbws_vpc_vpc.acceptance", "name"),
					resource.TestCheckResourceAttrSet("cbws_vpc_vpc.acceptance", "project"),
				),
			},
			{
				ResourceName:      "cbws_vpc_vpc.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCheckVpcExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		project, vpcID, ok := parseVpcName(rs.Primary.ID)
		if !ok {
			return fmt.Errorf("ID %q is not a VPC resource name", rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)
		v, err := config.clientVpc.UnderlyingClient().GetVpc(context.Background(), &vpcpb.GetVpcRequest{
			Name: rs.Primary.ID,
		})
		if err != nil {
			return fmt.Errorf("error reading VPC %s/%s: %w", project, vpcID, err)
		}
		if v.Name != rs.Primary.ID {
			return fmt.Errorf("expected VPC %q, got %q", rs.Primary.ID, v.Name)
		}

		return nil
	}
}

// testAccCheckVpcDestroyed asserts the API agrees the VPC is gone, rather than
// trusting the destroy's own report. For a VPC that is a real check: unlike its
// private networks, the record is the whole of the resource, so NotFound here
// means it is genuinely deleted.
func testAccCheckVpcDestroyed(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_vpc_vpc" {
			continue
		}
		if rs.Primary.ID == "" {
			continue
		}

		_, err := config.clientVpc.UnderlyingClient().GetVpc(context.Background(), &vpcpb.GetVpcRequest{
			Name: rs.Primary.ID,
		})
		if err == nil {
			return fmt.Errorf("%s: VPC %s still exists", name, rs.Primary.ID)
		}
		if !isNotFound(err) {
			return fmt.Errorf("%s: unexpected error checking VPC %s is gone: %w", name, rs.Primary.ID, err)
		}
	}

	return nil
}

func testAccVpc_create(vpcID string) string {
	return fmt.Sprintf(`
resource "cbws_vpc_vpc" "acceptance" {
  vpc_id = "%s"
}
`, vpcID)
}
