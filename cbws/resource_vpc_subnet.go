package cbws

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// resourceSubnet returns a *schema.Resource for a subnet inside a private
// network.
//
// Like the other two vpc resources there is no update path: every field of a
// Subnet is IMMUTABLE and VpcService serves no UpdateSubnet RPC, so each
// configurable attribute is ForceNew.
//
// # The gateway is derived, not chosen
//
// CreateSubnet reads only `prefix` from the Subnet it is given. The gateway is
// always the first usable address in the prefix, so 10.0.0.0/24 gives 10.0.0.1
// and 2001:db8::/64 gives 2001:db8::1, and the service returns it on the
// created resource. Letting a practitioner supply one would let it disagree
// with the prefix it belongs to, and nothing would notice until the address
// reached a switch. `gateway` is therefore Computed.
//
// # Two things that will look like provider bugs and are not
//
// A create fails when the parent private network has no zone recorded. Zone
// became a stored attribute only recently, and every private network created
// before that has none until the platform backfills them, so in practice
// subnets can only be created under private networks created since. The service
// answers FailedPrecondition and names the private network.
//
// A destroy releases the CIDR rather than merely dropping a record of it, so it
// becomes available again and there is nothing to restore. A destroy is as final
// here as it is for a private network.
func resourceSubnet() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A subnet inside a private network. The CIDR is yours to choose and is " +
			"rejected if it overlaps one the VPC already has; the gateway is derived from it, " +
			"always the first usable address. Destroying a subnet releases its CIDR, which can " +
			"then be used again; there is no soft delete and nothing to restore.",

		CreateContext: withDiag(resourceSubnetCreate),
		ReadContext:   withDiag(resourceSubnetRead),
		DeleteContext: withDiag(resourceSubnetDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceSubnetImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(10 * time.Minute),
			Read:   schema.DefaultTimeout(2 * time.Minute),
			Delete: schema.DefaultTimeout(10 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"subnet_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the subnet, unique within its private network. " +
					"Letters, digits and hyphens, and it may not end in a hyphen. Changing this " +
					"forces a new subnet to be created.",
			},
			"private_network": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the private network to create the subnet in. " +
					"Changing this forces a new subnet to be created.",
			},
			// Not Computed, for the reason resourcePrivateNetwork gives: a
			// Default and Computed are mutually exclusive, and a stated default
			// keeps `vpc` visible in a plan.
			"vpc": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      defaultVpcName,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the VPC holding the private network. Defaults to " +
					"`default`. Changing this forces a new subnet to be created.",
			},
			"prefix": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				ValidateFunc:     validateCIDR(),
				DiffSuppressFunc: suppressEquivalentCIDR,
				Description: "The CIDR of the subnet, for example `10.0.0.0/24` or " +
					"`2001:db8::/64`. It is rejected if it overlaps a subnet the VPC already has. " +
					"A host address is accepted and recorded as its network, so `10.0.0.37/24` " +
					"becomes `10.0.0.0/24`. A `/32` or `/128` is refused because it leaves no " +
					"room for a gateway. Changing this forces a new subnet to be created.",
			},
			"gateway": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The gateway address, derived by the platform as the first usable " +
					"address in `prefix`. It cannot be set.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the subnet, " +
					"`projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}/subnets/{subnet_id}`.",
			},
			"parent": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the private network the subnet belongs to, " +
					"`projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the subnet is created in. Defaults to the provider's " +
					"`project`. Changing this forces a new subnet to be created.",
			},
		},
	}
}

func resourceSubnetCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	subnetID := d.Get("subnet_id").(string)
	privateNetwork := d.Get("private_network").(string)
	vpcName := d.Get("vpc").(string)
	prefix := d.Get("prefix").(string)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	parent := fmt.Sprintf("projects/%s/vpcs/%s/privateNetworks/%s", project, vpcName, privateNetwork)

	log.Printf("[DEBUG]: Creating new subnet %s in %s with prefix %s", subnetID, parent, prefix)

	// Required by the vpc service on every mutating call, and acted on. See the
	// note in resourceVpcCreate.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientVpc.UnderlyingClient().CreateSubnet(ctx, &vpcpb.CreateSubnetRequest{
		Parent:   parent,
		SubnetId: subnetID,
		// Only Prefix is read. Gateway is derived and Name and Parent are
		// IMMUTABLE and taken from the request, so sending them would be noise.
		Subnet: &vpcpb.Subnet{Prefix: prefix},
	})
	if err != nil {
		return fmt.Errorf("error creating subnet %s: %w", subnetID, err)
	}

	// Before the wait, deliberately, as in resourcePrivateNetworkCreate: the
	// service writes the record and the prefix before it answers, so an ID in
	// state is what lets the next refresh adopt or clear whatever was left
	// behind by a failure past this point.
	d.SetId(fmt.Sprintf("%s/subnets/%s", parent, subnetID))

	if _, err := waitForOperation(ctx, config.clientVpc.Longrunning(), operation,
		d.Timeout(schema.TimeoutCreate), fmt.Sprintf("creation of subnet %s", subnetID)); err != nil {
		return err
	}

	return resourceSubnetRead(ctx, d, meta)
}

func resourceSubnetRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	// Parsed before the config is touched so a malformed ID is an error rather
	// than something that reaches the API half-built, matching
	// resourcePrivateNetworkRead.
	if _, _, _, _, ok := parseSubnetName(d.Id()); !ok {
		return fmt.Errorf("invalid subnet ID %q, expected "+
			"projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}/subnets/{subnet_id}", d.Id())
	}

	config := meta.(*Config)

	subnet, err := config.clientVpc.UnderlyingClient().GetSubnet(ctx, &vpcpb.GetSubnetRequest{
		Name: d.Id(),
	})
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing subnet %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error when reading subnet %s: %w", d.Id(), err)
	}

	_ = d.Set("name", subnet.Name)
	_ = d.Set("parent", subnet.Parent)
	_ = d.Set("prefix", subnet.Prefix)
	_ = d.Set("gateway", subnet.Gateway)

	// Derive the configured attributes from the resource name so an import
	// populates them, matching resourcePrivateNetworkRead.
	if project, vpcName, privateNetwork, subnetID, ok := parseSubnetName(subnet.Name); ok {
		_ = d.Set("project", project)
		_ = d.Set("vpc", vpcName)
		_ = d.Set("private_network", privateNetwork)
		_ = d.Set("subnet_id", subnetID)
	}

	return nil
}

func resourceSubnetDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientVpc.UnderlyingClient().DeleteSubnet(ctx, &vpcpb.DeleteSubnetRequest{
		Name: d.Id(),
	})
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Subnet %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error deleting subnet %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientVpc.Longrunning(), operation,
		d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of subnet %s", d.Id())); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceSubnetImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, _, _, ok := parseSubnetName(name); !ok {
		return nil, fmt.Errorf("invalid subnet ID %q, expected "+
			"projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}/subnets/{subnet_id}", name)
	}

	if err := resourceSubnetRead(ctx, d, meta); err != nil {
		return nil, err
	}

	if d.Id() == "" {
		return nil, fmt.Errorf("subnet %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// suppressEquivalentCIDR treats two prefixes that describe the same network as
// equal.
//
// The vpc service masks the prefix it is given, so a configuration saying
// `10.0.0.37/24` is stored and read back as `10.0.0.0/24`. Without this the
// difference would read as drift on every plan, and because `prefix` is
// ForceNew that drift would propose destroying the subnet and creating it
// again, forever.
//
// Only equivalence is suppressed. `10.0.0.0/24` against `10.0.1.0/24`, or
// against `10.0.0.0/25`, is a real change and still forces replacement.
func suppressEquivalentCIDR(k, old, new string, d *schema.ResourceData) bool {
	oldPrefix, err := netip.ParsePrefix(old)
	if err != nil {
		return false
	}
	newPrefix, err := netip.ParsePrefix(new)
	if err != nil {
		return false
	}

	return oldPrefix.Masked() == newPrefix.Masked()
}

// parseSubnetName splits a subnet resource name into its project, VPC, private
// network and short name, reporting whether it had the
// projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}/subnets/{name}
// shape.
func parseSubnetName(name string) (project, vpcName, privateNetwork, subnetID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 8 || parts[0] != "projects" || parts[2] != "vpcs" ||
		parts[4] != "privateNetworks" || parts[6] != "subnets" {
		return "", "", "", "", false
	}
	// Not redundant with the count: a trailing slash leaves an empty final
	// segment, and an empty project, VPC or private network would build a parent
	// that matches nothing. See parsePrivateNetworkName.
	if parts[1] == "" || parts[3] == "" || parts[5] == "" || parts[7] == "" {
		return "", "", "", "", false
	}

	return parts[1], parts[3], parts[5], parts[7], true
}
