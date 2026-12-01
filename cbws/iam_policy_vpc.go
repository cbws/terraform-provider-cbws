package cbws

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The two policies the vpc service carries, and the six resources over them.
//
// A VPC and a private network are the only resources in the service that have a
// policy of their own. A subnet and a port do not: they inherit from the
// private network above them, and the service refuses a policy call naming one,
// so there is nothing here to write them with.
//
// The two are related by inheritance rather than by being the same policy. A
// binding on a VPC reaches every private network in it; a binding on one
// network reaches that segment alone and nothing else in the VPC. That is what
// makes both worth having, and it is also why the two families are kept
// visibly apart: they read as siblings and are not equally broad.
//
// What a network's policy decides, above all, is who may put a port on the
// segment. CreatePort checks `PrivateNetwork/attach` against the network being
// attached to, so a network carrying another project's machines is opened by
// granting that permission here or on the VPC above it, and by nothing else.

// vpcPolicyUpdater is the policyUpdater for both, shared by every
// cbws_vpc_vpc_iam_* and cbws_vpc_private_network_iam_* resource.
//
// The calls go to the vpc service itself rather than to IAM, which is what
// makes them reachable at all: the policy lives in IAM, but IAM's surface for a
// policy on an arbitrary resource is the backchannel, which is internal. The
// vpc service checks the caller's permission on the named resource and then
// forwards to that backchannel with its own credentials, the way Projects and
// Service Management do for the resources they own.
type vpcPolicyUpdater struct {
	config *Config

	// name is the resource the policy hangs off, relative:
	// projects/{project}/vpcs/{vpc} for a VPC, and that name plus
	// /privateNetworks/{private_network} for a network. The service resolves
	// which of the two it was given from the shape of the name and checks a
	// different permission for each, so those two shapes are the only names it
	// accepts.
	name string

	// describe is how the resource reads in an error message. A field rather
	// than something derived from name, because the name alone does not say
	// which of the two kinds it is.
	describe string
}

func newVpcPolicyUpdater(config *Config, name string) vpcPolicyUpdater {
	return vpcPolicyUpdater{
		config:   config,
		name:     name,
		describe: fmt.Sprintf("VPC %q", name),
	}
}

func newPrivateNetworkPolicyUpdater(config *Config, name string) vpcPolicyUpdater {
	return vpcPolicyUpdater{
		config:   config,
		name:     name,
		describe: fmt.Sprintf("private network %q", name),
	}
}

func (u vpcPolicyUpdater) GetPolicy(ctx context.Context) (*policypb.Policy, error) {
	return u.config.clientVpc.UnderlyingClient().GetPolicy(ctx, &policypb.GetPolicyRequest{
		Resource: u.name,
	})
}

// SetPolicy writes the policy whole, including the etag it was read with, which
// is what makes the write a compare-and-swap rather than an overwrite of
// whatever arrived in between.
//
// No Idempotency-Key, unlike every other mutating call this provider makes to
// the vpc service. The header is consumed by the command services that start a
// long-running operation, so that a repeated key resolves to the operation the
// first call began; a policy write starts none and nothing on that path reads
// the header. Attaching one anyway would be a mechanism with no consumer.
func (u vpcPolicyUpdater) SetPolicy(ctx context.Context, policy *policypb.Policy) error {
	_, err := u.config.clientVpc.UnderlyingClient().SetPolicy(ctx, &policypb.SetPolicyRequest{
		Resource: u.name,
		Policy:   policy,
	})

	return err
}

// MutexKey keys on the resource rather than on the route to it, as the other
// updaters do, so that two resources aimed at one policy serialise even if a
// later updater reaches that policy by a different RPC. A VPC and a private
// network below it are different policies and so take different keys: writes to
// them have no reason to wait for each other.
func (u vpcPolicyUpdater) MutexKey() string {
	return "iam-policy/" + u.name
}

func (u vpcPolicyUpdater) DescribeResource() string {
	return u.describe
}

// vpcPolicyName and privateNetworkPolicyName build the names the service
// accepts. They are the resource names of the VPC and the private network
// themselves, because a policy is an attribute of the resource rather than a
// resource with a name of its own.
func vpcPolicyName(project, vpcID string) string {
	return fmt.Sprintf("projects/%s/vpcs/%s", project, vpcID)
}

func privateNetworkPolicyName(project, vpcName, privateNetworkID string) string {
	return fmt.Sprintf("projects/%s/vpcs/%s/privateNetworks/%s", project, vpcName, privateNetworkID)
}

// parseVpcPolicyName and parsePrivateNetworkPolicyName are the resources'
// parsers reported as InvalidArgument, which is the form the tiers want: an
// importer rejects a malformed ID before any API call, so the mistake is
// reported as itself rather than as a failed request.
//
// Neither accepts the other's name, and that falls out of the shapes rather
// than being checked for: a VPC name has four segments and a private network's
// has six. It matters because a write aimed at the wrong one of the two
// succeeds, and grants on a whole VPC what was meant for one segment.
func parseVpcPolicyName(name string) (project, vpcID string, err error) {
	project, vpcID, ok := parseVpcName(name)
	if !ok {
		return "", "", status.Error(codes.InvalidArgument,
			"id should be in format of projects/{project}/vpcs/{vpc}")
	}

	return project, vpcID, nil
}

func parsePrivateNetworkPolicyName(name string) (project, vpcName, privateNetworkID string, err error) {
	project, vpcName, privateNetworkID, ok := parsePrivateNetworkName(name)
	if !ok {
		return "", "", "", status.Error(codes.InvalidArgument,
			"id should be in format of projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}")
	}

	return project, vpcName, privateNetworkID, nil
}

// vpcIAMParent plugs a VPC into the generated tiers.
//
// It identifies itself by the same attributes cbws_vpc_vpc does, `vpc_id` plus
// an optional `project`, rather than by one attribute holding the whole
// resource name. That is what lets a configuration write
// `vpc_id = cbws_vpc_vpc.example.vpc_id` and inherit the provider's project,
// which is how every other vpc resource is written.
func vpcIAMParent() iamParent {
	return iamParent{
		kind:     "VPC",
		typeName: "vpc_vpc",
		note:     vpcIAMNote,

		schema: map[string]*schema.Schema{
			"vpc_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the VPC whose IAM policy this resource manages, " +
					"the `vpc_id` of a `cbws_vpc_vpc`. Changing this moves the declaration to the " +
					"other VPC and leaves this one's policy as it stands.",
			},
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ForceNew:     true,
				ValidateFunc: validateProjectName(),
				Description: "The project the VPC is in. Defaults to the provider's `project`. " +
					"Changing this moves the declaration to the VPC of the same name in the other " +
					"project.",
			},
		},

		name: func(d *schema.ResourceData, config *Config) (string, error) {
			project, err := getProject(d, config)
			if err != nil {
				return "", err
			}

			return vpcPolicyName(project, d.Get("vpc_id").(string)), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			project, vpcID, err := parseVpcPolicyName(name)
			if err != nil {
				return err
			}

			if err := d.Set("project", project); err != nil {
				return err
			}

			return d.Set("vpc_id", vpcID)
		},

		validateName: func(name string) error {
			_, _, err := parseVpcPolicyName(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			return newVpcPolicyUpdater(config, name)
		},
	}
}

// privateNetworkIAMParent plugs a private network into the generated tiers.
//
// Three attributes rather than two, mirroring cbws_vpc_private_network: the
// network's short name, the VPC it is in, which defaults to `default` there and
// here for the same reason, and the project.
func privateNetworkIAMParent() iamParent {
	return iamParent{
		kind:     "private network",
		typeName: "vpc_private_network",
		note:     privateNetworkIAMNote,

		schema: map[string]*schema.Schema{
			"private_network_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the private network whose IAM policy this " +
					"resource manages, the `private_network_id` of a " +
					"`cbws_vpc_private_network`. Changing this moves the declaration to the other " +
					"network and leaves this one's policy as it stands.",
			},
			"vpc": {
				Type:         schema.TypeString,
				Optional:     true,
				ForceNew:     true,
				Default:      defaultVpcName,
				ValidateFunc: validateVpcName(),
				Description: "The short name of the VPC the private network is in. Defaults to " +
					"`default`, as it does on `cbws_vpc_private_network`.",
			},
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ForceNew:     true,
				ValidateFunc: validateProjectName(),
				Description: "The project the private network is in. Defaults to the provider's " +
					"`project`.",
			},
		},

		name: func(d *schema.ResourceData, config *Config) (string, error) {
			project, err := getProject(d, config)
			if err != nil {
				return "", err
			}

			return privateNetworkPolicyName(
				project,
				d.Get("vpc").(string),
				d.Get("private_network_id").(string),
			), nil
		},

		setName: func(d *schema.ResourceData, name string) error {
			project, vpcName, privateNetworkID, err := parsePrivateNetworkPolicyName(name)
			if err != nil {
				return err
			}

			if err := d.Set("project", project); err != nil {
				return err
			}
			if err := d.Set("vpc", vpcName); err != nil {
				return err
			}

			return d.Set("private_network_id", privateNetworkID)
		},

		validateName: func(name string) error {
			_, _, _, err := parsePrivateNetworkPolicyName(name)

			return err
		},

		updater: func(config *Config, name string) policyUpdater {
			return newPrivateNetworkPolicyUpdater(config, name)
		},
	}
}

// vpcIAMNote and privateNetworkIAMNote are what the shared tier wording does
// not say about these two parents: which resources a binding reaches. The
// template's "authoritative for one role" reads identically for both, and the
// difference between them is the whole reason both exist.
const vpcIAMNote = "Mind the reach: a binding on a VPC is inherited by every private network in " +
	"it, so it grants the role across the whole VPC rather than on one segment. To grant a role " +
	"on a single private network, use the `cbws_vpc_private_network_iam_*` resources instead."

const privateNetworkIAMNote = "This reaches one segment: the private network named here, and not " +
	"the rest of the VPC. It is a policy of its own rather than part of the VPC's, so a network " +
	"also carries whatever the VPC above it grants, and removing a binding here does not remove " +
	"one written with a `cbws_vpc_vpc_iam_*` resource."

// resourceVpcIAMPolicy is the authoritative tier for a VPC.
func resourceVpcIAMPolicy() *schema.Resource {
	return iamPolicyResource(vpcIAMParent(), vpcIAMPolicyDescription)
}

const vpcIAMPolicyDescription = "The complete IAM policy of a VPC, declaring every role binding on " +
	"the VPC and therefore on every private network in it. This is authoritative: applying it " +
	"replaces the VPC's existing policy, including bindings made outside Terraform, and " +
	"destroying it removes every binding, which withdraws access from every segment in the VPC at " +
	"once. The policies that exist today were written before the API that manages them, so most " +
	"of them were made by hand: import the policy and confirm an empty plan before changing " +
	"anything, because an apply adopts what is there and then corrects it to match the " +
	"configuration in the same step. It must not be combined with any resource that manages part " +
	"of the same VPC's policy, or the two will fight over what the policy should say. To declare " +
	"the policy of a single private network, use `cbws_vpc_private_network_iam_policy`."

// resourcePrivateNetworkIAMPolicy is the authoritative tier for a private
// network.
func resourcePrivateNetworkIAMPolicy() *schema.Resource {
	return iamPolicyResource(privateNetworkIAMParent(), privateNetworkIAMPolicyDescription)
}

const privateNetworkIAMPolicyDescription = "The complete IAM policy of a private network, " +
	"declaring every role binding on that one segment. This is what makes a network shareable: " +
	"creating a port on it is checked against this policy, so a network carrying another " +
	"project's machines is opened by granting `PrivateNetwork/attach` here, or on the VPC above " +
	"it. This is authoritative: applying it replaces the network's existing policy, including " +
	"bindings made outside Terraform, and destroying it removes every binding, which detaches " +
	"nothing that is already attached but stops anyone from attaching again. What the VPC above " +
	"it grants is inherited on top of this and is not declared here; that policy is " +
	"`cbws_vpc_vpc_iam_policy`. The policies that exist today were written before the API that " +
	"manages them, so import and confirm an empty plan before changing anything. It must not be " +
	"combined with any resource that manages part of the same network's policy."
