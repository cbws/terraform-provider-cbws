package cbws

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"github.com/google/uuid"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func init() {
	resource.AddTestSweepers("ComputeMachine", &resource.Sweeper{
		Name: "ComputeMachine",
		F:    testSweepComputeMachine,
	})
}

func testSweepComputeMachine(region string) error {
	config, err := sharedConfigForRegion(region)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error getting shared config for region: %s", err)
		return err
	}

	err = config.LoadAndValidate(context.Background())
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error loading: %s", err)
		return err
	}

	paginator := config.clientCompute.PaginateMachines()
	edges, err := pagination.Iterate(context.Background(), paginator)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing service accounts: %s", err)
		return err
	}
	for _, edge := range edges {
		machine := edge.Node.(*computepb.Machine)

		machineName := strings.Split(machine.Name, "/")[3]
		if !isSweepableTestResource(machineName) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test machine: %s", machine.Name)

			continue
		}

		ctx := metadata.AppendToOutgoingContext(context.Background(), "Idempotency-Key", uuid.New().String())
		operation, err := config.clientCompute.UnderlyingClient().DeleteMachine(ctx, &computepb.DeleteMachineRequest{
			Name: machine.Name,
		})
		if err != nil {
			return err
		}
		waitOperation := operation
		for !waitOperation.Done {
			log.Printf("[DEBUG]: Checking if operation %s has finished", waitOperation.Name)

			waitOperation, err = config.clientCompute.Longrunning().WaitOperation(context.Background(), &longrunningpb.WaitOperationRequest{
				Name:    operation.Name,
				Timeout: durationpb.New(5 * time.Minute),
			})
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// TestComputeMachine_createInputsAreComputed guards the create-time inputs
// against the invalid-plan class of defect that earlier releases shipped twice
// of, and against a removal from config replacing the machine.
//
// hostname needs Computed because compute defaults it and Read sets it
// unconditionally, so an omitted hostname would otherwise plan "" for a
// non-computed attribute. userdata and ssh_keys are never read back, and need
// it so that removing them from a config keeps the previous value instead of
// planning a replacement.
//
// It is a unit test on the schema rather than an acceptance assertion because
// the legacy SDK only *logs* "produced an invalid plan" and the test framework
// does not fail on it, so no resource.Test could catch a regression here.
func TestComputeMachine_createInputsAreComputed(t *testing.T) {
	s := resourceComputeMachine().Schema

	for _, attr := range []string{"hostname", "userdata", "ssh_keys"} {
		f, ok := s[attr]
		if !ok {
			t.Fatalf("%s is missing from the cbws_compute_machine schema", attr)
		}
		if !f.Optional {
			t.Errorf("%s must stay Optional: it is a create-time input", attr)
		}
		if !f.Computed {
			t.Errorf("%s must be Computed, or an omitted or removed %s plans a change", attr, attr)
		}
		if !f.ForceNew {
			t.Errorf("%s must be ForceNew: it only takes effect when the machine is built", attr)
		}
	}
}

// TestComputeMachine_serviceAccountIsUpdatable pins that a service account
// change is an update. ForceNew would replace the machine, losing its disk and
// its address, for a change compute makes in place.
func TestComputeMachine_serviceAccountIsUpdatable(t *testing.T) {
	s := resourceComputeMachine().Schema

	for _, attr := range []string{"service_account", "allow_stopping_for_update"} {
		f, ok := s[attr]
		if !ok {
			t.Fatalf("%s is missing from the cbws_compute_machine schema", attr)
		}
		if !f.Optional {
			t.Errorf("%s must be Optional", attr)
		}
		if f.ForceNew {
			t.Errorf("%s must not be ForceNew: changing it must not replace the machine", attr)
		}
	}

	// Not Computed, so that removing the attribute from a config detaches the
	// account rather than keeping it.
	if s["service_account"].Computed {
		t.Error("service_account must not be Computed")
	}
}

// Test that a service account resource can be created
func TestAccComputeMachine_create(t *testing.T) {
	t.Parallel()

	pid := getTestProjectFromEnv()
	name := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	config := testAccComputeMachine_create(name)
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					// The exact userdata has to be in state, or a ForceNew field
					// would plan a replacement on every apply. The API never
					// returns it, so this checks that Read left the applied value
					// alone, not a round trip.
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "userdata",
						testAccComputeMachineUserdata),
					// Unset hostname is defaulted by compute to the machine name,
					// and read back into state as such.
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "hostname", name),
					resource.TestCheckResourceAttrSet("cbws_compute_machine.test", "address"),
				),
			},
			// The plan must be empty afterwards. This is what catches userdata or
			// hostname coming back in a form the config did not ask for, which on
			// a ForceNew attribute means a perpetual destroy-and-recreate.
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ResourceName:      "cbws_compute_machine.test",
				ImportState:       true,
				ImportStateVerify: true,
				// An import can only know what the API reports, and userdata is
				// input-only, so the imported state never holds it.
				ImportStateVerifyIgnore: []string{"userdata"},
			},
		},
	})
}

// Test that an explicit hostname is sent and read back, rather than being
// overwritten by compute's default of the machine name.
func TestAccComputeMachine_explicitHostname(t *testing.T) {
	t.Parallel()

	pid := getTestProjectFromEnv()
	name := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	hostname := fmt.Sprintf("%s-host", name)
	config := testAccComputeMachine_hostname(name, hostname)
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "hostname", hostname),
					// No assertion on userdata, deliberately. This config omits it,
					// and Read no longer sets it from the API response, so the
					// attribute is absent from state rather than "". Asserting either
					// form would pin an SDK detail; the PlanOnly step below is the
					// guarantee that matters, since it fails if an omitted userdata
					// plans anything at all.
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// Test that ssh_keys are sent on create and kept in state although the API
// never returns them. No userdata, because that is the combination every
// platform delivers the keys for.
func TestAccComputeMachine_sshKeys(t *testing.T) {
	t.Parallel()

	pid := getTestProjectFromEnv()
	name := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	config := testAccComputeMachine_sshKeys(name)
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "ssh_keys.#", "1"),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "ssh_keys.0",
						testAccComputeMachineSSHKey),
				),
			},
			// Fails if Read writes the empty list the API answers into state,
			// which on a ForceNew attribute is a perpetual replacement.
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ResourceName:      "cbws_compute_machine.test",
				ImportState:       true,
				ImportStateVerify: true,
				// Input-only, so an imported machine never has them in state.
				ImportStateVerifyIgnore: []string{"ssh_keys"},
			},
		},
	})
}

// TestAccComputeMachine_resize covers the resize path: a change to type within a
// zone has to be applied with ResizeMachine and keep the machine, rather than
// replacing it.
//
// It is the most expensive case in the suite, because the resize is a cold
// migration: compute stops the machine, moves it, confirms the resize and starts
// it again.
//
// g2.1 to g2.2 is chosen deliberately. Both are in nl-ein-1, so no zone change
// is involved; neither is in the s1 class, whose resizes the platform refuses in
// either direction; and g2.2 has the larger ephemeral disk (40 GB against 20),
// which a resize also requires.
func TestAccComputeMachine_resize(t *testing.T) {
	t.Parallel()

	pid := getTestProjectFromEnv()
	name := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	small := testAccComputeMachine_type(name, "zones/nl-ein-1/types/g2.1")
	large := testAccComputeMachine_type(name, "zones/nl-ein-1/types/g2.2")

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: small,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "type",
						"zones/nl-ein-1/types/g2.1"),
				),
			},
			{
				Config: large,
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					// The new type has to come back from the API, not merely from
					// the config: compute persists it only once the resized server
					// reports ACTIVE, so reading the old type back here is what a
					// silently failed resize looks like.
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "type",
						"zones/nl-ein-1/types/g2.2"),
					// Still running after the stop-and-start a resize performs.
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "state",
						"STATE_RUNNING"),
				),
				// The whole point of the change: this must not be a replacement.
				// Without it the test would pass just as happily against the old
				// ForceNew behaviour.
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("cbws_compute_machine.test",
							plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				Config:   large,
				PlanOnly: true,
			},
		},
	})
}

// TestAccComputeMachine_serviceAccount covers the service account on create and
// on update. Compute changes it only on a stopped machine, so a change to a
// running machine has to be refused without allow_stopping_for_update and
// applied with it, leaving the machine running again.
//
// The refused step also checks that the refusal leaves the prior account in
// state, since the step after it has to plan the same change again.
func TestAccComputeMachine_serviceAccount(t *testing.T) {
	t.Parallel()

	pid := getTestProjectFromEnv()
	suffix := randInt(t)
	name := fmt.Sprintf("%s-%d", testPrefix, suffix)
	first := fmt.Sprintf("%s-%d-a", testPrefix, suffix)
	second := fmt.Sprintf("%s-%d-b", testPrefix, suffix)
	firstEmail := fmt.Sprintf("%s@%s.iam-sa.cbws.xyz", first, pid)
	secondEmail := fmt.Sprintf("%s@%s.iam-sa.cbws.xyz", second, pid)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeMachine_serviceAccount(name, first, second, "first", false),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "service_account", firstEmail),
				),
			},
			{
				Config:      testAccComputeMachine_serviceAccount(name, first, second, "second", false),
				ExpectError: regexp.MustCompile(`MACHINE_NOT_STOPPED`),
			},
			{
				Config: testAccComputeMachine_serviceAccount(name, first, second, "second", true),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckComputeMachineExists("cbws_compute_machine.test", pid, name),
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "service_account", secondEmail),
					// Started again after the stop the change needed.
					resource.TestCheckResourceAttr("cbws_compute_machine.test", "state", "STATE_RUNNING"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("cbws_compute_machine.test",
							plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				Config:   testAccComputeMachine_serviceAccount(name, first, second, "second", true),
				PlanOnly: true,
			},
			{
				ResourceName:      "cbws_compute_machine.test",
				ImportState:       true,
				ImportStateVerify: true,
				// The import starts from the default, and this config sets it.
				ImportStateVerifyIgnore: []string{"allow_stopping_for_update"},
			},
		},
	})
}

//func TestAccComputeMachine_createDifferentProject(t *testing.T) {
//	t.Parallel()
//
//	org := getTestOrgFromEnv(t)
//	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
//	name := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
//	email := fmt.Sprintf("%s@%s.iam-sa.cbws.xyz", name, pid)
//	config := testAccComputeMachine_createDifferentProject(pid, org, name)
//	resource.Test(t, resource.TestCase{
//		PreCheck:  func() { testAccPreCheck(t) },
//		Providers: testAccProviders,
//		Steps: []resource.TestStep{
//			// This step creates a new role
//			{
//				Config: config,
//				Check: resource.ComposeTestCheckFunc(
//					testAccCheckComputeMachineExists("cbws_service_account.acceptance", pid, email),
//				),
//			},
//		},
//	})
//}

func testAccCheckComputeMachineExists(r, pid, machineName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		expectedId := fmt.Sprintf("projects/%s/machines/%s", pid, machineName)
		if rs.Primary.ID != expectedId {
			return fmt.Errorf("expected role id %q to match ID %q in state", expectedId, rs.Primary.ID)
		}

		return nil
	}
}

// testAccComputeMachineUserdata is asserted on directly, so it is a constant
// rather than inline in the config: the point of the check is that the value in
// state is byte-identical to what the config put there.
const testAccComputeMachineUserdata = `#cloud-config
package_update: false
`

// testAccComputeMachineSSHKey is a public key whose private half was discarded
// when it was generated, so it grants nobody access to the test machines.
const testAccComputeMachineSSHKey = "ssh-ed25519 " +
	"AAAAC3NzaC1lZDI1NTE5AAAAII0R0Tohqqyq2rH/y68o1410LCtER0Qkeu10OaiarMW9 tf-acceptance"

func testAccComputeMachine_sshKeys(name string) string {
	return fmt.Sprintf(`
resource "cbws_compute_machine" "test" {
  machine_id = "%s"
  type       = "zones/nl-ein-1/types/g2.1"
  image      = "projects/undercloud/images/ubuntu-2404-lts"
  ssh_keys   = [%q]
}
`, name, testAccComputeMachineSSHKey)
}

// testAccComputeMachine_serviceAccount declares both accounts in every step, so
// that switching the machine between them changes nothing but the machine.
// use names the account the machine runs as, "first" or "second".
func testAccComputeMachine_serviceAccount(name, first, second, use string, allowStopping bool) string {
	return fmt.Sprintf(`
resource "cbws_service_account" "first" {
  account_id = "%s"
}

resource "cbws_service_account" "second" {
  account_id = "%s"
}

resource "cbws_compute_machine" "test" {
  machine_id                = "%s"
  type                      = "zones/nl-ein-1/types/g2.1"
  image                     = "projects/undercloud/images/ubuntu-2404-lts"
  service_account           = cbws_service_account.%s.email
  allow_stopping_for_update = %t
}
`, first, second, name, use, allowStopping)
}

func testAccComputeMachine_hostname(name, hostname string) string {
	return fmt.Sprintf(`
resource "cbws_compute_machine" "test" {
  machine_id = "%s"
  hostname   = "%s"
  type       = "zones/nl-ein-1/types/g2.1"
  image      = "projects/undercloud/images/ubuntu-2404-lts"
}
`, name, hostname)
}

// testAccComputeMachine_type is the minimal machine with the type as a
// parameter, so two configs can differ in nothing else. No userdata: a resize
// does not reinstall, so first-boot configuration has nothing to do with it.
func testAccComputeMachine_type(name, machineType string) string {
	return fmt.Sprintf(`
resource "cbws_compute_machine" "test" {
  machine_id = "%s"
  type       = "%s"
  image      = "projects/undercloud/images/ubuntu-2404-lts"
}
`, name, machineType)
}

func testAccComputeMachine_create(name string) string {
	// %q rather than a heredoc: `<<-EOT` strips leading whitespace, which would
	// silently change the bytes the round-trip assertion is checking. Go's quoted
	// form and HCL's agree on \n and \", so this puts the exact string in the
	// config.
	return fmt.Sprintf(`
resource "cbws_compute_machine" "test" {
  machine_id = "%s"
  type = "zones/nl-ein-1/types/g2.1"
  image = "projects/undercloud/images/ubuntu-2404-lts"
  userdata = %q
}
`, name, testAccComputeMachineUserdata)
}

//func testAccComputeMachine_createDifferentProject(pid, org, name string) string {
//	return fmt.Sprintf(`
//resource "cbws_project" "acceptance" {
//  project      = "%s"
//  organization = "%s"
//}
//
//resource "cbws_project_service" "acceptance" {
//  project      = cbws_project.acceptance.project
//  service      = "iam.cbws.xyz"
//}
//
//resource "cbws_service_account" "acceptance" {
//  depends_on = [
//    cbws_project_service.acceptance
//  ]
//  account_id = "%s"
//  project    = cbws_project.acceptance.project
//}
//`, pid, org, name)
//}
