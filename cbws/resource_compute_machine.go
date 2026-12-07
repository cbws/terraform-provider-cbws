package cbws

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/errwrap"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// resourceComputeMachine returns a *schema.Resource for a virtual machine in
// the compute service.
//
// UpdateContext carries two attributes. `type` is applied with ResizeMachine,
// and `service_account` with UpdateMachine, which compute serves for that field
// alone and only on a stopped machine. Everything else is either ForceNew,
// Computed, or `allow_stopping_for_update`, which only steers the update.
func resourceComputeMachine() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A virtual machine in a CBWS project. Creating, resizing and destroying a " +
			"machine are long-running operations, so an apply blocks until the platform reports " +
			"the machine built, resized or deleted.",

		CreateContext: withDiag(resourceComputeMachineCreate),
		ReadContext:   withDiag(resourceComputeMachineRead),
		UpdateContext: withDiag(resourceComputeMachineUpdate),
		DeleteContext: withDiag(resourceComputeMachineDelete),

		// A machine type resource name carries the zone, and ResizeMachine cannot
		// move a machine between zones: it resolves the target type by resource
		// name and never compares that type's zone with the machine's own, so a
		// cross-zone "resize" would land the machine on hardware in the wrong
		// place rather than being refused.
		// Keeping that case a replacement is the only honest option, so `type` is
		// ForceNew for a zone change and resizable within a zone.
		CustomizeDiff: customdiff.ForceNewIfChange("type", machineTypeChangesZone),

		Importer: &schema.ResourceImporter{
			StateContext: resourceComputeMachineImportState,
		},

		// These bound the LRO waits in create, resize and delete. Create and
		// delete were 30s and 2m, which never applied because nothing consulted
		// them; now that they do, they have to reflect how long provisioning a
		// machine actually takes. A create observed in CI takes around 30
		// seconds, so 30s left no margin at all.
		//
		// Update is the longest of the three because a resize is a cold
		// migration: compute stops the machine, moves it to a hypervisor that
		// fits the new flavour, confirms the resize and starts it again, so the
		// disk is copied. Compute's own tracker logs a warning at ten minutes
		// and keeps waiting, so a budget in that region would give up on
		// operations the platform still considers live.
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(20 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(30 * time.Minute),
			Delete: schema.DefaultTimeout(15 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"machine_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(6, 30),
				Description: "The short name of the machine, unique within its project. Six to 30 " +
					"characters, RFC 1035. Changing this forces a new machine to be created.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the machine, " +
					"`projects/{project}/machines/{machine_id}`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the machine is created in. Defaults to the provider's " +
					"`project`. Changing this forces a new machine to be created.",
			},
			"type": {
				Type:     schema.TypeString,
				Required: true,
				Description: "The machine type, as `zones/{zone}/types/{type}`, for example " +
					"`zones/nl-ein-1/types/g2.1`. This also selects the zone the machine runs in. " +
					"Changing the type within a zone resizes the machine in place, which **stops " +
					"and restarts it**, so plan for downtime even though the plan reads as an " +
					"in-place update. Changing the zone forces a new machine to be created, " +
					"because a resize cannot move a machine between zones. Some resizes are " +
					"refused by the platform and surface as an apply error rather than a plan " +
					"error: any resize into or out of the `s1` class, a target type whose " +
					"ephemeral disk is smaller than the current one, and a target type that is " +
					"out of stock.",
			},
			"image": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				Description: "The image to install, as `projects/{project}/images/{image}`, for " +
					"example `projects/undercloud/images/ubuntu-2404-lts`. Changing it **destroys " +
					"and recreates the machine, which loses its IP address**. The only in-place " +
					"alternative the platform offers is a reinstall, which keeps the address but " +
					"still erases the disk, and the provider does not use it yet.",
			},
			// Deliberately no ValidateFunc. Compute applies none to this field: it
			// defaults an empty value to machine_id and otherwise passes the
			// string through as the OpenStack server name. Validating it here
			// would reject values the API accepts, and the real constraint is
			// whatever the guest and OpenStack will tolerate, which is not
			// something the provider knows.
			"hostname": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The hostname the machine is given, which is also the name it takes in " +
					"the underlying platform. Defaults to `machine_id` when unset. Changing it forces " +
					"a new machine to be created.",
			},
			// userdata and ssh_keys are INPUT_ONLY in the API: CreateMachine
			// accepts them and no response, machine or operation, ever carries
			// them. So Read never sets either, and state holds what the apply
			// wrote.
			//
			// They are not write-only attributes, although that is the Terraform
			// concept for this. The SDK refuses WriteOnly together with ForceNew,
			// and on a list, and a write-only value is never in the plan, so a
			// change to it could not plan the replacement that a first-boot input
			// needs.
			//
			// Computed as well as Optional, so that removing either from a config
			// keeps the previous value in state instead of replacing the machine.
			// For an input that only takes effect on first boot that is the better
			// trade, and it is the behaviour hostname already has.
			"userdata": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "Cloud-init user data, passed to the machine on first boot. Stored in " +
					"plain text in Terraform state, so keep secrets out of it. Changing this forces " +
					"a new machine to be created, because it only takes effect on first boot. " +
					"Removing it from a config later does not plan a replacement. The platform " +
					"never reports this value back, so a change here is only detected against the " +
					"configuration, and an imported machine has none in state: set " +
					"`lifecycle { ignore_changes = [userdata] }` on an imported machine to keep a " +
					"configured value from replacing it.",
			},
			"ssh_keys": {
				Type:     schema.TypeList,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
				Description: "SSH public keys, in `authorized_keys` format, installed for the image's " +
					"default user on first boot. Changing this forces a new machine to be created. " +
					"Removing it from a config later does not plan a replacement. Like `userdata`, " +
					"the platform never reports these back, so a change is only detected against " +
					"the configuration and an imported machine has none in state, which " +
					"`ignore_changes` handles the same way. Not every " +
					"platform delivers the keys to a machine that also has `userdata` yet; when you " +
					"need both, put the keys in the user data instead.",
			},
			// No ValidateFunc, for the same reason as hostname: compute validates the
			// email and checks actAs on the account, and only it knows which
			// accounts exist.
			"service_account": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "The email of the service account the machine runs as, for example " +
					"`my-account@my-project.iam-sa.cbws.xyz`. Software on the machine gets access " +
					"tokens for it from the metadata service. Unset means the machine runs as no " +
					"service account. Setting it requires `iam.cbws.xyz/ServiceAccount/actAs` on the " +
					"account. The platform changes it only on a **stopped** machine, so changing or " +
					"removing it on a running machine fails unless `allow_stopping_for_update` is " +
					"`true`. A machine that already runs as an account and is imported without this " +
					"attribute in its configuration plans removing the account.",
			},
			// Only steers how an update is applied. The API has no such field, so
			// Read never sets it and an import starts from its default.
			"allow_stopping_for_update": {
				Type:     schema.TypeBool,
				Optional: true,
				Default:  false,
				Description: "Whether Terraform may stop a running machine to change " +
					"`service_account`, and start it again afterwards. Defaults to `false`, in " +
					"which case such a change on a running machine fails and the machine keeps " +
					"running. A machine that is already stopped is changed without this and left " +
					"stopped.",
			},
			// Named address rather than ipv4_address because that is the API's
			// name for it, and renaming it would break every config that reads it.
			"address": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The IPv4 address assigned to the machine. Empty on a machine with no " +
					"IPv4 address.",
			},
			"ipv6_address": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The IPv6 address assigned to the machine. Empty on a machine with no " +
					"IPv6 address, which is normal on a network with no IPv6 subnet.",
			},
			// OUTPUT_ONLY in machine.proto, so Computed alone. It was previously
			// Optional with a Default of STATE_RUNNING while Read overwrote it
			// from the server, which made Terraform log "produced an invalid
			// plan for cbws_compute_machine" on every plan, tolerated only by
			// the legacy SDK's escape hatch and a hard error under
			// terraform-plugin-framework. Default and Computed are mutually
			// exclusive, and there is nothing to default to anyway because
			// CreateMachine does not accept a desired state.
			"state": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The state reported by the platform, for example `STATE_RUNNING`. " +
					"Read-only: the API decides it, and a new machine starts running. Stopping or " +
					"starting a machine through Terraform is not supported yet, so this cannot be " +
					"used to drive the machine's power state.",
			},
		},
	}
}

func resourceComputeMachineCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	machineName := d.Get("machine_id").(string)
	machineType := d.Get("type").(string)
	machineImage := d.Get("image").(string)

	var err error
	log.Printf("[DEBUG]: Creating new machine %s", machineName)

	ctx = withIdempotencyKey(ctx)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}
	// hostname, userdata and ssh_keys are all optional to the API. Sending the
	// zero value for hostname is what asks compute to default it to the machine
	// name, so there is nothing to branch on here.
	var sshKeys []string
	for _, key := range d.Get("ssh_keys").([]interface{}) {
		sshKeys = append(sshKeys, key.(string))
	}
	operation, err := config.clientCompute.UnderlyingClient().CreateMachine(ctx, &computepb.CreateMachineRequest{
		Parent:    fmt.Sprintf("projects/%s", project),
		MachineId: machineName,
		Machine: &computepb.Machine{
			Type:     machineType,
			Image:    machineImage,
			Hostname: d.Get("hostname").(string),
			Userdata: d.Get("userdata").(string),
			SshKeys:  sshKeys,
			// Empty asks for no service account, which is also the API's default.
			ServiceAccount: d.Get("service_account").(string),
		},
	})
	if err != nil {
		return fmt.Errorf("error creating machine %s: %s. ", machineName, err)
	}

	// Record the machine before waiting for it, not after.
	//
	// CreateMachine returning means compute has already persisted the machine
	// (CreateDbUoW runs before the background build), so from here on a machine
	// exists whether or not the wait below succeeds. Terraform discards the
	// resource entirely when a create returns an error with no ID set --
	// helper/schema appends the diagnostics without returning early and then
	// nulls the state only when InstanceState.ID is empty -- so setting the ID
	// after the wait meant one UNAVAILABLE or one timeout left a built VM that
	// nothing tracked, and the next apply tried to create it again.
	//
	// Setting it here is right in both failure modes, because Read treats
	// NotFound as drift: if the operation genuinely failed, compute deletes the
	// machine record and the next refresh clears the ID and plans a clean
	// create; if the outcome is merely unknown, the next refresh adopts the
	// machine. Either way the operator sees a tainted resource instead of
	// inheriting an invisible one.
	d.SetId(fmt.Sprintf("projects/%s/machines/%s", project, machineName))

	// The response payload is deliberately not unpacked. The ID is built from
	// the request, and every attribute comes from the Read below, so decoding
	// CreateMachineResponse here only asserted its type and left the value
	// unread.
	if _, err := waitForOperation(ctx, config.clientCompute.Longrunning(), operation,
		d.Timeout(schema.TimeoutCreate), fmt.Sprintf("creation of machine %s", machineName)); err != nil {
		return err
	}

	return resourceComputeMachineRead(ctx, d, meta)
}

func resourceComputeMachineRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	p, err := config.clientCompute.UnderlyingClient().GetMachine(ctx, &computepb.GetMachineRequest{
		Name: d.Id(),
	})
	if err != nil {
		if e, ok := status.FromError(err); ok {
			switch e.Code() {
			case codes.NotFound:
				log.Printf("[WARN] Removing machine %s because it's gone", d.Id())
				// The resource doesn't exist anymore
				d.SetId("")

				return nil
			}
		}

		return errwrap.Wrapf(fmt.Sprintf("Error when reading machine %s: {{err}}", d.Id()), err)
	}

	_ = d.Set("name", p.Name)

	// machine_id and project come from the configuration on an apply and from
	// nowhere at all on an import, which left an imported machine holding
	// neither, so the next plan changed machine_id from absent to the configured
	// value on a ForceNew attribute and replaced the machine.
	//
	// Deriving both from the resource name here rather than in the importer fixes
	// that and keeps the two paths identical. It also writes the resolved project
	// into state on every read, so the provider-level fallback in getProject no
	// longer leaves the attribute empty. The two siblings that do get this right
	// parse the ID in their importer instead (resource_service_account.go,
	// resource_project_service.go).
	if parts := strings.Split(p.Name, "/"); len(parts) == 4 {
		_ = d.Set("project", parts[1])
		_ = d.Set("machine_id", parts[3])
	}

	_ = d.Set("type", p.Type)
	_ = d.Set("image", p.Image)
	_ = d.Set("address", p.Address)
	_ = d.Set("ipv6_address", p.Ipv6Address)
	_ = d.Set("state", p.State.String())
	// Read back rather than left to config alone, so drift is detected. It is
	// ForceNew, so a difference plans a replacement.
	_ = d.Set("hostname", p.Hostname)
	_ = d.Set("service_account", p.ServiceAccount)

	// userdata and ssh_keys are deliberately not set. Both are INPUT_ONLY, so the
	// response always holds them empty, and writing that into state would make
	// the config and the state disagree on a ForceNew attribute and replace the
	// machine on every apply. State keeps the values the apply wrote.

	return nil
}

// resourceComputeMachineUpdate applies a change to `service_account` with
// UpdateMachine and a change to `type` with ResizeMachine.
//
// A type change only ever arrives here within a zone: CustomizeDiff has already
// turned a zone change into a replacement.
//
// The service account goes first, so that a refusal, from compute or for want
// of allow_stopping_for_update, fails the apply before a slow resize has run.
//
// The read at the end is what keeps a resize honest. Compute persists the new
// machine type only once the server reports ACTIVE, so a resize that fails in
// OpenStack leaves the old type in place, and this read brings it back into
// state instead of recording the type the config asked for. That matters
// because a resize that errors on the hypervisor still completes its operation
// without an error attached, so the wait below cannot be
// the only thing consulted.
func resourceComputeMachineUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	// On an error the SDK records the planned values in state unless partial
	// mode is on, which would record a refused service account change as
	// applied, and a plan with -refresh=false would then find nothing to do.
	// Partial mode keeps the prior state instead. It is turned off before the
	// read at the end, because in partial mode the values Read sets are not
	// recorded either.
	d.Partial(true)

	if d.HasChange("service_account") {
		if err := updateComputeMachineServiceAccount(ctx, d, config); err != nil {
			return err
		}
	}

	if d.HasChange("type") {
		machineType := d.Get("type").(string)

		log.Printf("[DEBUG]: Resizing machine %s to %s", d.Id(), machineType)

		ctx = withIdempotencyKey(ctx)

		operation, err := config.clientCompute.UnderlyingClient().ResizeMachine(ctx, &computepb.ResizeMachineRequest{
			Name: d.Id(),
			Type: machineType,
		})
		if err != nil {
			return fmt.Errorf("error resizing machine %s to %s: %w", d.Id(), machineType, err)
		}

		if _, err := waitForOperation(ctx, config.clientCompute.Longrunning(), operation,
			d.Timeout(schema.TimeoutUpdate), fmt.Sprintf("resize of machine %s", d.Id())); err != nil {
			return err
		}
	}

	d.Partial(false)

	return resourceComputeMachineRead(ctx, d, meta)
}

// updateComputeMachineServiceAccount changes the service account a machine runs
// as. Compute accepts the change only on a stopped machine and refuses it with
// the reason MACHINE_NOT_STOPPED otherwise.
//
// Without allow_stopping_for_update the call goes straight to compute, which is
// the authority on whether the machine counts as stopped. With it, a machine
// that is not stopped is stopped first and started again afterwards, also when
// the change itself fails, so the apply leaves the machine running as it found
// it. A machine that was already stopped stays stopped.
//
// Each call takes its own idempotency key from ctx, which carries none.
// Compute adopts the key as the operation's id, so a key shared by the stop
// and the update would answer the update with the stop's operation.
func updateComputeMachineServiceAccount(ctx context.Context, d *schema.ResourceData, config *Config) error {
	client := config.clientCompute.UnderlyingClient()
	budget := d.Timeout(schema.TimeoutUpdate)
	serviceAccount := d.Get("service_account").(string)

	restart := false
	if d.Get("allow_stopping_for_update").(bool) {
		machine, err := client.GetMachine(ctx, &computepb.GetMachineRequest{Name: d.Id()})
		if err != nil {
			return fmt.Errorf("error reading machine %s before changing its service account: %w", d.Id(), err)
		}

		if machine.State != computepb.Machine_STATE_TERMINATED {
			log.Printf("[DEBUG]: Stopping machine %s to change its service account", d.Id())

			stopCtx := withIdempotencyKey(ctx)
			operation, err := client.StopMachine(stopCtx, &computepb.StopMachineRequest{Name: d.Id()})
			if err != nil {
				return fmt.Errorf("error stopping machine %s to change its service account: %w", d.Id(), err)
			}
			if _, err := waitForOperation(stopCtx, config.clientCompute.Longrunning(), operation,
				budget, fmt.Sprintf("stop of machine %s", d.Id())); err != nil {
				return err
			}

			restart = true
		}
	}

	log.Printf("[DEBUG]: Setting the service account of machine %s to %q", d.Id(), serviceAccount)

	updateCtx := withIdempotencyKey(ctx)
	err := func() error {
		operation, err := client.UpdateMachine(updateCtx, &computepb.UpdateMachineRequest{
			Machine: &computepb.Machine{
				Name:           d.Id(),
				ServiceAccount: serviceAccount,
			},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"service_account"}},
		})
		if err != nil {
			return fmt.Errorf("error changing the service account of machine %s: %w", d.Id(), err)
		}

		_, err = waitForOperation(updateCtx, config.clientCompute.Longrunning(), operation,
			budget, fmt.Sprintf("service account change of machine %s", d.Id()))

		return err
	}()

	if !restart {
		return err
	}

	log.Printf("[DEBUG]: Starting machine %s after changing its service account", d.Id())

	startCtx := withIdempotencyKey(ctx)
	operation, startErr := client.StartMachine(startCtx, &computepb.StartMachineRequest{Name: d.Id()})
	if startErr == nil {
		_, startErr = waitForOperation(startCtx, config.clientCompute.Longrunning(), operation,
			budget, fmt.Sprintf("start of machine %s", d.Id()))
	}
	if startErr != nil {
		startErr = fmt.Errorf("error starting machine %s again after stopping it to change its service account: %w",
			d.Id(), startErr)
	}

	return errors.Join(err, startErr)
}

func resourceComputeMachineDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientCompute.UnderlyingClient().DeleteMachine(ctx, &computepb.DeleteMachineRequest{
		Name: d.Id(),
	})
	if err != nil {
		// A machine that is already gone satisfies a destroy: the end state the
		// operator asked for has been reached, so failing here only leaves them
		// with a resource in state and no way to remove it but terraform state
		// rm.
		//
		// Read's NotFound handling does not cover this, because a destroy does
		// not have to be preceded by a refresh. Compute removes the machine
		// record when a build fails, and an acceptance run showed the destroy
		// arriving 0.8s after the failed create with no GetMachine in between.
		// terraform destroy -refresh=false lands in the same place.
		if isNotFound(err) {
			log.Printf("[WARN] Machine %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error deleting machine %s: %w", d.Id(), err)
	}

	// DeleteMachine's operation declares response_type google.protobuf.Empty, so
	// there is nothing to unpack. Decoding it into any message would turn a
	// successful delete into a failed apply on a type-URL mismatch, and compute
	// currently leaves the response unset, so a decode would also break the day
	// it starts filling it.
	if _, err := waitForOperation(ctx, config.clientCompute.Longrunning(), operation,
		d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of machine %s", d.Id())); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

// machineTypeChangesZone reports whether a change to `type` moves the machine
// to another zone, in which case the change has to be a replacement rather than
// a resize.
//
// It is a customdiff.ValueChangeConditionFunc, so it also runs on a create,
// where the old value is empty. That is not a zone change and must not be
// treated as one: d.ForceNew on a create diff is meaningless, and the SDK would
// only log a warning about it.
func machineTypeChangesZone(_ context.Context, oldValue, newValue, _ interface{}) bool {
	oldType, ok := oldValue.(string)
	if !ok || oldType == "" {
		return false
	}
	newType, ok := newValue.(string)
	if !ok {
		return false
	}

	return machineTypeZone(oldType) != machineTypeZone(newType)
}

// machineTypeZone returns the zone segment of a machine type resource name, or
// the empty string when the value is not in the zones/{zone}/types/{type} form
// the API requires. An unparseable value therefore compares unequal to a
// parseable one, which makes the diff a replacement: the conservative direction
// for something the resize path cannot be trusted with.
func machineTypeZone(machineType string) string {
	zone, _, err := parseMachineTypeName(machineType)
	if err != nil {
		return ""
	}

	return zone
}

func resourceComputeMachineImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	// An import does not apply schema defaults, and Read never sets this, so
	// without it the imported state would lack an attribute that every applied
	// state holds.
	_ = d.Set("allow_stopping_for_update", false)

	err := resourceComputeMachineRead(ctx, d, meta)
	if err != nil {
		return nil, err
	}

	return []*schema.ResourceData{d}, nil
}
