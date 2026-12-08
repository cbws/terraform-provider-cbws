package cbws

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// resourceServiceManagementService declares a service definition: the registry
// entry that says a service exists on the platform at all.
//
// Not to be confused with cbws_project_service, which enables an existing
// service on a consumer project. The two names are close and the difference is
// not, so both descriptions say which one they are. This one is producer data
// and there is one of them per service on the whole platform; that one is
// consumer data and there is one per (project, service) pair.
func resourceServiceManagementService() *schema.Resource {
	resource := serviceManagementServiceResource()

	if internalBuild && internalServiceManagementServiceSchema != nil {
		for name, attribute := range internalServiceManagementServiceSchema() {
			resource.Schema[name] = attribute
		}
	}

	return resource
}

// The fields of a definition that only the internal build offers, because the
// public protos leave them out. resource_service_management_service_internal.go
// sets these; the published source leaves that file out, so there they stay nil
// and the resource is the public one.
var (
	internalServiceManagementServiceSchema func() map[string]*schema.Schema
	internalServiceManagementServiceCreate func(d *schema.ResourceData) []service_management.CreateServiceOption
	internalServiceManagementServiceUpdate func(d *schema.ResourceData) []service_management.UpdateServiceOption
	internalServiceManagementServiceData   func(service service_management.Service, d *schema.ResourceData) error
)

func serviceManagementServiceResource() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A service definition: the registry entry that says a service exists on the " +
			"platform, who produces it, and what enabling it entails. This is the producer's " +
			"side of Service Management, and the `services/{service}` resource that a service's " +
			"IAM policy hangs off. To enable an already registered service on a project, use " +
			"`cbws_project_service` instead. Registering a name under a suffix CBWS reserves, " +
			"`cbws.cloud` and `cbws.xyz` among them, additionally needs a platform-held " +
			"permission that no customer holds.",

		CreateContext: withDiag(resourceServiceManagementServiceCreate),
		ReadContext:   withDiag(resourceServiceManagementServiceRead),
		UpdateContext: withDiag(resourceServiceManagementServiceUpdate),
		DeleteContext: withDiag(resourceServiceManagementServiceDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceServiceManagementServiceImportState,
		},

		// Every call here is synchronous: the API returns the stored definition
		// rather than a long-running operation, because registration is a row
		// and a parent link and nothing that can take minutes. So these bound a
		// single request, not a wait.
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the definition, `services/{service}`. This " +
					"is what an IAM policy for the service is attached to, and what the " +
					"`cbws_service_management_service_iam_*` resources and another definition's " +
					"`dependencies` refer to.",
			},
			"service_name": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateServiceHostname(),
				Description: "The service's API hostname, for example `compute.cbws.cloud`. This is " +
					"the identity of the service everywhere else on the platform and is globally " +
					"unique. Changing it forces a new definition to be created.",
			},
			"title": {
				Type:     schema.TypeString,
				Required: true,
				Description: "Human readable product title, for example `Compute service`. This is " +
					"what a consumer sees when listing services. Can be changed in place.",
			},
			"description": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validation.StringLenBetween(0, 128),
				Description: "One sentence of customer-facing prose describing what the service " +
					"does, for example `Provision and manage scalable, high-performance machines " +
					"for your workloads.` At most 128 characters, which is the column width.\n\n" +
					"Unlike `title`, this leaves Service Management: resource accounting renders " +
					"it into the usage document a customer sees. So clearing it is visible " +
					"outside the platform, not only to the producer. Can be changed in place, " +
					"and an empty value removes it.",
			},
			// Computed as well as Optional, because the server always holds a
			// stage: a definition created without one is stored as INTERNAL, and
			// that has to read back without planning a change to absent.
			"launch_stage": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.StringInSlice(service_management.LaunchStageNames(), false),
				Description: "The service's launch stage, as the CBWS launch stages standard defines " +
					"it: one of `INTERNAL`, `PRIVATE_PREVIEW`, `PREVIEW` or `GA`. Defaults to " +
					"`INTERNAL` on create. Can be changed in place. Removing the attribute keeps " +
					"the stored stage rather than resetting it, because a stage can be changed " +
					"but not removed.\n\n" +
					"The stage is a label for consumers and documentation only. It does not " +
					"decide who may enable the service: that is the `Service/bind` grant on the " +
					"service's IAM policy.",
			},
			"producer_project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project that produces this service. Defaults to the provider's " +
					"`project`. Immutable, and changing it forces a new definition to be created: " +
					"it is the policy parent of the service resource and the project whose " +
					"Accounts API vends this service's agent tokens, so moving it is a migration " +
					"rather than an edit.",
			},
			"service_agent_role": {
				Type:         schema.TypeString,
				Optional:     true,
				RequiredWith: []string{"service_agent_domain_label"},
				ValidateFunc: validateServiceAgentRole(),
				Description: "Role granted to this service's agent on the consumer project. Takes " +
					"either of two spellings, and **never** carries a `roles/` prefix:\n\n" +
					"- a **service-scoped role**, written in full as " +
					"`services/{service}/roles/{role}`, for example " +
					"`services/compute.cbws.cloud/roles/serviceAgent`. Prefer this for a new " +
					"service, since the role then belongs to the service it serves. It must be a " +
					"role of **this** service; naming another service's role is rejected with " +
					"`InvalidArgument`, because the grant would then depend on a row this service " +
					"cannot see or change.\n" +
					"- a **base role**, written as a bare name such as `compute.serviceAgent`. " +
					"Base roles have no owning service, so they cannot be created through any API " +
					"and have to exist already. This remains the only way to point an agent at a " +
					"role outside the service.\n\n" +
					"Must be set together with `service_agent_domain_label`, since an agent is " +
					"only created when both are present. Changing it applies to bindings made " +
					"afterwards: consumers already bound keep the role they were granted, and " +
					"nothing reconciles them.",
			},
			"service_agent_domain_label": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				RequiredWith: []string{"service_agent_role"},
				ValidateFunc: validateServiceAgentDomainLabel(),
				Description: "Domain label for this service's agents, which are named " +
					"`service-{consumer}@{label}.agent.cbws.cloud`. Must be set together with " +
					"`service_agent_role`. Immutable, and changing it forces a new definition to " +
					"be created: it is part of the identity of every agent account already " +
					"created, so changing it in place would leave existing bindings pointing at " +
					"accounts that do not exist and token vending for them would fail.",
			},
			"dependencies": {
				Type:     schema.TypeSet,
				Optional: true,
				Elem: &schema.Schema{
					Type:         schema.TypeString,
					ValidateFunc: validateServiceHostname(),
				},
				Description: "Services that must be enabled before this one, by their API " +
					"hostnames, for example `vpc.cbws.cloud`. Replaced wholesale on " +
					"update, and a cycle is refused. A set rather than a list because the " +
					"dependency graph is unordered: a list would diff on whatever order the API " +
					"returns.",
			},
		},
	}
}

func resourceServiceManagementServiceCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	serviceName := d.Get("service_name").(string)

	producerProject, err := getProjectFromSchema("producer_project", d, config)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG] Registering service %s produced by %s", serviceName, producerProject)

	var opts []service_management.CreateServiceOption
	if description := d.Get("description").(string); description != "" {
		opts = append(opts, service_management.WithCreateServiceDescription(description))
	}
	// Left off when unset, so the server applies its own default rather than
	// the provider restating it.
	if name, ok := d.GetOk("launch_stage"); ok {
		stage, err := service_management.ParseLaunchStage(name.(string))
		if err != nil {
			return err
		}
		opts = append(opts, service_management.WithCreateServiceLaunchStage(stage))
	}
	if internalBuild && internalServiceManagementServiceCreate != nil {
		opts = append(opts, internalServiceManagementServiceCreate(d)...)
	}
	// One option for the pair, because the API treats them as one setting and
	// refuses half of it. The schema's RequiredWith already stops a
	// configuration getting this far with only one of them.
	role := d.Get("service_agent_role").(string)
	label := d.Get("service_agent_domain_label").(string)
	if role != "" || label != "" {
		opts = append(opts, service_management.WithCreateServiceAgent(role, label))
	}
	if dependencies := expandStringSet(d.Get("dependencies").(*schema.Set)); len(dependencies) > 0 {
		opts = append(opts, service_management.WithCreateServiceDependencies(dependencies))
	}

	service, err := config.clientServiceManagement.CreateService(ctx, serviceName, d.Get("title").(string), producerProject, opts...)
	if err != nil {
		return err
	}

	return resourceServiceManagementServiceData(service, d)
}

func resourceServiceManagementServiceRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	// From the ID rather than from the attribute, so that refresh and import
	// share this path: an imported resource has no configuration to read
	// service_name from.
	serviceName, err := service_management.ServiceNameFromResource(d.Id())
	if err != nil {
		return err
	}

	service, err := config.clientServiceManagement.GetService(ctx, serviceName)
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing service %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	return resourceServiceManagementServiceData(service, d)
}

func resourceServiceManagementServiceUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	serviceName, err := service_management.ServiceNameFromResource(d.Id())
	if err != nil {
		return err
	}

	var opts []service_management.UpdateServiceOption
	if d.HasChange("title") {
		opts = append(opts, service_management.WithUpdateServiceTitle(d.Get("title").(string)))
	}
	// HasChange rather than a non-empty check, so that removing the attribute
	// clears the field. The option names the path in the update mask either
	// way, which is what makes an empty value mean "unset" rather than "leave
	// alone".
	if d.HasChange("description") {
		opts = append(opts, service_management.WithUpdateServiceDescription(d.Get("description").(string)))
	}
	// Unlike description, there is no empty value to send: the attribute is
	// Computed, so removing it from the configuration plans no change at all.
	if d.HasChange("launch_stage") {
		stage, err := service_management.ParseLaunchStage(d.Get("launch_stage").(string))
		if err != nil {
			return err
		}
		opts = append(opts, service_management.WithUpdateServiceLaunchStage(stage))
	}
	if internalBuild && internalServiceManagementServiceUpdate != nil {
		opts = append(opts, internalServiceManagementServiceUpdate(d)...)
	}
	if d.HasChange("service_agent_role") {
		opts = append(opts, service_management.WithUpdateServiceAgentRole(d.Get("service_agent_role").(string)))
	}
	if d.HasChange("dependencies") {
		opts = append(opts, service_management.WithUpdateServiceDependencies(expandStringSet(d.Get("dependencies").(*schema.Set))))
	}

	// Nothing mutable moved, so there is nothing to send. Not an impossible
	// state: the SDK calls Update for a change to any attribute, and every
	// other one here is ForceNew. Sending anyway would mean an empty update
	// mask, which the API reads as "every mutable field".
	if len(opts) == 0 {
		return resourceServiceManagementServiceRead(ctx, d, meta)
	}

	log.Printf("[DEBUG] Updating service %s", serviceName)

	service, err := config.clientServiceManagement.UpdateService(ctx, serviceName, opts...)
	if err != nil {
		return err
	}

	return resourceServiceManagementServiceData(service, d)
}

func resourceServiceManagementServiceDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	serviceName, err := service_management.ServiceNameFromResource(d.Id())
	if err != nil {
		return err
	}

	log.Printf("[DEBUG] Deleting service %s", serviceName)

	// A FailedPrecondition from here is the server refusing to delete a
	// definition that projects still have enabled or that another definition
	// depends on, and it is reported rather than retried or worked around.
	// Deleting a bound service would disable it everywhere at once, silently,
	// which is precisely what that guard exists to stop.
	if err := config.clientServiceManagement.DeleteService(ctx, serviceName); err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Service %s is already gone", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	d.SetId("")

	return nil
}

func resourceServiceManagementServiceImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	// Validated before anything reaches the API, so a malformed ID is reported
	// as itself rather than as a failed request.
	if _, err := service_management.ServiceNameFromResource(d.Id()); err != nil {
		return nil, err
	}

	if err := resourceServiceManagementServiceRead(ctx, d, meta); err != nil {
		return nil, err
	}

	if d.Id() == "" {
		return nil, status.Error(codes.NotFound, "no such service, so there is nothing to import")
	}

	return []*schema.ResourceData{d}, nil
}

// resourceServiceManagementServiceData writes a definition into state.
//
// Every identifying attribute is set from the response rather than left to the
// configuration, which is what makes import work: an imported resource is read
// with nothing but its ID, and an attribute the read leaves empty would show up
// in the next plan as a change from absent to the configured value. On a
// ForceNew attribute that is a replacement.
func resourceServiceManagementServiceData(service service_management.Service, d *schema.ResourceData) error {
	// Field access rather than the generated getters: Service is a defined type
	// over *pb.Service, so it carries the fields but not the methods.
	d.SetId(service.Name)

	if err := d.Set("name", service.Name); err != nil {
		return err
	}
	if err := d.Set("service_name", service.ServiceName); err != nil {
		return err
	}
	if err := d.Set("title", service.Title); err != nil {
		return err
	}

	// The API answers with projects/{project}; the attribute holds the bare
	// project ID, as every other project attribute in this provider does.
	producerProject := strings.TrimPrefix(service.ProducerProject, "projects/")
	if err := d.Set("producer_project", producerProject); err != nil {
		return err
	}

	if err := d.Set("description", service.Description); err != nil {
		return err
	}
	// UNSPECIFIED is what a server that does not store stages answers with,
	// and it lands in state as empty rather than as a stage the server does not
	// hold. A configuration that sets one then keeps planning the change, which
	// is the honest answer while the stage is not stored.
	if err := d.Set("launch_stage", service_management.LaunchStageName(service.LaunchStage)); err != nil {
		return err
	}
	if internalBuild && internalServiceManagementServiceData != nil {
		if err := internalServiceManagementServiceData(service, d); err != nil {
			return err
		}
	}
	if err := d.Set("service_agent_role", service.ServiceAgentRole); err != nil {
		return err
	}
	if err := d.Set("service_agent_domain_label", service.ServiceAgentDomainLabel); err != nil {
		return err
	}

	// Dependencies come back as services/{service} names and the attribute
	// holds bare hostnames, matching service_name.
	dependencies := make([]string, 0, len(service.Dependencies))
	for _, dependency := range service.Dependencies {
		name, err := service_management.ServiceNameFromResource(dependency)
		if err != nil {
			return err
		}
		dependencies = append(dependencies, name)
	}

	return d.Set("dependencies", dependencies)
}
