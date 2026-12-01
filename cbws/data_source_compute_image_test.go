package cbws

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Acceptance coverage for the two image data sources.
//
// Both create nothing, so there is no sweeper and nothing to leak. What they
// prove is the part the unit tests cannot: that the compute client reaches
// GetImage and ListImages, that the names the provider builds are the names the
// service serves, and that an image which is not there fails the plan rather
// than the apply.
//
// The suite reads the platform catalogue and the image the machine suite builds
// on, so the two agree about what a real image looks like.

const (
	testAccImageProject = "undercloud"
	testAccImage        = "ubuntu-2404-lts"
)

// TestAccComputeImage_byProjectAndImage reads an image by its parts, which is
// the form the data source exists for, and checks the name it assembles.
func TestAccComputeImage_byProjectAndImage(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("projects/%s/images/%s", testAccImageProject, testAccImage)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeImage_byProjectAndImage(testAccImageProject, testAccImage),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "name", name),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "project", testAccImageProject),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "image", testAccImage),
					// The ID is the resource name, which is what
					// cbws_compute_machine.image takes.
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "id", name),
					// Nothing else is set, and that is the assertion. The
					// service fills in only the name and the parent, so an
					// attribute for the family it could report would read back
					// empty on every image.
					resource.TestCheckNoResourceAttr(
						"data.cbws_compute_image.acceptance", "family"),
				),
			},
		},
	})
}

// TestAccComputeImage_byName reads the same image by its full name and checks
// that the project and the short name come back split out of it.
func TestAccComputeImage_byName(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("projects/%s/images/%s", testAccImageProject, testAccImage)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeImage_byName(name),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "project", testAccImageProject),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "image", testAccImage),
					resource.TestCheckResourceAttr(
						"data.cbws_compute_image.acceptance", "id", name),
				),
			},
		},
	})
}

// TestAccComputeImage_missing is the case the whole feature is for. An image
// that does not exist has to stop the plan, so the step expects an error and
// never reaches an apply.
//
// The pattern asserts the provider's own not-found wording as well as the image
// name, so the case fails if the read ever stops recognising a missing image and
// merely relays whatever the service said. That is what makes it load-bearing:
// the read only recognises a missing image while compute answers NotFound, and
// compute's default mapping for an absent image is FailedPrecondition, which the
// GetImage handler overrides precisely because a get of something absent found
// nothing. Whitespace is matched loosely because Terraform wraps a diagnostic
// across lines.
func TestAccComputeImage_missing(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config:      testAccComputeImage_byProjectAndImage(testAccImageProject, "tf-test-no-such-image"),
				ExpectError: regexp.MustCompile(`(?s)tf-test-no-such-image.*could\s+not\s+be\s+found`),
			},
		},
	})
}

// TestAccComputeImages_list reads the platform catalogue. The assertions are
// about the shape of the answer rather than its contents: which images the
// platform offers is its own to decide, and pinning the count or a position
// would make this fail whenever one was added or retired.
func TestAccComputeImages_list(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeImages_list(),
				Check: resource.ComposeTestCheckFunc(
					// The ID does not name a project, because which project
					// serves the platform catalogue is the service's to change.
					resource.TestCheckResourceAttr(
						"data.cbws_compute_images.acceptance", "id", "images"),
					// An empty catalogue would mean the listing never reached
					// the service, which is the failure this is most likely to
					// have. The service pages ten at a time and offers more than
					// that, so a count above ten is also what proves the
					// paginator is drained rather than read once.
					resource.TestMatchResourceAttr(
						"data.cbws_compute_images.acceptance", "images.#",
						regexp.MustCompile(`^([1-9][0-9]|[1-9][0-9]{2,})$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_images.acceptance", "images.0.name",
						regexp.MustCompile(`^projects/[^/]+/images/.+$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_images.acceptance", "images.0.project",
						regexp.MustCompile(`^.+$`)),
					resource.TestMatchResourceAttr(
						"data.cbws_compute_images.acceptance", "images.0.image",
						regexp.MustCompile(`^.+$`)),
				),
			},
		},
	})
}

// TestAccComputeImages_feedsAnImage takes the first image out of the catalogue
// and resolves it with the singular data source. That is the composition a
// configuration picking an image from the catalogue would write, and it is the
// only case here that proves the two agree about how a name is spelled.
func TestAccComputeImages_feedsAnImage(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccComputeImages_feedsAnImage(),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrPair(
						"data.cbws_compute_image.acceptance", "name",
						"data.cbws_compute_images.acceptance", "images.0.name"),
					resource.TestCheckResourceAttrPair(
						"data.cbws_compute_image.acceptance", "project",
						"data.cbws_compute_images.acceptance", "images.0.project"),
				),
			},
		},
	})
}

// TestAccComputeImage_feedsAMachinePlan is the composition the feature is for:
// the resolved name reaching cbws_compute_machine.image.
//
// It stops at the plan. PlanOnly runs the plan and returns without applying, so
// no machine is ever built, which is what keeps this suite cheap enough to run
// on every pipeline rather than sitting with the compute suite that provisions
// one. Data sources are read during that plan, so the composition is genuinely
// exercised: what it proves is that the data source's `name` is a value the
// machine resource accepts in the argument it otherwise takes as a literal.
//
// ExpectNonEmptyPlan, because a plan that creates a machine is by definition not
// empty and PlanOnly treats a non-empty plan as a failure otherwise.
func TestAccComputeImage_feedsAMachinePlan(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config:             testAccComputeImage_feedsAMachinePlan(testAccImageProject, testAccImage),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func testAccComputeImage_byProjectAndImage(project, image string) string {
	return fmt.Sprintf(`
data "cbws_compute_image" "acceptance" {
  project = "%s"
  image   = "%s"
}
`, project, image)
}

func testAccComputeImage_byName(name string) string {
	return fmt.Sprintf(`
data "cbws_compute_image" "acceptance" {
  name = "%s"
}
`, name)
}

func testAccComputeImages_list() string {
	return `
data "cbws_compute_images" "acceptance" {}
`
}

func testAccComputeImages_feedsAnImage() string {
	return `
data "cbws_compute_images" "acceptance" {}

data "cbws_compute_image" "acceptance" {
  name = data.cbws_compute_images.acceptance.images[0].name
}
`
}

func testAccComputeImage_feedsAMachinePlan(project, image string) string {
	return fmt.Sprintf(`
data "cbws_compute_image" "acceptance" {
  project = "%s"
  image   = "%s"
}

data "cbws_compute_machine_type" "acceptance" {
  zone = "%s"
  type = "%s"
}

resource "cbws_compute_machine" "acceptance" {
  machine_id = "tf-test-image-plan-only"
  type       = data.cbws_compute_machine_type.acceptance.name
  image      = data.cbws_compute_image.acceptance.name
}
`, project, image, testAccMachineTypeZone, testAccMachineType)
}
