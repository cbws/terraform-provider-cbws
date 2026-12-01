package cbws

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"

	"go.cbws.cloud/api/projects/v1alpha1"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var (
	name       = "Terraform Acceptance Tests"
	testPrefix = "tf-test"
)

func init() {
	resource.AddTestSweepers("Project", &resource.Sweeper{
		Name:         "Project",
		F:            testSweepProject,
		Dependencies: []string{"ProjectService"},
	})
}

func testSweepProject(region string) error {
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

	paginator := config.clientProjects.PaginateProjects()
	projects, err := pagination.Iterate(context.Background(), paginator)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing projects: %s", err)
		return nil
	}
	for _, edge := range projects {
		project := edge.Node.(*v1alpha1.Project)
		projectName := strings.Split(project.Name, "/")[1]
		if !strings.HasPrefix(projectName, testPrefix) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test project: %s", project.Name)

			continue
		}

		log.Printf("[INFO][SWEEPER_LOG] Sweeping project: %s", project.Name)

		_, err := config.clientProjects.DeleteProject(context.Background(), projectName)
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete project %s: %s", projectName, err)
			continue
		}
	}

	return nil
}

// Test that a Project resource can be created and an IAM policy
// associated
func TestAccProject_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			// This step creates a new project
			{
				Config: testAccProject_create(pid, name, org),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckProjectExists("cbws_project.acceptance", pid),
				),
			},
			// Re-importing the project just created is the closest a test can get
			// to the real case, adopting a project that was created out of band.
			// This is what catches the importer failing to parse its own ID: the
			// read looks the project up by the "project" attribute, so an importer
			// that does not set it asks the API for an empty name and the platform
			// answers with a permission error.
			{
				ResourceName:      "cbws_project.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccProject_updateDisplayName is the case that proves display_name is no
// longer ForceNew. The assertion that carries the weight is the unique_id, not
// the display name: a replaced project would come back with a new UUID, so an
// unchanged one is what says the project was modified in place rather than
// destroyed and recreated. The framework's own empty-plan check after the step
// covers the other half, that the new value round-trips through Read.
func TestAccProject_updateDisplayName(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	updatedName := name + " (renamed)"

	var uniqueID string

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProject_create(pid, name, org),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckProjectExists("cbws_project.acceptance", pid),
					resource.TestCheckResourceAttr("cbws_project.acceptance", "display_name", name),
					testAccCaptureProjectAttr("cbws_project.acceptance", "unique_id", &uniqueID),
				),
			},
			{
				Config: testAccProject_create(pid, updatedName, org),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckProjectExists("cbws_project.acceptance", pid),
					resource.TestCheckResourceAttr("cbws_project.acceptance", "display_name", updatedName),
					resource.TestCheckResourceAttrPtr("cbws_project.acceptance", "unique_id", &uniqueID),
				),
			},
		},
	})
}

// testAccCaptureProjectAttr stores an attribute from one step so a later step
// can compare against it, which TestCheckResourceAttrPtr then does by pointer
// because the value is not known when the case is written.
func testAccCaptureProjectAttr(r, attr string, into *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("Not found: %s", r)
		}

		value, ok := rs.Primary.Attributes[attr]
		if !ok || value == "" {
			return fmt.Errorf("%s has no %s to capture", r, attr)
		}

		*into = value

		return nil
	}
}

func testAccCheckProjectExists(r, pid string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("Not found: %s", r)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		projectId := fmt.Sprintf("projects/%s", pid)
		if rs.Primary.ID != projectId {
			return fmt.Errorf("Expected project %q to match ID %q in state", projectId, rs.Primary.ID)
		}

		return nil
	}
}

func testAccProject_create(pid, name, org string) string {
	return fmt.Sprintf(`
resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "%s"
  organization = "%s"
}
`, pid, name, org)
}

func skipIfEnvNotSet(t *testing.T, envs ...string) {
	if t == nil {
		log.Printf("[DEBUG] Not running inside of test - skip skipping")
		return
	}

	for _, k := range envs {
		if os.Getenv(k) == "" {
			t.Skipf("Environment variable %s is not set", k)
		}
	}
}
