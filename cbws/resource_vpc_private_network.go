package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// defaultVpcName is the VPC a private network lands in when the configuration
// does not name one. It matches the cbws-cli default (`--vpc`) and the SDK's
// own PaginatePrivateNetworks, both of which assume "default".
const defaultVpcName = "default"

// resourcePrivateNetwork returns a *schema.Resource for a zoned private network
// inside a VPC.
//
// Like cbws_vpc_vpc there is no update path: PrivateNetwork carries only `name` and
// `parent`, both IMMUTABLE, and VpcService serves no UpdatePrivateNetwork RPC.
//
// DeletePrivateNetwork deprovisions before it drops its own record, so a delete
// that reports success has removed everything. A VNI is never reused, so the
// number a private network carried does not come back once it is gone; that is
// not worth a warning on the resource.
func resourcePrivateNetwork() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A zoned private network inside a VPC. Creating one allocates a VNI and " +
			"provisions an L2VPN and a pair of route targets; destroying one tears all of that " +
			"down again before the platform drops its own record, so a destroy that reports " +
			"success has really removed everything.\n\n" +
			"~> **Only the internal build of the provider creates and destroys private " +
			"networks,** because a private network needs a network rollout by CBWS before it " +
			"carries traffic. With the public build, import an existing one with " +
			"`terraform import` or an `import` block. Destroying the resource then only removes " +
			"the private network from the state and leaves it in place, and an apply that would " +
			"create one, including a change that forces replacement, fails.",

		CreateContext: withDiag(resourcePrivateNetworkCreate),
		ReadContext:   withDiag(resourcePrivateNetworkRead),
		DeleteContext: withDiag(resourcePrivateNetworkDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourcePrivateNetworkImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(10 * time.Minute),
			Read:   schema.DefaultTimeout(2 * time.Minute),
			Delete: schema.DefaultTimeout(10 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"private_network_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the private network, unique within its VPC. " +
					"Letters, digits and hyphens, and it may not end in a hyphen. Changing this " +
					"forces a new private network to be created.",
			},
			// Not Computed. A Default and Computed are mutually exclusive in the
			// SDK, and a stated default is the more useful of the two here
			// because it keeps `vpc` visible in a plan.
			"vpc": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      defaultVpcName,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the VPC to create the private network in. " +
					"Defaults to `default`. Changing this forces a new private network to be " +
					"created.",
			},
			// Required because the service requires it: CreatePrivateNetwork
			// refuses a request without a zone. The DiffSuppressFunc is what keeps
			// that from being destructive on upgrade; see suppressAdoptedZone.
			"zone": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				ValidateFunc:     validateZone(),
				DiffSuppressFunc: suppressAdoptedZone,
				Description: "The zone the private network lives in, for example `nl-ein-1`. A " +
					"VPC spans zones and a private network does not, so this is where the choice " +
					"is made. Changing this forces a new private network to be created.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the private network, " +
					"`projects/{project}/vpcs/{vpc}/privateNetworks/{private_network_id}`.",
			},
			"parent": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the VPC the private network belongs to, " +
					"`projects/{project}/vpcs/{vpc}`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the private network is created in. Defaults to the " +
					"provider's `project`. Changing this forces a new private network to be created.",
			},
		},
	}
}

// internalPrivateNetworkCreate and internalPrivateNetworkDelete create and
// delete a private network for real. Only the internal build sets them, in
// resource_vpc_private_network_internal.go, for the reason given at
// internalVpcCreate.
var internalPrivateNetworkCreate, internalPrivateNetworkDelete crudFunc

func resourcePrivateNetworkCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	if internalBuild && internalPrivateNetworkCreate != nil {
		return internalPrivateNetworkCreate(ctx, d, meta)
	}

	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	return errImportOnly("private network", fmt.Sprintf("projects/%s/vpcs/%s/privateNetworks/%s",
		project, d.Get("vpc").(string), d.Get("private_network_id").(string)))
}

func resourcePrivateNetworkRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	// Parsed before the config is touched so a malformed ID is an error rather
	// than something that reaches the API half-built, matching resourceSubnetRead.
	if _, _, _, ok := parsePrivateNetworkName(d.Id()); !ok {
		return fmt.Errorf("invalid private network ID %q, expected "+
			"projects/{project}/vpcs/{vpc}/privateNetworks/{private_network_id}", d.Id())
	}

	config := meta.(*Config)

	pn, err := readPrivateNetwork(ctx, config, d.Id())
	if err != nil {
		return fmt.Errorf("error when reading private network %s: %w", d.Id(), err)
	}
	if pn == nil {
		log.Printf("[WARN] Removing private network %s because it's gone", d.Id())
		d.SetId("")

		return nil
	}

	_ = d.Set("name", pn.Name)
	_ = d.Set("parent", pn.Parent)

	// Only when the service reports one. A private network created before the
	// platform recorded zones has none stored and comes back empty; writing that
	// empty string over a configured value would turn a read into a spurious
	// diff. See suppressAdoptedZone.
	if pn.Zone != "" {
		_ = d.Set("zone", pn.Zone)
	}

	// Derive the three configured attributes from the resource name so an import
	// populates them, matching resourceVpcRead and resourceComputeMachineRead.
	if project, vpcName, privateNetworkID, ok := parsePrivateNetworkName(pn.Name); ok {
		_ = d.Set("project", project)
		_ = d.Set("vpc", vpcName)
		_ = d.Set("private_network_id", privateNetworkID)
	}

	return nil
}

// resourcePrivateNetworkDelete forgets the private network in the public
// build, which cannot create one again, and leaves it in place.
func resourcePrivateNetworkDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	if internalBuild && internalPrivateNetworkDelete != nil {
		return internalPrivateNetworkDelete(ctx, d, meta)
	}

	return forgetImportOnly("private network", d)
}

func resourcePrivateNetworkImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, _, ok := parsePrivateNetworkName(name); !ok {
		return nil, fmt.Errorf("invalid private network ID %q, expected "+
			"projects/{project}/vpcs/{vpc}/privateNetworks/{private_network_id}", name)
	}

	if err := resourcePrivateNetworkRead(ctx, d, meta); err != nil {
		return nil, err
	}

	if d.Id() == "" {
		return nil, fmt.Errorf("private network %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// readPrivateNetwork returns the private network with the given resource name,
// or nil when it does not exist.
//
// Mapping NotFound to a nil result rather than an error is what lets Read treat
// a private network destroyed out of band as drift: the caller clears the ID
// and Terraform plans a create, instead of the plan failing.
func readPrivateNetwork(ctx context.Context, config *Config, name string) (*vpcpb.PrivateNetwork, error) {
	pn, err := config.clientVpc.UnderlyingClient().GetPrivateNetwork(ctx, &vpcpb.GetPrivateNetworkRequest{
		Name: name,
	})
	if err != nil {
		if isNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return pn, nil
}

// suppressAdoptedZone stops a private network that predates `zone` from being
// destroyed when its zone is first written down.
//
// `zone` became required in this provider because CreatePrivateNetwork requires
// it, and it is ForceNew because the service treats it as IMMUTABLE. Together
// those two would be destructive on upgrade: a private network created before
// the platform recorded zones has none in state and none reported by the
// service, so adding the now-mandatory `zone = "nl-ein-1"` to an existing
// configuration would read as a change from "" to "nl-ein-1" and plan a
// replacement. Replacing a private network tears down the network underneath
// it, which is not something a practitioner should get for satisfying a new
// required argument.
//
// An empty prior value on an EXISTING resource means "this resource has never
// known its zone", not "its zone was empty", so it is suppressed. Every other
// transition is a real change and still forces replacement, including nl-ein-1
// to nl-ein-2.
//
// The id check is what separates that from a create, and it is load-bearing
// rather than defensive. A resource being created has no prior state either, so
// old is "" there too; suppressing then drops `zone` out of the diff entirely,
// the create sends the zero value, and the service refuses the request with
// InvalidArgument "zone not filled in". Without this guard the provider cannot
// create a private network at all, which is what 1.0.0 shipped. An existing
// resource always carries an id in the diff; one being created never does.
//
// The adoption half stops being reachable once the platform backfills the
// stored zones, because Read will then report one and the prior value will
// never be empty again. It is cheap to keep until then.
func suppressAdoptedZone(k, old, new string, d *schema.ResourceData) bool {
	if d == nil || d.Id() == "" {
		return false
	}

	return old == "" && new != ""
}

// parsePrivateNetworkName splits a private network resource name into its
// project, VPC and short name, reporting whether it had the
// projects/{project}/vpcs/{vpc}/privateNetworks/{name} shape.
func parsePrivateNetworkName(name string) (project, vpcName, privateNetworkID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "vpcs" || parts[4] != "privateNetworks" {
		return "", "", "", false
	}
	// Not redundant with the count: a trailing slash leaves an empty final
	// segment, and an empty project or VPC would build a parent that matches
	// nothing. See parseVpcName.
	if parts[1] == "" || parts[3] == "" || parts[5] == "" {
		return "", "", "", false
	}

	return parts[1], parts[3], parts[5], true
}
