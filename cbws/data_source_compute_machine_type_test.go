package cbws

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the two machine type data sources.
//
// Both create nothing, so there is no sweeper and nothing to leak. What they
// prove is the part the unit tests cannot: that the compute client reaches
// GetMachineType and ListMachineTypes, that the names the provider builds are
// the names the service serves, and that a type which is not there fails the
// plan rather than the apply.
//
// The suite reads zone nl-ein-1 and the g2.1 type, which is what the machine
// suite builds on, so the two agree about what a real machine type looks like.

const (
	testAccMachineTypeZone = "nl-ein-1"
	testAccMachineType     = "g2.1"
)

// The set of values the platform may report, including UNSPECIFIED. That is not
// slack in the assertion: the service answers with no stock status for some
// types and some reads, so an assertion on a particular value would fail on the
// platform's own timing rather than on anything the provider did. It is also
// exactly why nothing branches on this attribute.
var testAccStockStatus = regexp.MustCompile(`^STOCK_STATUS_(UNSPECIFIED|IN_STOCK|LOW_STOCK|OUT_OF_STOCK)$`)

// TestAccComputeMachineType_byZoneAndType reads a size by its parts, which is
// the form the data source exists for, and checks the name it assembles as well
// as the shape it reports.
func TestAccComputeMachineType_byZoneAndType(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("zones/%s/types/%s", testAccMachineTypeZone, testAccMachineType)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeMachineType_byZoneAndType(testAccMachineTypeZone, testAccMachineType),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "name", name),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "zone", testAccMachineTypeZone),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "type", testAccMachineType),
					// The ID is the resource name, which is what
					// cbws_compute_machine.type takes.
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "id", name),
					// Deliberately a bound rather than an exact figure: the
					// sizes of a type are the platform's to change, and a test
					// that pinned them would fail on a repricing rather than on
					// a defect. That every one of them is present and non-zero
					// is the claim worth making, because a read mask that
					// dropped a field would show up as exactly zero.
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "cpu",
						regexp.MustCompile(`^[1-9][0-9]*$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "memory_mb",
						regexp.MustCompile(`^[1-9][0-9]*$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "ephemeral_disk_gb",
						regexp.MustCompile(`^[1-9][0-9]*$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "stock_status",
						testAccStockStatus),
				),
			},
		},
	})
}

// TestAccComputeMachineType_byName reads the same size by its full name and
// checks that the zone and the type come back split out of it.
func TestAccComputeMachineType_byName(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("zones/%s/types/%s", testAccMachineTypeZone, testAccMachineType)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeMachineType_byName(name),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "zone", testAccMachineTypeZone),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "type", testAccMachineType),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_type.acceptance", "id", name),
				),
			},
		},
	})
}

// TestAccComputeMachineType_missing is the case the whole feature is for. A
// machine type that does not exist has to stop the plan, so the step expects an
// error and never reaches an apply.
//
// The pattern asserts the provider's own not-found wording as well as the type
// name, so the case fails if the read ever stops recognising a missing type and
// merely relays whatever the service said. Whitespace is matched loosely
// because Terraform wraps a diagnostic across lines.
func TestAccComputeMachineType_missing(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config:      testAccComputeMachineType_byZoneAndType(testAccMachineTypeZone, "tf-test-no-such-type"),
				ExpectError: regexp.MustCompile(`(?s)tf-test-no-such-type.*could\s+not\s+be\s+found`),
			},
		},
	})
}

// TestAccComputeMachineTypes_list reads a whole zone. The assertions are about
// the shape of the answer rather than its contents: which sizes a zone offers
// is the platform's to decide, and pinning the count or a position would make
// this fail whenever a type was added.
func TestAccComputeMachineTypes_list(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeMachineTypes_list(testAccMachineTypeZone),
				Check: resource.ComposeTestCheckFunc(
					// The ID is the parent, so it is the same on every read of
					// the same zone however the catalogue moves underneath.
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "id",
						"zones/"+testAccMachineTypeZone),
					// A zone with no machine types at all would mean the parent
					// never reached the service, which is the failure this
					// listing is most likely to have.
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "machine_types.#",
						regexp.MustCompile(`^[1-9][0-9]*$`)),
					// Every entry belongs to the zone that was asked for, which
					// is the other half of the same check.
					resource.TestCheckResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.zone",
						testAccMachineTypeZone),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.name",
						regexp.MustCompile(`^zones/`+testAccMachineTypeZone+`/types/.+$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.cpu",
						regexp.MustCompile(`^[1-9][0-9]*$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.stock_status",
						testAccStockStatus),
				),
			},
		},
	})
}

// TestAccComputeMachineTypes_feedsAMachineType takes the first size out of the
// listing and resolves it with the singular data source. That is the composition
// a configuration picking a size from the catalogue would write, and it is the
// only case here that proves the two agree about how a name is spelled.
func TestAccComputeMachineTypes_feedsAMachineType(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeMachineTypes_feedsAMachineType(testAccMachineTypeZone),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(
						"data.cbws_compute_machine_type.acceptance", "name",
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.name"),
					resource.TestCheckResourceAttrPair(
						"data.cbws_compute_machine_type.acceptance", "cpu",
						"data.cbws_compute_machine_types.acceptance", "machine_types.0.cpu"),
				),
			},
		},
	})
}

func testAccComputeMachineType_byZoneAndType(zone, machineType string) string {
	return fmt.Sprintf(`
data "cbws_compute_machine_type" "acceptance" {
  zone = "%s"
  type = "%s"
}
`, zone, machineType)
}

func testAccComputeMachineType_byName(name string) string {
	return fmt.Sprintf(`
data "cbws_compute_machine_type" "acceptance" {
  name = "%s"
}
`, name)
}

func testAccComputeMachineTypes_list(zone string) string {
	return fmt.Sprintf(`
data "cbws_compute_machine_types" "acceptance" {
  zone = "%s"
}
`, zone)
}

func testAccComputeMachineTypes_feedsAMachineType(zone string) string {
	return fmt.Sprintf(`
data "cbws_compute_machine_types" "acceptance" {
  zone = "%s"
}

data "cbws_compute_machine_type" "acceptance" {
  name = data.cbws_compute_machine_types.acceptance.machine_types[0].name
}
`, zone)
}
