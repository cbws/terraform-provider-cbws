package cbws

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// What the port data sources and the internal build's cbws_vpc_port share, so
// both describe a port the same way.

// portSchema adds the attributes every port carries and none can set to the
// arguments the caller supplies, so the resource and the data sources describe
// a port the same way.
func portSchema(arguments map[string]*schema.Schema) map[string]*schema.Schema {
	attributes := map[string]*schema.Schema{
		"name": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The full resource name of the port, `projects/{project}/ports/{port_id}`.",
		},
		"parent": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The full resource name of the project the port belongs to, `projects/{project}`.",
		},
		"owner": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of whatever holds the port, such as " +
				"`//compute.cbws.cloud/projects/my-project/machines/vm-1`. Empty while the port is " +
				"reserved and unused. It is set by whatever attaches the port and cannot be " +
				"configured here.",
		},
		"ipv4_address": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The IPv4 address the port holds. Empty when `ip_families` does not " +
				"include `IPV4`.",
		},
		"ipv6_address": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The IPv6 address the port holds. Empty when `ip_families` does not " +
				"include `IPV6`.",
		},
		"ipv4_subnet": portSubnetSchema("ipv4_address", "IPv4"),
		"ipv6_subnet": portSubnetSchema("ipv6_address", "IPv6"),
		"mac_address": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The MAC address the port answers on. Fixed for the life of the port.",
		},
		"state": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "Whether the port's addresses are reserved, for example `STATE_ACTIVE`. " +
				"It says nothing about whether the port is attached to anything.",
		},
	}

	for key, value := range arguments {
		attributes[key] = value
	}

	return attributes
}

func portSubnetSchema(address, family string) *schema.Schema {
	return &schema.Schema{
		Type:     schema.TypeList,
		Computed: true,
		Description: fmt.Sprintf("The subnet `%s` was allocated from, with what is needed to "+
			"configure the address. Empty when the port holds no %s address.", address, family),
		Elem: &schema.Resource{
			Schema: map[string]*schema.Schema{
				"subnet": {
					Type:     schema.TypeString,
					Computed: true,
					Description: "The full resource name of the subnet. Naming it grants no access " +
						"to it; the private network may belong to another project.",
				},
				"prefix": {
					Type:        schema.TypeString,
					Computed:    true,
					Description: "The subnet's prefix in CIDR notation. The address is configured with its length.",
				},
				"gateway": {
					Type:     schema.TypeString,
					Computed: true,
					Description: "The subnet's gateway, where the default route for the family " +
						"points. Empty when the subnet has none.",
				},
			},
		},
	}
}

// setPort writes a port onto the resource or data source, deriving `project`
// and `port_id` from its name so an import populates them.
func setPort(d *schema.ResourceData, port *vpcpb.Port) {
	for key, value := range flattenPort(port) {
		_ = d.Set(key, value)
	}
}

// flattenPort describes a port in the attribute names portSchema declares,
// plus the arguments the resource derives from its name.
func flattenPort(port *vpcpb.Port) map[string]interface{} {
	flattened := map[string]interface{}{
		"name":            port.GetName(),
		"parent":          port.GetParent(),
		"private_network": port.GetPrivateNetwork(),
		"owner":           port.GetOwner(),
		"ip_families":     flattenIPFamilies(port.GetIpFamilies()),
		"ipv4_address":    port.GetIpv4Address(),
		"ipv6_address":    port.GetIpv6Address(),
		"ipv4_subnet":     flattenPortSubnet(port.GetIpv4Subnet()),
		"ipv6_subnet":     flattenPortSubnet(port.GetIpv6Subnet()),
		"mac_address":     port.GetMacAddress(),
		"state":           port.GetState().String(),
	}

	if project, portID, ok := parsePortName(port.GetName()); ok {
		flattened["project"] = project
		flattened["port_id"] = portID
	}

	return flattened
}

func flattenPortSubnet(subnet *vpcpb.Port_AddressSubnet) []interface{} {
	if subnet == nil {
		return []interface{}{}
	}

	return []interface{}{
		map[string]interface{}{
			"subnet":  subnet.GetSubnet(),
			"prefix":  subnet.GetPrefix(),
			"gateway": subnet.GetGateway(),
		},
	}
}

// The values `ip_families` accepts. They are the protobuf enum names without
// their IP_FAMILY_ prefix, which carries nothing in a configuration.
const (
	ipFamilyIPv4 = "IPV4"
	ipFamilyIPv6 = "IPV6"
)

var ipFamilies = map[string]vpcpb.Port_IpFamily{
	ipFamilyIPv4: vpcpb.Port_IP_FAMILY_IPV4,
	ipFamilyIPv6: vpcpb.Port_IP_FAMILY_IPV6,
}

// flattenIPFamilies maps the enum back to configuration values. A family this
// provider does not know is dropped rather than written as a value the schema
// would refuse on the next plan.
func flattenIPFamilies(families []vpcpb.Port_IpFamily) []interface{} {
	flattened := make([]interface{}, 0, len(families))
	for _, family := range families {
		for value, known := range ipFamilies {
			if family == known {
				flattened = append(flattened, value)
			}
		}
	}

	return flattened
}

// parsePortName splits a port resource name into its project and short name,
// reporting whether it had the projects/{project}/ports/{port} shape.
func parsePortName(name string) (project, portID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "projects" || parts[2] != "ports" {
		return "", "", false
	}
	// Not redundant with the count: a trailing slash leaves an empty final
	// segment, and an empty project would build a parent that matches nothing.
	if parts[1] == "" || parts[3] == "" {
		return "", "", false
	}

	return parts[1], parts[3], true
}
