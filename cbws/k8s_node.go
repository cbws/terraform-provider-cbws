package cbws

import (
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// nodeAttributes are everything a node reports, shared by the node and nodes
// data sources so the two cannot drift apart.
//
// Every attribute is computed. A node is what a pool's size and the autoscaler
// between them produce, so there is nothing for a configuration to write, and a
// node created by hand would be state the cluster's own configuration does not
// hold and the next reconcile would remove.
func nodeAttributes() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"name": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The full resource name of the node.",
		},
		"parent": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the node pool holding the node. A node read " +
				"through the pool wildcard comes back under the pool that really holds it, so " +
				"this is where that answer arrives.",
		},
		"node_pool_id": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The short name of the node pool holding the node.",
		},
		"zone": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The zone the node runs in, as `nl-ein-1`. Empty where the cluster does " +
				"not place its nodes by zone, which is most of them; empty means the node has " +
				"no zone rather than that its zone is unknown.",
		},
		"version": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The Kubernetes version the node was created for, which is what makes a " +
				"node left behind by an upgrade recognisable. What the node reports running is " +
				"`node_status.0.kubelet_version`, and the two differ while a version change " +
				"rolls out.",
		},
		"state": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "Where the node is in its life: `STATE_PROVISIONING`, `STATE_STAGING`, " +
				"`STATE_ACTIVE`, `STATE_RECONCILING`, `STATE_DELETING` or `STATE_FAILED`. " +
				"`STATE_PROVISIONING` means the node has no machine under it yet, and a node " +
				"that stays there is one whose machine cannot be created. `STATE_STAGING` means " +
				"its machine exists and is booting, and the node has not joined the cluster " +
				"yet.\n\n" +
				"It says whether the node has joined the cluster and whether anything is being " +
				"done to it, and deliberately not whether it is healthy. A node can be " +
				"`STATE_ACTIVE` and refusing work; `node_status.0.ready` is what answers that.",
		},
		"machine": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the Compute machine behind this node. Empty " +
				"when there is none to name, which is every node today.",
		},
		"node_status": {
			Type:     schema.TypeList,
			Computed: true,
			Description: "What the node is observed to be, as opposed to what it was created as. " +
				"It moves on its own, so two reads of a node nobody changed may differ.",
			Elem: &schema.Resource{
				Schema: map[string]*schema.Schema{
					"ready": {
						Type:     schema.TypeBool,
						Computed: true,
						Description: "Whether the node is accepting workloads. This is the node's " +
							"own answer rather than an inference from `state`: a node that has " +
							"joined the cluster and stopped accepting work keeps its state and " +
							"turns this false. A pod that will not schedule is usually a node " +
							"where this is false.",
					},
					"message": {
						Type:     schema.TypeString,
						Computed: true,
						Description: "Why the node is not accepting workloads, and empty while it " +
							"is. It is the summary the cluster itself produced, already folding " +
							"in the detail of everything wrong at once, so a caller who only " +
							"wants to know what to do next needs nothing but this.",
					},
					"kubelet_version": {
						Type:     schema.TypeString,
						Computed: true,
						Description: "The Kubernetes version the node reports running. The only " +
							"honest answer to what a pool is running while a version change " +
							"rolls out, since a pool genuinely runs two versions at once for as " +
							"long as that takes.",
					},
					"conditions": {
						Type:     schema.TypeList,
						Computed: true,
						Description: "Everything the cluster reports about the node, one entry " +
							"per thing it has an opinion on. `ready` and `message` are built " +
							"from these and answer the common question; these are for knowing " +
							"which part is wrong and since when.",
						Elem: &schema.Resource{
							Schema: map[string]*schema.Schema{
								"type": {
									Type:     schema.TypeString,
									Computed: true,
									Description: "What the condition is about, such as `NodeReady` " +
										"or `UpToDate`.",
								},
								"status": {
									Type:     schema.TypeString,
									Computed: true,
									Description: "Whether the condition holds: `STATUS_TRUE`, " +
										"`STATUS_FALSE` or `STATUS_UNKNOWN`. Three-valued rather " +
										"than a boolean, because a cluster that could not " +
										"determine a condition says so, and that is a different " +
										"answer from the condition not holding.\n\n" +
										"Which way round a condition reads is its own: some are " +
										"true when all is well and some are true when something " +
										"is happening, so read this against `type` rather than " +
										"as good or bad on its own.",
								},
								"reason": {
									Type:     schema.TypeString,
									Computed: true,
									Description: "A short machine-readable reason, such as " +
										"`NodeNotReady`, suitable for deciding on. It names the " +
										"condition's current position rather than explaining it.",
								},
								"message": {
									Type:     schema.TypeString,
									Computed: true,
									Description: "What the cluster has to say about this " +
										"condition, in prose meant for a person. Empty where " +
										"there is nothing to add beyond the reason.",
								},
								"last_transition_time": {
									Type:     schema.TypeString,
									Computed: true,
									Description: "When the condition last changed, as RFC 3339. " +
										"Empty where the cluster did not say.",
								},
							},
						},
					},
				},
			},
		},
	}
}

// flattenNode renders a node as the attribute map both data sources store.
//
// It takes the wrapper's alias, which is what both call sites hold. The alias
// is a defined pointer type, so the generated getters are not in its method set
// and it is converted back before anything is read off it.
func flattenNode(node k8s.Node) map[string]interface{} {
	held := (*k8spb.Node)(node)

	_, nodePoolID, _, _ := parseNodeName(held.GetName())

	return map[string]interface{}{
		"name":         held.GetName(),
		"parent":       held.GetParent(),
		"node_pool_id": nodePoolID,
		"zone":         held.GetZone(),
		"version":      held.GetVersion(),
		"state":        held.GetState().String(),
		"machine":      held.GetMachine(),
		"node_status":  flattenNodeStatus(held.GetNodeStatus()),
	}
}

// flattenNodeStatus renders what a node reports about itself as the
// single-element list the schema stores.
//
// An absent status yields an empty list rather than a block of zero values,
// which keeps the response's own distinction: the status is read from the
// cluster the node belongs to, so its absence means nobody asked rather than
// that the node reported nothing.
func flattenNodeStatus(status *k8spb.Node_NodeStatus) []interface{} {
	if status == nil {
		return []interface{}{}
	}

	return []interface{}{
		map[string]interface{}{
			"ready":           status.GetReady(),
			"message":         status.GetMessage(),
			"kubelet_version": status.GetKubeletVersion(),
			"conditions":      flattenNodeConditions(status.GetConditions()),
		},
	}
}

func flattenNodeConditions(conditions []*k8spb.Node_Condition) []interface{} {
	flattened := make([]interface{}, 0, len(conditions))
	for _, condition := range conditions {
		lastTransition := ""
		if at := condition.GetLastTransitionTime(); at != nil {
			lastTransition = at.AsTime().Format(time.RFC3339)
		}

		flattened = append(flattened, map[string]interface{}{
			"type":                 condition.GetType(),
			"status":               condition.GetStatus().String(),
			"reason":               condition.GetReason(),
			"message":              condition.GetMessage(),
			"last_transition_time": lastTransition,
		})
	}

	return flattened
}

// parseNodeName splits a node resource name into the full resource name of its
// cluster, the short name of its pool and its own short name, reporting whether
// it had the
// projects/{project}/regions/{region}/clusters/{cluster}/nodePools/{node_pool}/nodes/{node}
// shape.
//
// The pool segment may be the wildcard, because that is a name the API accepts
// and therefore one a practitioner may hold.
func parseNodeName(name string) (nodePoolName, nodePoolID, nodeID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 10 || parts[8] != "nodes" || parts[9] == "" {
		return "", "", "", false
	}

	nodePoolName = strings.Join(parts[:8], "/")
	if _, poolID, poolOK := parseNodePoolName(nodePoolName); poolOK {
		return nodePoolName, poolID, parts[9], true
	}

	return "", "", "", false
}
