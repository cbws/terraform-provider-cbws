package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// dataSourcePort reads one port of a project. A port that does not exist is an
// error rather than an empty result, because a configuration reading a port
// means to use its addresses, and empty ones would only fail further on.
func dataSourcePort() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a port: the addresses and MAC it holds on its private network, " +
			"and whatever currently owns it.",

		ReadContext: withDiag(dataSourcePortRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: portSchema(map[string]*schema.Schema{
			"port_id": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateVpcName(),
				Description:  "The short name of the port.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The project the port belongs to. Defaults to the provider's " +
					"`project`.",
			},
			"private_network": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the private network the port attaches " +
					"to, which may belong to another project.",
			},
			"ip_families": {
				Type:        schema.TypeSet,
				Computed:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "The address families the port holds an address of, `IPV4` and/or `IPV6`.",
			},
		}),
	}
}

func dataSourcePortRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	portID := d.Get("port_id").(string)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	name := fmt.Sprintf("projects/%s/ports/%s", project, portID)

	port, err := config.clientVpc.UnderlyingClient().GetPort(ctx, &vpcpb.GetPortRequest{
		Name: name,
	})
	if err != nil {
		return fmt.Errorf("error when reading port %s: %w", name, err)
	}

	d.SetId(port.GetName())
	setPort(d, port)

	return nil
}
