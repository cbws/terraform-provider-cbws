package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"testing"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

func init() {
	resource.AddTestSweepers("ServiceManagementService", &resource.Sweeper{
		Name: "ServiceManagementService",
		F:    testSweepServiceManagementService,
	})
}

// testServiceDomain is where test service definitions live.
//
// It has to be a domain CBWS does not reserve: registering under a reserved
// suffix such as cbws.cloud or cbws.xyz additionally needs
// Service/createReserved, which is checked on Service Management's own service
// resource and which no test identity holds. example.com is the documentation
// domain, so a name under it can never collide with a real service either.
const testServiceDomain = "tf.example.com"

// testSweepServiceManagementService removes service definitions left behind by
// a failed run.
//
// Two things make this sweeper different from the others. It scopes to the
// acceptance project, because a definition is listed by its producer and an
// unscoped list is not something the API offers. And it has to delete
// dependents before dependencies: the server refuses to delete a definition
// another one depends on, so a fixed order would refuse half the time depending
// on which name came back first.
func testSweepServiceManagementService(region string) error {
	config, err := sharedConfigForRegion(region)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error getting shared config for region: %s", err)

		return err
	}

	if err := config.LoadAndValidate(context.Background()); err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error loading: %s", err)

		return err
	}

	project := getTestProjectFromEnv()
	paginator := config.clientServiceManagement.PaginateServices(project)
	edges, err := pagination.Iterate(context.Background(), paginator)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] Error listing services: %s", err)

		// An account that cannot list service definitions cannot have created
		// any, so a listing failure means there is nothing to clean rather
		// than a leak to report. Log and continue, as the other sweepers do.
		return nil
	}

	// The definitions this sweeper owns, with the dependencies it will have to
	// order around. Anything without a test prefix is left alone, including as
	// a dependency: a test service depending on a real one is deleted first
	// anyway, which is the order that works.
	dependencies := map[string][]string{}
	for _, edge := range edges {
		service := edge.Node.(service_management.Service)
		if !isSweepableTestResource(service.ServiceName) {
			log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test service: %s", service.Name)

			continue
		}

		names := make([]string, 0, len(service.Dependencies))
		for _, dependency := range service.Dependencies {
			name, err := service_management.ServiceNameFromResource(dependency)
			if err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Skipping unreadable dependency %q of %s: %s", dependency, service.Name, err)

				continue
			}
			names = append(names, name)
		}
		dependencies[service.ServiceName] = names
	}

	var refused []string

	// Each pass deletes every remaining definition that nothing else remaining
	// depends on, which is at least one as long as the graph is acyclic, and
	// the server refuses a cycle. A definition that will not delete is reported
	// rather than tried again: the refusal means something is still using it,
	// and repeating the call cannot change that.
	for len(dependencies) > 0 {
		deletable := deletableServices(dependencies)
		if len(deletable) == 0 {
			for name := range dependencies {
				refused = append(refused, fmt.Sprintf("%s (nothing in the sweep can be deleted first)", name))
			}

			break
		}

		for _, name := range deletable {
			log.Printf("[INFO][SWEEPER_LOG] Sweeping service: %s", name)

			err := config.clientServiceManagement.DeleteService(context.Background(), name)
			switch {
			case err == nil, status.Code(err) == codes.NotFound:
			case status.Code(err) == codes.FailedPrecondition:
				// The server-side guard: a project still has the service
				// enabled, or something outside the sweep depends on it.
				// Deleting it would disable it everywhere at once, so the
				// refusal is correct and the leftover needs a person.
				log.Printf("[INFO][SWEEPER_LOG] Refused to delete %s: %s", name, err)
				refused = append(refused, fmt.Sprintf("%s (%s)", name, err))
			default:
				log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete service %s: %s", name, err)
				refused = append(refused, fmt.Sprintf("%s (%s)", name, err))
			}

			delete(dependencies, name)
		}
	}

	if len(refused) > 0 {
		return fmt.Errorf("could not sweep %d service definition(s): %s", len(refused), strings.Join(refused, ", "))
	}

	return nil
}

// deletableServices returns the definitions nothing else in the set depends on,
// which are the only ones the server will delete right now.
func deletableServices(dependencies map[string][]string) []string {
	depended := map[string]bool{}
	for _, names := range dependencies {
		for _, name := range names {
			depended[name] = true
		}
	}

	var deletable []string
	for name := range dependencies {
		if !depended[name] {
			deletable = append(deletable, name)
		}
	}

	return deletable
}

// TestAccSMService_create covers the whole life of a definition: registered,
// changed in place, imported with an empty plan, and destroyed.
//
// The dependency is part of it rather than a test of its own, because it is
// what exercises the delete guard: Terraform has to destroy the dependent
// before the service it depends on, and a definition that got the reference
// wrong would fail the destroy rather than the apply.
func TestAccSMService_create(t *testing.T) {
	t.Parallel()

	project := getTestProjectFromEnv()
	base := fmt.Sprintf("%s-%d", testPrefix, randInt(t))
	dependency := fmt.Sprintf("%s-dep.%s", base, testServiceDomain)
	service := fmt.Sprintf("%s.%s", base, testServiceDomain)

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: testAccServiceManagementService_create(dependency, service),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckServiceManagementServiceExists("cbws_service_management_service.acceptance", service),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "name", "services/"+service),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "title", "Terraform acceptance"),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "description", "Widgets for the acceptance suite."),
					// Unset in the configuration, so this is the provider-level
					// project landing in state through getProject.
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "producer_project", project),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "service_agent_role", "acceptance-agent"),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "service_agent_domain_label", "tf-test"),
					resource.TestCheckTypeSetElemAttr("cbws_service_management_service.acceptance", "dependencies.*", dependency),
				),
			},
			// Everything mutable at once: the title, the agent role, the
			// description and the dependency set, the last two emptied rather
			// than changed, since clearing is the case an update mask gets
			// wrong. A field left out of the mask is left alone by the server,
			// so an option that skipped itself when empty could set a value and
			// never unset it.
			{
				Config: testAccServiceManagementService_update(dependency, service),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckServiceManagementServiceExists("cbws_service_management_service.acceptance", service),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "title", "Terraform acceptance, renamed"),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "service_agent_role", "acceptance-agent-2"),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "description", ""),
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "dependencies.#", "0"),
					// Untouched by the update, and the one the API refuses to
					// change. A plan that replaced the service would fail this
					// by recreating it with the same value, so the check that
					// matters is the empty plan the import step demands.
					resource.TestCheckResourceAttr("cbws_service_management_service.acceptance", "service_agent_domain_label", "tf-test"),
				),
			},
			// ImportStateVerify is what catches Read failing to set an
			// attribute Create sets. On service_name or
			// service_agent_domain_label that is not cosmetic: both are
			// ForceNew, so the next plan would destroy and recreate a service
			// every project on the platform may be using.
			{
				ResourceName:      "cbws_service_management_service.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCheckServiceManagementServiceExists(r, serviceName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("Not found: %s", r)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No ID is set")
		}

		if want := service_management.ResourceName(serviceName); rs.Primary.ID != want {
			return fmt.Errorf("Expected ID %q in state, got %q", want, rs.Primary.ID)
		}

		config := testAccProvider.Meta().(*Config)
		service, err := config.clientServiceManagement.GetService(context.Background(), serviceName)
		if err != nil {
			return fmt.Errorf("could not read back service %s: %w", serviceName, err)
		}
		if service.ServiceName != serviceName {
			return fmt.Errorf("Expected service %q, got %q", serviceName, service.ServiceName)
		}

		return nil
	}
}

func testAccServiceManagementService_create(dependency, service string) string {
	return fmt.Sprintf(`
resource "cbws_service_management_service" "dependency" {
  service_name = "%s"
  title        = "Terraform acceptance dependency"
}

resource "cbws_service_management_service" "acceptance" {
  service_name = "%s"
  title        = "Terraform acceptance"
  description  = "Widgets for the acceptance suite."

  service_agent_role         = "acceptance-agent"
  service_agent_domain_label = "tf-test"

  dependencies = [cbws_service_management_service.dependency.service_name]
}
`, dependency, service)
}

func testAccServiceManagementService_update(dependency, service string) string {
	return fmt.Sprintf(`
resource "cbws_service_management_service" "dependency" {
  service_name = "%s"
  title        = "Terraform acceptance dependency"
}

resource "cbws_service_management_service" "acceptance" {
  service_name = "%s"
  title        = "Terraform acceptance, renamed"

  service_agent_role         = "acceptance-agent-2"
  service_agent_domain_label = "tf-test"
}
`, dependency, service)
}
