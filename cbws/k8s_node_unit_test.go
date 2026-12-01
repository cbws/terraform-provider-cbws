package cbws

import (
	"reflect"
	"testing"
	"time"

	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

func TestParseNodeName(t *testing.T) {
	t.Parallel()

	cluster := "projects/my-project/regions/nl-ein/clusters/some-cluster"

	t.Run("a node under a named pool", func(t *testing.T) {
		pool, poolID, nodeID, ok := parseNodeName(cluster + "/nodePools/workers/nodes/some-node")
		if !ok {
			t.Fatal("got not ok, want ok")
		}
		if want := cluster + "/nodePools/workers"; pool != want {
			t.Errorf("pool: got %q, want %q", pool, want)
		}
		if poolID != "workers" {
			t.Errorf("pool id: got %q, want %q", poolID, "workers")
		}
		if nodeID != "some-node" {
			t.Errorf("node id: got %q, want %q", nodeID, "some-node")
		}
	})

	// The wildcard is a name the API accepts, so it is a name a practitioner
	// may be holding and this has to take it rather than reject it.
	t.Run("a node under the pool wildcard", func(t *testing.T) {
		_, poolID, nodeID, ok := parseNodeName(cluster + "/nodePools/-/nodes/some-node")
		if !ok {
			t.Fatal("got not ok, want ok")
		}
		if poolID != k8s.NodePoolsWildcard {
			t.Errorf("pool id: got %q, want %q", poolID, k8s.NodePoolsWildcard)
		}
		if nodeID != "some-node" {
			t.Errorf("node id: got %q, want %q", nodeID, "some-node")
		}
	})

	for label, name := range map[string]string{
		"a node pool":             cluster + "/nodePools/workers",
		"the wrong collection":    cluster + "/nodePools/workers/Nodes/some-node",
		"no node":                 cluster + "/nodePools/workers/nodes/",
		"a malformed cluster":     "projects/my-project/clusters/some-cluster/nodePools/w/nodes/n",
		"a trailing slash":        cluster + "/nodePools/workers/nodes/some-node/",
		"something else entirely": "some-node",
	} {
		t.Run("rejects "+label, func(t *testing.T) {
			if _, _, _, ok := parseNodeName(name); ok {
				t.Errorf("%q: got ok, want not ok", name)
			}
		})
	}
}

func TestFlattenNode(t *testing.T) {
	t.Parallel()

	name := "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers/nodes/some-node"

	// The parent is the pool that really holds the node, which is what a read
	// through the wildcard comes back with, so node_pool_id is derived from the
	// answer rather than carried over from the request.
	got := flattenNode(k8s.Node(&k8spb.Node{
		Name:    name,
		Parent:  "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers",
		Zone:    "nl-ein-1",
		Version: "1.31.4",
		State:   k8spb.Node_STATE_ACTIVE,
	}))

	if got["node_pool_id"] != "workers" {
		t.Errorf("node_pool_id: got %v, want %q", got["node_pool_id"], "workers")
	}
	if got["state"] != k8spb.Node_STATE_ACTIVE.String() {
		t.Errorf("state: got %v, want %q", got["state"], k8spb.Node_STATE_ACTIVE.String())
	}
	// Empty means the node has no zone rather than that its zone is unknown,
	// and no machine means Compute has no record of the server, so neither is
	// filled in from anywhere else.
	if got["machine"] != "" {
		t.Errorf("machine: got %v, want empty", got["machine"])
	}
	if statuses, ok := got["node_status"].([]interface{}); !ok || len(statuses) != 0 {
		t.Errorf("node_status: got %v, want an empty list", got["node_status"])
	}
}

func TestFlattenNodeStatus(t *testing.T) {
	t.Parallel()

	// Absent is not a node that reported nothing. The status costs a read of
	// the cluster, so its absence means nobody asked, and an empty list is how
	// that survives into state.
	if got := flattenNodeStatus(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	// A node that is up and says nothing: ready with an empty message is the
	// ordinary shape, not a missing answer.
	got := flattenNodeStatus(&k8spb.Node_NodeStatus{Ready: true, KubeletVersion: "1.31.4"})
	want := []interface{}{
		map[string]interface{}{
			"ready":           true,
			"message":         "",
			"kubelet_version": "1.31.4",
			"conditions":      []interface{}{},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a ready node: got %v, want %v", got, want)
	}
}

func TestFlattenNodeConditions(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 9, 27, 10, 30, 0, 0, time.UTC)

	got := flattenNodeConditions([]*k8spb.Node_Condition{
		{
			Type:               "NodeReady",
			Status:             k8spb.Node_Condition_STATUS_FALSE,
			Reason:             "KubeletNotReady",
			Message:            "container runtime not ready",
			LastTransitionTime: timestamppb.New(at),
		},
		// A condition the cluster could not determine, which is a different
		// answer from the condition not holding, and one with no time on it.
		{Type: "UpToDate", Status: k8spb.Node_Condition_STATUS_UNKNOWN},
	})

	want := []interface{}{
		map[string]interface{}{
			"type":                 "NodeReady",
			"status":               "STATUS_FALSE",
			"reason":               "KubeletNotReady",
			"message":              "container runtime not ready",
			"last_transition_time": at.Format(time.RFC3339),
		},
		map[string]interface{}{
			"type":                 "UpToDate",
			"status":               "STATUS_UNKNOWN",
			"reason":               "",
			"message":              "",
			"last_transition_time": "",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
