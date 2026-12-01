package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// dataSourcePorts lists ports from one of the two sides a port is found from:
// the project holding it, or the private network it attaches to.
//
// The two answer different questions and are authorized differently. Listing a
// project returns the ports it holds, whatever network each is on. Listing a
// private network returns every port on it, including ports other projects
// hold. Neither is a superset of the other, so the data source takes exactly
// one.
//
// The API also documents a `privateNetworks/-` form for every network in a VPC.
// It is not offered here because the vpc service refuses it.
func dataSourcePorts() *schema.Resource {
	return &schema.Resource{
		Description: "Lists ports, either those a project holds or those attached to a private " +
			"network. The two differ: a private network can carry ports held by other projects, " +
			"and a project can hold ports on networks it does not own.",

		ReadContext: withDiag(dataSourcePortsRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:          schema.TypeString,
				Optional:      true,
				ConflictsWith: []string{"private_network"},
				Description: "The project whose ports are listed. Defaults to the provider's " +
					"`project` when `private_network` is not set.",
			},
			"private_network": {
				Type:          schema.TypeString,
				Optional:      true,
				ConflictsWith: []string{"project"},
				ValidateFunc:  validatePrivateNetworkResourceName(),
				Description: "The full resource name of a private network whose ports are listed, " +
					"`projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}`, including " +
					"ports held by other projects.",
			},
			"ports": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The ports found, in the order the platform returned them.",
				Elem: &schema.Resource{
					Schema: portSchema(map[string]*schema.Schema{
						"port_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The short name of the port.",
						},
						"project": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The project holding the port.",
						},
						"private_network": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The full resource name of the private network the port attaches to.",
						},
						"ip_families": {
							Type:        schema.TypeSet,
							Computed:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "The address families the port holds an address of, `IPV4` and/or `IPV6`.",
						},
					}),
				},
			},
		},
	}
}

func dataSourcePortsRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	parent := d.Get("private_network").(string)
	if parent == "" {
		project, err := getProject(d, config)
		if err != nil {
			return err
		}
		parent = fmt.Sprintf("projects/%s", project)
	}

	edges, err := pagination.Iterate(ctx, paginatePorts(config.clientVpc.UnderlyingClient(), parent))
	if err != nil {
		return fmt.Errorf("error when listing the ports of %s: %w", parent, err)
	}

	ports := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		ports = append(ports, flattenPort(edge.Node.(*vpcpb.Port)))
	}

	d.SetId(parent)

	_ = d.Set("ports", ports)

	return nil
}

// portPageSize is the largest page the vpc service honours, matching
// subnetPageSize.
const portPageSize = 25

// paginatePorts lists the ports under parent, which is either a project or a
// private network resource name.
func paginatePorts(client vpcpb.VpcServiceClient, parent string) pagination.Paginator {
	request := &vpcpb.ListPortsRequest{
		Parent:   parent,
		PageSize: portPageSize,
	}

	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}
		if first != nil {
			request.PageSize = int32(*first)
		}
		if after != nil {
			request.PageToken = after.GetCursor()
		}

		response, err := client.ListPorts(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, port := range response.GetPorts() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: port,
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}
