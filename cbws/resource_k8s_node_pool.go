package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// resourceK8sNodePool returns a *schema.Resource for a set of identical worker
// nodes inside a cluster.
//
// A node pool is its own resource rather than a field of the cluster because it
// has a lifecycle of its own: it is created, resized and removed independently,
// each of those takes its own time, and a pool can be provisioning while the
// cluster around it serves.
func resourceK8sNodePool() *schema.Resource {
	return &schema.Resource{
		Description: "A set of identical worker nodes within a Kubernetes cluster. The node " +
			"count, the autoscaling settings and a machine type within the pool's zone can all " +
			"be changed without replacing the pool.\n\n" +
			"Changes to one cluster and its node pools are carried out one at a time, in the " +
			"order they were made. A change made while another is still rolling out to the " +
			"same cluster waits for it, so when one apply changes several pools of a cluster, " +
			"the last of them waits for all the others. Its timeout has to cover that wait as " +
			"well as its own rollout, and defaults to two hours for a create or a delete and " +
			"three hours for an update. A change whose timeout runs out is still carried out.",

		CreateContext: withDiag(resourceK8sNodePoolCreate),
		ReadContext:   withDiag(resourceK8sNodePoolRead),
		UpdateContext: withDiag(resourceK8sNodePoolUpdate),
		DeleteContext: withDiag(resourceK8sNodePoolDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceK8sNodePoolImportState,
		},

		// A pool's machines live in its zone, and the service refuses to move
		// them: it tells the caller to create a pool in the other zone instead.
		// Planning that as a replacement does exactly that, where an in-place
		// update would plan cleanly and then fail.
		CustomizeDiff: customdiff.ForceNewIfChange("machine_type", machineTypeChangesZone),

		// Every mutation queues behind any change already rolling out to the
		// same cluster, so each budget covers the changes ahead of it as well
		// as its own rollout.
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(120 * time.Minute),
			Read:   schema.DefaultTimeout(2 * time.Minute),
			// Changing the machine type replaces every node in the pool, which
			// takes as long as draining them takes.
			Update: schema.DefaultTimeout(180 * time.Minute),
			Delete: schema.DefaultTimeout(120 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateClusterName(),
				Description: "The full resource name of the cluster the pool belongs to, " +
					"`projects/{project}/regions/{region}/clusters/{cluster}`. The project and " +
					"the region come from it rather than being repeated here. Changing this " +
					"forces a new node pool to be created.",
			},
			"node_pool_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(2, 63),
				Description: "The short name of the node pool, unique within its cluster. " +
					"Changing this forces a new node pool to be created.",
			},
			// Not ForceNew. Within a zone the service replaces the pool's nodes
			// in place, so destroying the pool to change its size would drain
			// the same nodes and lose the pool's identity for nothing. A change
			// of zone is the exception, made a replacement by CustomizeDiff.
			"machine_type": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateMachineTypeName(),
				Description: "The machine type of the nodes in this pool, as " +
					"`zones/{zone}/types/{type}`, for example `zones/nl-ein-1/types/g4.16`. The " +
					"zone is part of a machine type's identity and has to be one of the " +
					"cluster's zones. Changing the type within the same zone replaces " +
					"every node in the pool, one drain at a time, without replacing the pool " +
					"itself. Changing the zone forces a new node pool to be created, because a " +
					"pool stays in the zone it was created in.",
			},
			"node_count": {
				Type:             schema.TypeInt,
				Optional:         true,
				Computed:         true,
				DiffSuppressFunc: suppressAutoscaledNodeCount,
				Description: "How many nodes the pool has. Ignored while `autoscaling.enabled` " +
					"is true, which sets the count from demand instead; a difference between " +
					"this and the live count is not a change while that is the case.",
			},
			"autoscaling": {
				Type:     schema.TypeList,
				Optional: true,
				Computed: true,
				MaxItems: 1,
				Description: "How the pool grows and shrinks with demand. Leaving the block out " +
					"leaves the pool at `node_count`.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"enabled": {
							Type:        schema.TypeBool,
							Required:    true,
							Description: "Whether the pool is scaled from demand.",
						},
						"min_node_count": {
							Type:     schema.TypeInt,
							Optional: true,
							Description: "The fewest nodes the pool is scaled to. Zero is a real " +
								"value here: it lets a pool that is idle cost nothing.",
						},
						"max_node_count": {
							Type:     schema.TypeInt,
							Optional: true,
							Description: "The most nodes the pool is scaled to. A ceiling rather " +
								"than a target, since nodes are created only for workloads that " +
								"are actually pending. It cannot be set below the number of " +
								"nodes the pool has, whether lowering it or turning autoscaling " +
								"on: the pool could not shrink back under it. Lower it once the " +
								"pool has fewer nodes.",
						},
					},
				},
			},
			// Optional and deliberately not Computed. A pool that declares no
			// version follows its cluster, and the read writes back what the
			// pool declares rather than what it resolves to, so leaving the
			// attribute out keeps state saying "follows the cluster". Marking
			// it Computed would fill it in from the read and silently pin a
			// pool that had been tracking.
			"version": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "The Kubernetes version this pool pins its nodes to, as " +
					"`major.minor.patch`. Left out, the pool follows the cluster's version and " +
					"moves with it; see `resolved_version` for what that currently comes to. A " +
					"pool's nodes may trail the control plane but never lead it, and by at most " +
					"three minor versions. The API has no spelling for returning a pinned pool " +
					"to following the cluster, so removing this from a configuration is refused.",
			},
			"resolved_version": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The Kubernetes version this pool comes to: `version` when the pool " +
					"pins one, and the cluster's version otherwise. It is what the pool is " +
					"configured to run rather than what its nodes are observed running, which " +
					"differ for as long as a change takes to roll out.",
			},
			"image": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The Compute image the pool's nodes boot, derived from " +
					"`resolved_version` and so moving when that does.",
			},
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the node pool, " +
					"`projects/{project}/regions/{region}/clusters/{cluster}/nodePools/{node_pool_id}`.",
			},
			"parent": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the cluster the node pool belongs to.",
			},
			"state": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The lifecycle state of the node pool, which is its own and not the " +
					"cluster's: `STATE_PROVISIONING`, `STATE_ACTIVE`, `STATE_RECONCILING`, " +
					"`STATE_DELETING` or `STATE_FAILED`. Workloads can be scheduled onto the " +
					"pool's nodes from `STATE_ACTIVE` onwards.",
			},
			"node_status": {
				Type:     schema.TypeList,
				Computed: true,
				Description: "What the pool's nodes are observed to be, as opposed to the " +
					"`node_count` and `machine_type` the pool was asked for. Empty when the " +
					"counts could not be established, which is not the same as a pool with no " +
					"nodes.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"total": {
							Type:     schema.TypeInt,
							Computed: true,
							Description: "How many nodes the pool has, ready or not. It may " +
								"exceed `node_count` while a change rolls out, because a " +
								"replacement node is created before the node it replaces is " +
								"removed, and while autoscaling is enabled it is the only count " +
								"that says how large the pool actually is.",
						},
						"ready": {
							Type:     schema.TypeInt,
							Computed: true,
							Description: "How many of those nodes will accept workloads. A node " +
								"still being created, draining or unhealthy counts in `total` " +
								"but not here.",
						},
						"up_to_date": {
							Type:     schema.TypeInt,
							Computed: true,
							Description: "How many of those nodes run the pool's current " +
								"configuration. Changing the machine type replaces every node a " +
								"batch at a time, and the change has finished rolling out once " +
								"this equals `total`.",
						},
					},
				},
			},
			"etag": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The node pool's value when it was last read, sent back on update " +
					"so that a write is refused if the pool changed in the meantime.",
			},
		},
	}
}

func resourceK8sNodePoolCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	clusterName := d.Get("cluster").(string)
	nodePoolID := d.Get("node_pool_id").(string)

	opts := []k8s.CreateNodePoolOption{}
	if nodeCount, ok := d.GetOk("node_count"); ok {
		opts = append(opts, k8s.WithCreateNodePoolNodeCount(int32(nodeCount.(int))))
	}
	if enabled, minNodeCount, maxNodeCount, ok := expandAutoscaling(d.Get("autoscaling")); ok {
		opts = append(opts, k8s.WithCreateNodePoolAutoscaling(enabled, minNodeCount, maxNodeCount))
	}
	if version, ok := d.GetOk("version"); ok {
		opts = append(opts, k8s.WithCreateNodePoolVersion(version.(string)))
	}

	log.Printf("[DEBUG] Creating new node pool %s in %s", nodePoolID, clusterName)

	// Acted on, for the reason given in resourceK8sClusterUpdate.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientK8s.CreateNodePool(ctx, clusterName, nodePoolID,
		d.Get("machine_type").(string), opts...)
	if err != nil {
		return fmt.Errorf("error creating node pool %s: %w", nodePoolID, err)
	}

	// Before the wait, for the reason given in resourceComputeMachineCreate.
	d.SetId(k8s.NodePoolResourceName(clusterName, nodePoolID))

	if _, err := waitForOperation(ctx, config.clientK8s.Longrunning(), operation,
		d.Timeout(schema.TimeoutCreate), fmt.Sprintf("creation of node pool %s", nodePoolID)); err != nil {
		return err
	}

	if err := resourceK8sNodePoolRead(ctx, d, meta); err != nil {
		return err
	}

	return errorIfNodePoolFailed(d)
}

func resourceK8sNodePoolRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	if _, _, ok := parseNodePoolName(d.Id()); !ok {
		return fmt.Errorf("invalid node pool ID %q, expected "+
			"projects/{project}/regions/{region}/clusters/{cluster}/nodePools/{node_pool_id}", d.Id())
	}

	config := meta.(*Config)

	nodePool, err := config.clientK8s.GetNodePool(ctx, d.Id())
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing node pool %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error when reading node pool %s: %w", d.Id(), err)
	}

	_ = d.Set("name", nodePool.Name)
	_ = d.Set("parent", nodePool.Parent)
	_ = d.Set("machine_type", nodePool.MachineType)
	_ = d.Set("node_count", nodePool.NodeCount)
	_ = d.Set("autoscaling", flattenAutoscaling(nodePool.Autoscaling))
	_ = d.Set("state", nodePool.State.String())
	_ = d.Set("etag", nodePool.Etag)
	_ = d.Set("version", nodePool.Version)
	_ = d.Set("resolved_version", nodePool.ResolvedVersion)
	_ = d.Set("image", nodePool.Image)
	_ = d.Set("node_status", flattenNodePoolStatus(nodePool.NodeStatus))

	// Derive the two configured attributes from the resource name so that an
	// import populates them and the next plan does not propose a replacement.
	if clusterName, nodePoolID, ok := parseNodePoolName(nodePool.Name); ok {
		_ = d.Set("cluster", clusterName)
		_ = d.Set("node_pool_id", nodePoolID)
	}

	return nil
}

func resourceK8sNodePoolUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	opts := []k8s.UpdateNodePoolOption{}
	if d.HasChange("machine_type") {
		opts = append(opts, k8s.WithUpdateNodePoolMachineType(d.Get("machine_type").(string)))
	}
	if d.HasChange("node_count") {
		opts = append(opts, k8s.WithUpdateNodePoolNodeCount(int32(d.Get("node_count").(int))))
	}
	if d.HasChange("version") {
		version := d.Get("version").(string)
		// The API accepts a version and nothing else on this path, so there is
		// no request that returns a pool to following its cluster. Saying so
		// here beats sending a call the service refuses for a reason the
		// practitioner would have to decode from the field name.
		if version == "" {
			return fmt.Errorf("node pool %s cannot have its version removed: the API takes a "+
				"version to pin to and has no spelling for returning a pool to its cluster's "+
				"version, so a pool that should follow the cluster again has to be replaced",
				d.Id())
		}

		opts = append(opts, k8s.WithUpdateNodePoolVersion(version))
	}
	if d.HasChange("autoscaling") {
		// Absent means disabled rather than unchanged: the mask path replaces
		// the whole block, so a configuration that drops it is asking for
		// autoscaling to stop.
		enabled, minNodeCount, maxNodeCount, _ := expandAutoscaling(d.Get("autoscaling"))
		opts = append(opts, k8s.WithUpdateNodePoolAutoscaling(enabled, minNodeCount, maxNodeCount))
	}

	if len(opts) == 0 {
		return resourceK8sNodePoolRead(ctx, d, meta)
	}

	if etag, ok := d.GetOk("etag"); ok {
		opts = append(opts, k8s.WithUpdateNodePoolEtag(etag.(string)))
	}

	// Acted on, for the reason given in resourceK8sClusterUpdate.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientK8s.UpdateNodePool(ctx, d.Id(), opts...)
	if err != nil {
		return fmt.Errorf("error updating node pool %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientK8s.Longrunning(), operation,
		d.Timeout(schema.TimeoutUpdate), fmt.Sprintf("update of node pool %s", d.Id())); err != nil {
		return err
	}

	if err := resourceK8sNodePoolRead(ctx, d, meta); err != nil {
		return err
	}

	return errorIfNodePoolFailed(d)
}

func resourceK8sNodePoolDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	// Acted on, for the reason given in resourceK8sClusterUpdate.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientK8s.DeleteNodePool(ctx, d.Id())
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Node pool %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error deleting node pool %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientK8s.Longrunning(), operation,
		d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of node pool %s", d.Id())); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceK8sNodePoolImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, ok := parseNodePoolName(name); !ok {
		return nil, fmt.Errorf("invalid node pool ID %q, expected "+
			"projects/{project}/regions/{region}/clusters/{cluster}/nodePools/{node_pool_id}", name)
	}

	if err := resourceK8sNodePoolRead(ctx, d, meta); err != nil {
		return nil, err
	}

	if d.Id() == "" {
		return nil, fmt.Errorf("node pool %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// errorIfNodePoolFailed turns a node pool that ended a create or an update in
// STATE_FAILED into an error, for the reason given on errorIfClusterFailed.
func errorIfNodePoolFailed(d *schema.ResourceData) error {
	if d.Id() == "" {
		return nil
	}

	if d.Get("state").(string) == k8spb.NodePool_STATE_FAILED.String() {
		return fmt.Errorf("node pool %s is in %s: the change did not complete and will not "+
			"complete on its own, so the pool has to be repaired or destroyed",
			d.Id(), k8spb.NodePool_STATE_FAILED.String())
	}

	return nil
}

// suppressAutoscaledNodeCount stops the live node count from reading as drift
// while the pool is scaled from demand.
//
// `node_count` is ignored by the service while autoscaling is enabled, so the
// count read back is whatever demand produced and has no reason to match a
// value in the configuration. Without this, a pool that scaled from 3 to 7
// would show a change on every plan and every apply would ask for a number the
// service discards.
//
// Only while autoscaling is enabled. With it off the count is the pool's size
// and a difference is a real change.
func suppressAutoscaledNodeCount(k, old, new string, d *schema.ResourceData) bool {
	if d == nil {
		return false
	}

	enabled, ok := d.GetOk("autoscaling.0.enabled")

	return ok && enabled.(bool)
}

// expandAutoscaling reads the autoscaling block, reporting whether one was
// configured at all.
//
// A block that is absent is not the same as one that is present and disabled:
// the first leaves the setting to the service on create, the second asks for it
// to be off.
func expandAutoscaling(v interface{}) (enabled bool, minNodeCount, maxNodeCount int32, ok bool) {
	blocks, isList := v.([]interface{})
	if !isList || len(blocks) == 0 || blocks[0] == nil {
		return false, 0, 0, false
	}

	block, isMap := blocks[0].(map[string]interface{})
	if !isMap {
		return false, 0, 0, false
	}

	enabled, _ = block["enabled"].(bool)
	min, _ := block["min_node_count"].(int)
	max, _ := block["max_node_count"].(int)

	return enabled, int32(min), int32(max), true
}

// flattenAutoscaling renders the autoscaling settings as the single-element
// list the schema stores. A pool with none reported comes back as an empty
// list rather than a disabled block, so that state says "the service told us
// nothing" instead of inventing a setting.
func flattenAutoscaling(a *k8spb.NodePool_Autoscaling) []interface{} {
	if a == nil {
		return []interface{}{}
	}

	return []interface{}{
		map[string]interface{}{
			"enabled":        a.GetEnabled(),
			"min_node_count": int(a.GetMinNodeCount()),
			"max_node_count": int(a.GetMaxNodeCount()),
		},
	}
}

// flattenNodePoolStatus renders a pool's observed node counts as the single-element list
// the schema stores.
//
// An absent message becomes an empty list rather than three zeros. The counts
// are published together or not at all, precisely so that "nobody could count
// them" stays distinguishable from a pool deliberately scaled down to nothing,
// and flattening the absence into zeros would throw that distinction away here
// instead.
func flattenNodePoolStatus(s *k8spb.NodePool_NodeStatus) []interface{} {
	if s == nil {
		return []interface{}{}
	}

	return []interface{}{
		map[string]interface{}{
			"total":      int(s.GetTotal()),
			"ready":      int(s.GetReady()),
			"up_to_date": int(s.GetUpToDate()),
		},
	}
}

// parseNodePoolName splits a node pool resource name into the full resource
// name of its cluster and its own short name, reporting whether it had the
// projects/{project}/regions/{region}/clusters/{cluster}/nodePools/{node_pool}
// shape.
//
// The collection identifier is matched literally, camelCase included, because
// that is how the API spells it and therefore how it appears in an ID a
// practitioner pastes into a terraform import.
func parseNodePoolName(name string) (clusterName, nodePoolID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 8 || parts[6] != "nodePools" || parts[7] == "" {
		return "", "", false
	}

	clusterName = strings.Join(parts[:6], "/")
	if _, _, _, clusterOK := parseClusterName(clusterName); !clusterOK {
		return "", "", false
	}

	return clusterName, parts[7], true
}
