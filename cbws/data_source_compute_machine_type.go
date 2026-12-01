package cbws

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// machineTypeReadMaskPaths is every field MachineType carries, which is what
// both machine type data sources ask for.
//
// The mask is fixed rather than an argument. Each path backs an attribute the
// schema declares, and a field left out of the mask comes back as its zero
// value with nothing to distinguish "not fetched" from "zero", so a
// caller-supplied mask could only make a computed attribute silently empty.
var machineTypeReadMaskPaths = []string{
	"name",
	"zone",
	"cpu",
	"memory_mb",
	"ephemeral_disk_gb",
	"stock_status",
}

// dataSourceComputeMachineType looks up one machine size by name, or by the
// zone and short name that make up its name.
//
// It exists so that a machine size stops being a literal string. Both
// cbws_compute_machine and the node pool resource name a machine type by its
// full resource name, which nothing checks until apply, which carries a zone
// the reader has to notice is load-bearing, and which says nothing about what
// the machine actually is. Reading it resolves the reference at plan time and
// makes the cpu, memory and disk readable in the configuration.
func dataSourceComputeMachineType() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a machine size offered by the compute service, so that a " +
			"configuration naming one fails at plan time if it does not exist rather than at " +
			"apply, and so that its CPU, memory and ephemeral disk are readable. Give either the " +
			"full `name`, `zones/{zone}/types/{type}`, or the `zone` and `type` separately.",

		ReadContext: withDiag(dataSourceComputeMachineTypeRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ExactlyOneOf: []string{"name", "type"},
				Description: "The machine type's full resource name, `zones/{zone}/types/{type}`, " +
					"for example `zones/nl-ein-1/types/g4.16`. Give this or `zone` and `type`, " +
					"not both.",
			},
			"zone": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				RequiredWith: []string{"type"},
				Description: "The zone offering the machine type, for example `nl-ein-1`. Taken " +
					"from `name` when that is given. The zone is load-bearing: it selects the zone " +
					"a machine built on this type runs in.",
			},
			"type": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				RequiredWith: []string{"zone"},
				Description: "The machine type's short name, for example `g4.16`. Taken from " +
					"`name` when that is given.",
			},
			"cpu": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The number of virtual CPU cores a machine of this type gets.",
			},
			"memory_mb": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The amount of RAM a machine of this type gets, in megabytes.",
			},
			"ephemeral_disk_gb": {
				Type:     schema.TypeInt,
				Computed: true,
				Description: "The size of the ephemeral, non volume-backed disk a machine of this " +
					"type gets, in gigabytes.",
			},
			"stock_status": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "How much of this type the platform currently has, one of " +
					"`STOCK_STATUS_IN_STOCK`, `STOCK_STATUS_LOW_STOCK`, `STOCK_STATUS_OUT_OF_STOCK` " +
					"or `STOCK_STATUS_UNSPECIFIED` when the platform reports none, which happens. " +
					"Reported for the operator to read, not for the configuration to branch on: it " +
					"changes outside any apply, so a plan that depended on it would not be " +
					"reproducible. A configuration that wants to refuse an out-of-stock type can " +
					"say so itself with a `precondition`.",
			},
		},
	}
}

// machineTypeName renders a machine type's resource name from the zone and the
// short name.
func machineTypeName(zone, machineType string) string {
	return fmt.Sprintf("zones/%s/types/%s", zone, machineType)
}

// parseMachineTypeName splits a machine type's resource name into the zone
// offering it and its short name.
//
// The spelling is the one the service serves and the HTTP binding declares,
// `zones/{zone}/types/{type}`. The google.api.resource annotation on
// MachineType spells the collection `machinesType` and the doc comment on
// GetMachineTypeRequest says `zons`; neither matches any name the API accepts
// or returns, and both are defects in the protobufs rather than alternatives to
// support here.
func parseMachineTypeName(name string) (zone, machineType string, err error) {
	split := strings.Split(name, "/")

	if len(split) != 4 || split[0] != "zones" || split[2] != "types" || split[1] == "" || split[3] == "" {
		return "", "", status.Error(codes.InvalidArgument,
			"name should be in format of zones/{zone}/types/{type}")
	}

	return split[1], split[3], nil
}

func dataSourceComputeMachineTypeRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	name := d.Get("name").(string)
	if name == "" {
		name = machineTypeName(d.Get("zone").(string), d.Get("type").(string))
	}

	// Parsing what was given, or what was just assembled, is also what rejects
	// a zone or a type carrying a slash: either one changes the segment count.
	zone, machineType, err := parseMachineTypeName(name)
	if err != nil {
		return err
	}

	found, err := config.clientCompute.UnderlyingClient().GetMachineType(ctx, &computepb.GetMachineTypeRequest{
		Name:     name,
		ReadMask: &fieldmaskpb.FieldMask{Paths: machineTypeReadMaskPaths},
	})
	if err != nil {
		// The opposite of what a managed resource does with the same code. A
		// resource reads NotFound as drift and clears its ID; a data source has
		// no state to reconcile, and every reference to it is a reference to
		// something that does not exist, so it has to fail the plan.
		if isNotFound(err) {
			return fmt.Errorf("machine type %s could not be found: %w", name, err)
		}

		return err
	}

	d.SetId(name)

	// `zone` and `type` come out of the name rather than off the message, so
	// the three attributes and the ID can never disagree with each other.
	if err := d.Set("name", name); err != nil {
		return err
	}
	if err := d.Set("zone", zone); err != nil {
		return err
	}
	if err := d.Set("type", machineType); err != nil {
		return err
	}
	if err := d.Set("cpu", found.GetCpu()); err != nil {
		return err
	}
	if err := d.Set("memory_mb", found.GetMemoryMb()); err != nil {
		return err
	}
	if err := d.Set("ephemeral_disk_gb", found.GetEphemeralDiskGb()); err != nil {
		return err
	}

	return d.Set("stock_status", found.GetStockStatus().String())
}
