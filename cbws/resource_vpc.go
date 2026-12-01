package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/errwrap"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	vpcpb "go.cbws.cloud/api/vpc/v1alpha1"
)

// resourceVpc returns a *schema.Resource for a VPC in the vpc service.
//
// There is no update path, and that is the API's shape rather than an omission:
// Vpc carries only `name` and `parent`, both IMMUTABLE, and VpcService declares
// no UpdateVpc RPC at all. UpdateVpcRequest exists as a message in vpc.proto but
// nothing serves it, so every attribute here is ForceNew and the resource has no
// UpdateContext.
//
// DeleteVpc used to delete the record without looking for children, orphaning
// any private network inside it. The platform has inverted that: the service now
// refuses with FailedPrecondition while the VPC still contains private networks,
// naming them, and deprovisions before dropping the record. The failure mode is
// therefore a refused destroy rather than silent damage, which is what
// resourceVpcDelete's FailedPrecondition branch is for.
func resourceVpc() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A VPC in a CBWS project, the container a private network is created in.\n\n" +
			"~> **Only the internal build of the provider creates and destroys VPCs,** because a " +
			"VPC needs a network rollout by CBWS before it carries traffic. With the public " +
			"build, import an existing VPC with `terraform import` or an `import` block. " +
			"Destroying the resource then only removes the VPC from the state and leaves it in " +
			"place, and an apply that would create one, including a change that forces " +
			"replacement, fails.\n\n" +
			"~> **A VPC cannot be destroyed while it still contains private networks.** The " +
			"platform refuses with a `FailedPrecondition` naming the networks that are in the " +
			"way, rather than deleting the VPC and orphaning them. Keeping the private networks " +
			"in the same configuration is enough to avoid this, because Terraform's dependency " +
			"graph then destroys the children first. A network created outside this " +
			"configuration, or removed from it with `terraform state rm`, has to be deleted " +
			"separately before the VPC will go.",

		CreateContext: withDiag(resourceVpcCreate),
		ReadContext:   withDiag(resourceVpcRead),
		DeleteContext: withDiag(resourceVpcDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceVpcImportState,
		},

		// Generous relative to what the service does, which is finish the work
		// inline and hand back an operation with Done already set, so
		// waitForOperation returns without polling. The budget is here for the
		// day that changes rather than for today's behaviour.
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(10 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Delete: schema.DefaultTimeout(10 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"vpc_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the VPC, unique within its project. Letters, " +
					"digits and hyphens, and it may not end in a hyphen. Changing this forces a " +
					"new VPC to be created.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the VPC, " +
					"`projects/{project}/vpcs/{vpc_id}`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the VPC is created in. Defaults to the provider's " +
					"`project`. Changing this forces a new VPC to be created.",
			},
		},
	}
}

// internalVpcCreate and internalVpcDelete create and delete a VPC for real. Only
// the internal build sets them, in resource_vpc_internal.go, because a VPC needs
// a network rollout by CBWS before it carries traffic; the public build
// imports VPCs instead.
var internalVpcCreate, internalVpcDelete crudFunc

func resourceVpcCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	if internalBuild && internalVpcCreate != nil {
		return internalVpcCreate(ctx, d, meta)
	}

	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	return errImportOnly("VPC", fmt.Sprintf("projects/%s/vpcs/%s", project, d.Get("vpc_id").(string)))
}

func resourceVpcRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	v, err := config.clientVpc.UnderlyingClient().GetVpc(ctx, &vpcpb.GetVpcRequest{
		Name: d.Id(),
	})
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing VPC %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when reading VPC %s: {{err}}", d.Id()), err)
	}

	_ = d.Set("name", v.Name)

	// Derive vpc_id and project from the resource name rather than leaving them
	// to the configuration, so an import populates both. Doing it here rather
	// than in the importer keeps the apply and import paths identical; see the
	// same reasoning and the bug it fixes in resourceComputeMachineRead.
	if project, vpcID, ok := parseVpcName(v.Name); ok {
		_ = d.Set("project", project)
		_ = d.Set("vpc_id", vpcID)
	}

	return nil
}

// resourceVpcDelete forgets the VPC in the public build, which cannot create
// one again, and leaves it in place.
func resourceVpcDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	if internalBuild && internalVpcDelete != nil {
		return internalVpcDelete(ctx, d, meta)
	}

	return forgetImportOnly("VPC", d)
}

func resourceVpcImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, ok := parseVpcName(name); !ok {
		return nil, fmt.Errorf("invalid VPC ID %q, expected projects/{project}/vpcs/{vpc_id}", name)
	}

	if err := resourceVpcRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID when the VPC is gone, which for an import means the
	// name pointed at nothing. Returning the emptied ResourceData would have
	// Terraform report the unhelpful "import returned no resources".
	if d.Id() == "" {
		return nil, fmt.Errorf("VPC %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// parseVpcName splits a VPC resource name into its project and short name,
// reporting whether it had the projects/{project}/vpcs/{vpc} shape.
func parseVpcName(name string) (project, vpcID string, ok bool) {
	parts := strings.Split(name, "/")
	// The emptiness checks are not redundant with the count: "projects/p/vpcs/"
	// splits into four parts, the last of them empty, and would otherwise parse
	// as a VPC whose short name is "".
	if len(parts) != 4 || parts[0] != "projects" || parts[2] != "vpcs" || parts[1] == "" || parts[3] == "" {
		return "", "", false
	}

	return parts[1], parts[3], true
}
