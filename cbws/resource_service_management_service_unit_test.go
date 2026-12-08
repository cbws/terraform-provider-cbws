package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	pb "go.cbws.cloud/api/service_management/service_management/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// The state a Read writes has to be complete enough that the plan after an
// import is empty. Every attribute here comes from the response rather than
// from the configuration, because an imported resource has no configuration,
// and an attribute left empty shows up in the next plan as a change from absent
// to the configured value: on service_name or service_agent_domain_label, both
// ForceNew, that is a destroy and recreate of a live service.
func TestServiceManagementServiceDataFillsEveryAttribute(t *testing.T) {
	d := schema.TestResourceDataRaw(t, resourceServiceManagementService().Schema, map[string]interface{}{})

	service := service_management.Service(&pb.Service{
		Name:                    "services/widgets.example.com",
		ServiceName:             "widgets.example.com",
		Title:                   "Widgets",
		ProducerProject:         "projects/my-project",
		Description:             "Widgets, on demand.",
		LaunchStage:             pb.LaunchStage_LAUNCH_STAGE_PRIVATE_PREVIEW,
		ServiceAgentRole:        "widget-agent",
		ServiceAgentDomainLabel: "widgets",
		Dependencies:            []string{"services/compute.cbws.cloud", "services/vpc.cbws.cloud"},
	})

	if err := resourceServiceManagementServiceData(service, d); err != nil {
		t.Fatalf("resourceServiceManagementServiceData: %v", err)
	}

	if d.Id() != "services/widgets.example.com" {
		t.Errorf("got ID %q, want the resource name", d.Id())
	}

	for attribute, want := range map[string]string{
		"name":                       "services/widgets.example.com",
		"service_name":               "widgets.example.com",
		"title":                      "Widgets",
		"description":                "Widgets, on demand.",
		"launch_stage":               "PRIVATE_PREVIEW",
		"service_agent_role":         "widget-agent",
		"service_agent_domain_label": "widgets",
		// The bare project ID, as every other project attribute in this
		// provider holds, rather than the projects/{project} the API answers
		// with.
		"producer_project": "my-project",
	} {
		if got := d.Get(attribute).(string); got != want {
			t.Errorf("got %s = %q, want %q", attribute, got, want)
		}
	}

	dependencies := d.Get("dependencies").(*schema.Set)
	if dependencies.Len() != 2 {
		t.Fatalf("got %d dependencies, want 2", dependencies.Len())
	}
	for _, want := range []string{"compute.cbws.cloud", "vpc.cbws.cloud"} {
		if !dependencies.Contains(want) {
			// Stored as bare hostnames, matching service_name, so that a
			// configuration naming one reads the same either way round.
			t.Errorf("want dependency %q as a bare hostname, got %v", want, dependencies.List())
		}
	}
}

// A definition with no agent and no dependencies is the common case, and the
// empty values have to land in state as empty rather than as whatever was there
// before.
func TestServiceManagementServiceDataClearsAbsentFields(t *testing.T) {
	d := schema.TestResourceDataRaw(t, resourceServiceManagementService().Schema, map[string]interface{}{
		"service_name":               "widgets.example.com",
		"description":                "Stale prose a customer would still be reading.",
		"launch_stage":               "GA",
		"service_agent_role":         "stale",
		"service_agent_domain_label": "stale",
		"dependencies":               []interface{}{"stale.example.com"},
	})

	service := service_management.Service(&pb.Service{
		Name:            "services/widgets.example.com",
		ServiceName:     "widgets.example.com",
		Title:           "Widgets",
		ProducerProject: "projects/my-project",
	})

	if err := resourceServiceManagementServiceData(service, d); err != nil {
		t.Fatalf("resourceServiceManagementServiceData: %v", err)
	}

	// launch_stage among them: UNSPECIFIED is what a server that does not store
	// stages answers with, and state must not go on claiming a stage the server
	// does not hold.
	for _, attribute := range []string{"description", "launch_stage", "service_agent_role", "service_agent_domain_label"} {
		if got := d.Get(attribute).(string); got != "" {
			t.Errorf("got %s = %q, want it cleared", attribute, got)
		}
	}
	if got := d.Get("dependencies").(*schema.Set).Len(); got != 0 {
		t.Errorf("got %d dependencies, want them cleared", got)
	}
}

func TestServiceManagementServiceSchemaIsImmutableWhereTheAPIIs(t *testing.T) {
	resource := resourceServiceManagementService()

	// The three the API refuses to update. Each has a reason beyond tidiness:
	// service_name is the service's identity everywhere on the platform,
	// producer_project is the policy parent and the token vendor, and the
	// domain label is part of the identity of every agent account already
	// created.
	for _, attribute := range []string{"service_name", "producer_project", "service_agent_domain_label"} {
		if !resource.Schema[attribute].ForceNew {
			t.Errorf("%s is immutable in the API and must be ForceNew, or an edit fails at apply", attribute)
		}
	}

	for _, attribute := range []string{"title", "description", "launch_stage", "service_agent_role", "dependencies"} {
		if resource.Schema[attribute].ForceNew {
			t.Errorf("%s can be changed in place, so ForceNew replaces a live service for nothing", attribute)
		}
	}

	// A list would diff on whatever order the API returns the graph in.
	if got := resource.Schema["dependencies"].Type; got != schema.TypeSet {
		t.Errorf("got dependencies as %v, want a set: the dependency graph is unordered", got)
	}
}

// The agent fields are one setting in two columns, and the server rejects half
// a pair. RequiredWith is what turns that into a plan-time error.
func TestServiceManagementServiceAgentFieldsRequireEachOther(t *testing.T) {
	resource := resourceServiceManagementService()

	pairs := map[string]string{
		"service_agent_role":         "service_agent_domain_label",
		"service_agent_domain_label": "service_agent_role",
	}
	for attribute, other := range pairs {
		required := resource.Schema[attribute].RequiredWith
		if len(required) != 1 || required[0] != other {
			t.Errorf("got %s RequiredWith %v, want [%s]", attribute, required, other)
		}
	}
}

// The column is varchar(128) and the server validates against it, so an
// overrun would otherwise surface halfway through an apply as an
// InvalidArgument. Validating in the schema turns it into a plan-time error
// before anything is sent.
func TestServiceManagementServiceDescriptionIsBoundedAtTheColumnWidth(t *testing.T) {
	validate := resourceServiceManagementService().Schema["description"].ValidateFunc
	if validate == nil {
		t.Fatal("description has no ValidateFunc, so a 129-character value fails at apply rather than at plan")
	}

	if _, errs := validate(strings.Repeat("x", 128), "description"); len(errs) != 0 {
		t.Errorf("expected 128 characters to be accepted, got %v", errs)
	}
	if _, errs := validate(strings.Repeat("x", 129), "description"); len(errs) == 0 {
		t.Error("expected 129 characters to be rejected: the column is varchar(128)")
	}
	// Empty is how the attribute is removed, so it has to pass validation.
	if _, errs := validate("", "description"); len(errs) != 0 {
		t.Errorf("expected an empty description to be accepted as a removal, got %v", errs)
	}
}

// The server always holds a stage and defaults it to INTERNAL, so the attribute
// has to be Computed: Optional alone would plan every definition created
// without a stage as a change from INTERNAL to absent.
func TestServiceManagementServiceLaunchStageIsOptionalAndComputed(t *testing.T) {
	attribute := resourceServiceManagementService().Schema["launch_stage"]
	if !attribute.Optional || !attribute.Computed {
		t.Errorf("got launch_stage Optional %v, Computed %v, want both", attribute.Optional, attribute.Computed)
	}
}

func TestServiceManagementServiceLaunchStageValidation(t *testing.T) {
	validate := resourceServiceManagementService().Schema["launch_stage"].ValidateFunc
	if validate == nil {
		t.Fatal("launch_stage has no ValidateFunc, so a misspelt stage fails at apply rather than at plan")
	}

	for _, value := range []string{"INTERNAL", "PRIVATE_PREVIEW", "PREVIEW", "GA"} {
		if _, errs := validate(value, "launch_stage"); len(errs) != 0 {
			t.Errorf("expected %q to be accepted, got %v", value, errs)
		}
	}

	rejected := map[string]string{
		// The server refuses it as a value to set.
		"unspecified":     "UNSPECIFIED",
		"the full name":   "LAUNCH_STAGE_GA",
		"lowercase":       "ga",
		"an unknown name": "BETA",
		"empty":           "",
	}
	for label, value := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, errs := validate(value, "launch_stage"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", value)
			}
		})
	}
}

func TestValidateServiceHostname(t *testing.T) {
	accepted := []string{"compute.cbws.cloud", "widgets.example.com", "a-b.c-d.example"}
	for _, value := range accepted {
		if _, errs := validateServiceHostname()(value, "service_name"); len(errs) != 0 {
			t.Errorf("expected %q to be accepted, got %v", value, errs)
		}
	}

	rejected := map[string]string{
		"a single label": "compute",
		"uppercase":      "Compute.cbws.cloud",
		"a scheme":       "https://compute.cbws.cloud",
		"a port":         "compute.cbws.cloud:443",
		"a resource":     "services/compute.cbws.cloud",
		"too long":       strings.Repeat("a", 60) + ".example.com",
		"empty":          "",
	}
	for label, value := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, errs := validateServiceHostname()(value, "service_name"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", value)
			}
		})
	}
}
