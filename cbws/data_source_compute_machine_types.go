package cbws

import (
	"context"
	"strings"
	"time"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// dataSourceComputeMachineTypes lists every machine size a zone offers.
//
// The singular data source answers "is this size real and how big is it"; this
// one answers "what is on offer here", which is what a configuration needs
// before it can pick a size at all, and what makes a catalogue readable as an
// output rather than looked up in a browser.
func dataSourceComputeMachineTypes() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the machine sizes a zone offers, in the order the service returns " +
			"them, which is smallest first. Use `cbws_compute_machine_type` to resolve a single " +
			"size by name; this reads the whole catalogue of one zone.",

		ReadContext: withDiag(dataSourceComputeMachineTypesRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"zone": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The zone to list, for example `nl-ein-1`.",
			},
			"machine_types": {
				Type:     schema.TypeList,
				Computed: true,
				// The per-attribute descriptions below do not reach the
				// generated page: a computed list of a resource element is an
				// object type over the protocol, and the nested descriptions
				// are dropped with it. Anything a reader must know about an
				// entry has to be said here as well, which is why the stock
				// caveat is repeated.
				Description: "The machine types the zone offers, in the order the service returns " +
					"them, which is by ascending CPU count. Each entry carries `name`, `zone`, " +
					"`type`, `cpu`, `memory_mb`, `ephemeral_disk_gb` and `stock_status`. " +
					"`stock_status` is for the operator to read, not for the configuration to " +
					"branch on: it changes outside any apply, so a plan that depended on it would " +
					"not be reproducible.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "The machine type's full resource name, " +
								"`zones/{zone}/types/{type}`. This is the value " +
								"`cbws_compute_machine.type` takes.",
						},
						"zone": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The zone offering the machine type.",
						},
						"type": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The machine type's short name, for example `g4.16`.",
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
							Description: "The size of the ephemeral, non volume-backed disk a " +
								"machine of this type gets, in gigabytes.",
						},
						"stock_status": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "How much of this type the platform currently has, one of " +
								"`STOCK_STATUS_IN_STOCK`, `STOCK_STATUS_LOW_STOCK`, " +
								"`STOCK_STATUS_OUT_OF_STOCK` or `STOCK_STATUS_UNSPECIFIED` when " +
								"the platform reports none, which happens. Reported for the " +
								"operator to read, not for the configuration to branch on: it " +
								"changes outside any apply, so a plan that depended on it would " +
								"not be reproducible.",
						},
					},
				},
			},
		},
	}
}

// machineTypesParent renders the parent a ListMachineTypes takes.
func machineTypesParent(zone string) string {
	return "zones/" + zone
}

// machineTypesIn narrows a ListMachineTypes to one zone and asks for every
// field the schema maps.
//
// The SDK's PaginateMachineTypes sets neither the parent nor a read mask, so
// without this the call lists whatever the service defaults to and fills only
// the fields it volunteers.
type machineTypesIn struct {
	parent string
}

func (o machineTypesIn) Apply(r *computepb.ListMachineTypesRequest) {
	r.Parent = o.parent
	r.ReadMask = &fieldmaskpb.FieldMask{Paths: machineTypeReadMaskPaths}
}

func dataSourceComputeMachineTypesRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	zone := d.Get("zone").(string)
	if zone == "" || strings.Contains(zone, "/") {
		return status.Error(codes.InvalidArgument,
			"zone should be a single zone such as nl-ein-1, not a resource name")
	}

	parent := machineTypesParent(zone)

	// Iterate drains the paginator. Reading only the first page would silently
	// hide sizes as soon as a zone offers more than one page of them, and a
	// configuration picking from the list would never learn why.
	edges, err := pagination.Iterate(ctx, config.clientCompute.PaginateMachineTypes(machineTypesIn{parent: parent}))
	if err != nil {
		return err
	}

	machineTypes := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		found, ok := edge.Node.(*computepb.MachineType)
		if !ok {
			return status.Errorf(codes.Internal,
				"listing %s returned a %T where a machine type was expected", parent, edge.Node)
		}

		// A listed name is parsed rather than trusted, so a `type` attribute is
		// only ever the short name it claims to be. A name the provider cannot
		// read leaves `type` empty instead of failing the whole listing: the
		// other attributes are still true, and refusing the zone outright
		// because one entry is odd helps nobody.
		_, shortName, _ := parseMachineTypeName(found.GetName())

		machineTypes = append(machineTypes, map[string]interface{}{
			"name":              found.GetName(),
			"zone":              found.GetZone(),
			"type":              shortName,
			"cpu":               int(found.GetCpu()),
			"memory_mb":         int(found.GetMemoryMb()),
			"ephemeral_disk_gb": int(found.GetEphemeralDiskGb()),
			"stock_status":      found.GetStockStatus().String(),
		})
	}

	// The parent, not a hash of the answer: the ID has to stay the same across
	// reads of the same zone, and the catalogue itself changes without anything
	// in the configuration changing.
	d.SetId(parent)

	return d.Set("machine_types", machineTypes)
}
