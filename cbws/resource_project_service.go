package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/service_usage"
)

// resourceProjectService returns a *schema.Resource that allows a customer
// to enable services on CBWS projects.
func resourceProjectService() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "Enables a CBWS service on a project. A service must be enabled before its " +
			"resources can be created, so most configurations depend on one of these. Destroying " +
			"the resource disables the service again.",

		CreateContext: withDiag(resourceProjectServiceCreate),
		ReadContext:   withDiag(resourceProjectServiceRead),
		DeleteContext: withDiag(resourceProjectServiceDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceProjectServiceImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Second),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Delete: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the enablement, " +
					"`projects/{project}/services/{service}`.",
			},
			"project": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateProjectName(),
				Description: "The project to enable the service on. Changing this forces the service " +
					"to be enabled on the new project and disabled on the old one.",
			},
			"service": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateHostname(),
				Description: "The service to enable, named by its API hostname, for example " +
					"`compute.cbws.cloud`. Changing this forces a new enablement to be created.",
			},
		},
	}
}

// projectServiceName is the resource name of an enablement, which is also the
// Terraform ID.
func projectServiceName(project, serviceName string) string {
	return fmt.Sprintf("projects/%s/services/%s", project, serviceName)
}

// lookupProjectService finds a service in a project's service list, returning
// nil when the project does not offer it at all.
//
// Service usage exposes no Get, only List, so both Create and Read have to
// paginate and match on the service's configured name. They differ only in what
// they do with a miss: Create refuses, Read treats it as drift.
func lookupProjectService(ctx context.Context, config *Config, project, serviceName string) (service_usage.Service, error) {
	paginator := config.clientServiceUsage.PaginateServices(project)
	services, err := pagination.Iterate(ctx, paginator)
	if err != nil {
		return nil, err
	}

	for _, edge := range services {
		service := edge.Node.(service_usage.Service)
		if service.Config.Name == serviceName {
			return service, nil
		}
	}

	return nil, nil
}

func resourceProjectServiceCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	project := d.Get("project").(string)
	serviceName := d.Get("service").(string)

	service, err := lookupProjectService(ctx, config, project, serviceName)
	if err != nil {
		return err
	}
	if service == nil {
		return fmt.Errorf("service %s could not be found", serviceName)
	}

	log.Printf("[DEBUG]: Enabling service %s on project %s", serviceName, project)

	// EnableService is idempotent server-side, since bindService short-circuits
	// when the service already has an active binding. So enabling an
	// already-enabled service succeeds, and the importer below exists to make the
	// plan honest about it rather than to make adoption possible.
	err = config.clientServiceUsage.EnableService(ctx, project, serviceName)
	if err != nil {
		return err
	}

	d.SetId(projectServiceName(project, serviceName))

	return resourceProjectServiceRead(ctx, d, meta)
}

func resourceProjectServiceRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	project := d.Get("project").(string)
	serviceName := d.Get("service").(string)

	service, err := lookupProjectService(ctx, config, project, serviceName)
	if err != nil {
		return err
	}

	// The project does not offer the service, or offers it and has it switched
	// off. Either way there is no enablement to track.
	//
	// Checked positively rather than as !Disabled(), so a service in the
	// UNSPECIFIED zero state is treated as absent instead of adopted.
	if service == nil || !service_usage.ServiceState(service.State).Enabled() {
		log.Printf("[WARN] Removing service %s on project %s because it is not enabled", serviceName, project)
		d.SetId("")

		return nil
	}

	// Create used to be the only thing that set this, so imported state differed
	// from created state and ImportStateVerify would fail on it.
	return d.Set("name", projectServiceName(project, serviceName))
}

// resourceProjectServiceImportState adopts an already-enabled service.
//
// Needed by the service IAM bootstrap rollout, whose first stage brings existing
// producer projects into Terraform using only resources that already work.
func resourceProjectServiceImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	split := strings.Split(d.Id(), "/")

	if len(split) != 4 || split[0] != "projects" || split[2] != "services" {
		return nil, status.Error(codes.InvalidArgument,
			"id should be in format of projects/{project}/services/{service}")
	}

	project := split[1]
	serviceName := split[3]

	if err := d.Set("project", project); err != nil {
		return nil, err
	}
	if err := d.Set("service", serviceName); err != nil {
		return nil, err
	}

	if err := resourceProjectServiceRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID when the service is absent or not enabled, which is
	// right for a refresh and useless as an import result: Terraform would report
	// only its generic "cannot import non-existent remote object". Name both
	// halves instead, since "offered but not enabled" is the likely mistake and
	// reads very differently from "no such service".
	if d.Id() == "" {
		return nil, fmt.Errorf(
			"service %s is not enabled on project %s, so there is nothing to import", serviceName, project)
	}

	return []*schema.ResourceData{d}, nil
}

func resourceProjectServiceDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	project := d.Get("project").(string)
	service := d.Get("service").(string)

	// Deliberately no isNotFound branch, unlike the other deletes. Two reasons:
	// service-management already returns a done operation with no error when the
	// binding is not active, so the already-disabled case succeeds without help;
	// and its NotFound is ambiguous, returned both for a service that does not
	// exist and for a principal that cannot bind the service ("indicating that
	// service doesn't exist", DisableService in service-management). Swallowing
	// the second would drop a still-enabled service out of state on a permission
	// error.
	err := config.clientServiceUsage.DisableService(ctx, project, service)
	if err != nil {
		return err
	}

	d.SetId("")

	return nil
}
