package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParseMachineTypeName(t *testing.T) {
	zone, machineType, err := parseMachineTypeName("zones/nl-ein-1/types/g4.16")
	if err != nil {
		t.Fatalf("parseMachineTypeName: %v", err)
	}
	if zone != "nl-ein-1" || machineType != "g4.16" {
		t.Errorf("got (%q, %q), want the zone and the type", zone, machineType)
	}
}

// The near misses are the point of the literal segment checks. Two of them are
// spellings the protobufs themselves use: the resource annotation on
// MachineType says `machinesType`, and the doc comment on GetMachineTypeRequest
// says `zons`. Neither is a name the service serves, so neither may be accepted
// here: taking one would put a name in state that no later Get can resolve.
func TestParseMachineTypeNameRejectsOtherShapes(t *testing.T) {
	for label, name := range map[string]string{
		"the annotation's collection": "zones/nl-ein-1/machinesType/g4.16",
		"the comment's typo":          "zons/nl-ein-1/types/g4.16",
		"a machine name":              "projects/my-project/machines/web",
		"no zone":                     "zones//types/g4.16",
		"no type":                     "zones/nl-ein-1/types/",
		"nothing but separators":      "///",
		"too few segments":            "zones/nl-ein-1/types",
		"too many segments":           "zones/nl-ein-1/types/g4.16/extra",
		"the short name alone":        "g4.16",
		"a leading slash":             "/zones/nl-ein-1/types/g4.16",
		"a trailing slash":            "zones/nl-ein-1/types/g4.16/",
		"empty":                       "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, err := parseMachineTypeName(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

// The two halves have to compose, because the data source assembles a name out
// of `zone` and `type` and then parses it straight back to fill them in.
func TestMachineTypeNameRoundTrip(t *testing.T) {
	name := machineTypeName("nl-ein-2", "g2.2-20G")
	if name != "zones/nl-ein-2/types/g2.2-20G" {
		t.Fatalf("got %q, want zones/nl-ein-2/types/g2.2-20G", name)
	}

	zone, machineType, err := parseMachineTypeName(name)
	if err != nil {
		t.Fatalf("parseMachineTypeName: %v", err)
	}
	if zone != "nl-ein-2" || machineType != "g2.2-20G" {
		t.Errorf("got (%q, %q), want the zone and the type back", zone, machineType)
	}
}

// A zone or a type carrying a slash is what the round trip is relied on to
// catch: there is no separate validator on either attribute, because the
// provider does not know which zones exist.
func TestMachineTypeNameRoundTripRejectsASlash(t *testing.T) {
	for label, parts := range map[string][2]string{
		"a resource name as the zone": {"zones/nl-ein-1", "g4.16"},
		"a resource name as the type": {"nl-ein-1", "types/g4.16"},
		"an empty zone":               {"", "g4.16"},
		"an empty type":               {"nl-ein-1", ""},
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, err := parseMachineTypeName(machineTypeName(parts[0], parts[1])); err == nil {
				t.Errorf("expected zone %q and type %q to be rejected", parts[0], parts[1])
			}
		})
	}
}

func TestMachineTypesParent(t *testing.T) {
	if got := machineTypesParent("nl-ein-1"); got != "zones/nl-ein-1" {
		t.Errorf("got %q, want zones/nl-ein-1", got)
	}
}

// stock_status is exposed and never acted on. A data source that refused an
// out-of-stock type would break a configuration that is only reading state, and
// the value changes outside any apply, so the documentation has to say so
// rather than leaving the reader to discover it from a plan that is not
// reproducible.
func TestMachineTypeDataSourcesDocumentStockStatusAsAdvisory(t *testing.T) {
	elem, ok := dataSourceComputeMachineTypes().Schema["machine_types"].Elem.(*schema.Resource)
	if !ok {
		t.Fatal("machine_types should hold a resource element")
	}

	for dataSource, attribute := range map[string]*schema.Schema{
		"cbws_compute_machine_type":  dataSourceComputeMachineType().Schema["stock_status"],
		"cbws_compute_machine_types": elem.Schema["stock_status"],
	} {
		t.Run(dataSource, func(t *testing.T) {
			if attribute == nil {
				t.Fatalf("%s does not expose stock_status at all", dataSource)
			}
			if !attribute.Computed || attribute.Optional || attribute.Required {
				t.Errorf("%s stock_status must be read-only", dataSource)
			}
			for _, want := range []string{"not for the configuration to branch on", "reproducible"} {
				if !strings.Contains(attribute.Description, want) {
					t.Errorf("%s stock_status does not say %q:\n%s", dataSource, want, attribute.Description)
				}
			}
		})
	}
}

// The failure mode this guards is the whole reason the data source exists: a
// reference that resolves to nothing has to stop the plan, so the page must not
// leave a reader expecting an apply-time error.
func TestDataSourceComputeMachineTypeDocumentsPlanTimeFailure(t *testing.T) {
	data := dataSourceComputeMachineType()

	for _, want := range []string{"plan time", "zones/{zone}/types/{type}"} {
		if !strings.Contains(data.Description, want) {
			t.Errorf("the description does not mention %q:\n%s", want, data.Description)
		}
	}
}
