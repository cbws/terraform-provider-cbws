package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"testing"

	"go.cbws.cloud/api/projects/v1alpha1"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cbws/terraform-provider-cbws/cbws/iam"
	"github.com/cbws/terraform-provider-cbws/cbws/service_usage"
)

func init() {
	// F was testSweepProject, so this sweeper re-ran the project sweep and
	// testSweepProjectService was dead code.
	resource.AddTestSweepers("ProjectService", &resource.Sweeper{
		Name: "ProjectService",
		F:    testSweepProjectService,
	})
}

func testSweepProjectService(region string) error {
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

		log.Printf("[INFO][SWEEPER_LOG] Sweeping project service: %s", project.Name)

		sweepTestProjectServiceAccounts(config, projectName)

		servicePaginator := config.clientServiceUsage.PaginateServices(projectName)
		services, err := pagination.Iterate(context.Background(), servicePaginator)
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error listing project services: %s", err)
			return nil
		}
		for _, serviceEdge := range services {
			service := serviceEdge.Node.(service_usage.Service)
			// Only touch services the API reports as explicitly enabled. Checked
			// positively so the UNSPECIFIED zero state is left alone rather than
			// having DisableService called on it: a sweeper should act on what it
			// is sure about, not on everything it cannot rule out.
			if !service_usage.ServiceState(service.State).Enabled() {
				log.Printf("[INFO][SWEEPER_LOG] Not sweeping service %s, state is %s", service.Name, service.State)

				continue
			}

			log.Printf("[INFO][SWEEPER_LOG] Sweeping service: %s", service.Name)

			err = config.clientServiceUsage.DisableService(context.Background(), projectName, service.Config.Name)
			if err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed to disable service %s: %s", service.Name, err)
				continue
			}
		}
	}

	return nil
}

// sweepTestProjectServiceAccounts deletes every service account in a test
// project, whatever its name. Deleting a project does not delete what is in it:
// IAM refuses to disable iam.cbws.xyz while the project holds service accounts,
// and the project cannot be deleted while a service is enabled. The project is
// a test project, so everything in it belongs to the tests.
//
// The service account sweeper does not cover this, because it only looks in the
// configured test project.
func sweepTestProjectServiceAccounts(config *Config, projectName string) {
	paginator := config.clientIAM.PaginateServiceAccounts(iam.WithListServiceAccountsProject(projectName))
	serviceAccounts, err := pagination.Iterate(context.Background(), paginator)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing service accounts of %s: %s", projectName, err)

		return
	}

	for _, edge := range serviceAccounts {
		serviceAccount := edge.Node.(iam.ServiceAccount)

		log.Printf("[INFO][SWEEPER_LOG] Sweeping service account: %s", serviceAccount.Email)

		err := config.clientIAM.DeleteServiceAccount(context.Background(), serviceAccount.Email, iam.WithDeleteServiceAccountProject(projectName))
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete service account %s: %s", serviceAccount.Email, err)
		}
	}
}

// Test that a Project service resource can be created
func TestAccProjectService_create(t *testing.T) {
	t.Parallel()

	org := getTestOrgFromEnv(t)
	pid := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	service := "iam.cbws.xyz"
	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectService_create(pid, name, org, service),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckProjectExists("cbws_project.acceptance", pid),
					testAccCheckProjectServiceExists("cbws_project_service.acceptance", pid, service),
				),
			},
			// Re-importing the enablement just created is the closest a test can
			// get to the rollout's actual case, adopting a service that was
			// already enabled out of band. ImportStateVerify is what catches
			// Read failing to set an attribute that Create sets, which is how
			// `name` was missing.
			{
				ResourceName:      "cbws_project_service.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCheckProjectServiceExists(r, pid, service string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("Not found: %s", r)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		projectId := fmt.Sprintf("projects/%s/services/%s", pid, service)
		if rs.Primary.ID != projectId {
			return fmt.Errorf("Expected project %q to match ID %q in state", projectId, rs.Primary.ID)
		}

		return nil
	}
}

func testAccProjectService_create(pid, name, org, service string) string {
	return fmt.Sprintf(`
resource "cbws_project" "acceptance" {
  project      = "%s"
  display_name = "%s"
  organization = "%s"
}

resource "cbws_project_service" "acceptance" {
  project      = cbws_project.acceptance.project
  service      = "%s"
}
`, pid, name, org, service)
}
