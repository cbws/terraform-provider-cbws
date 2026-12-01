package cbws

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
)

// TestParseClusterName pins the ID format the importer, Read and the node pool
// resource all parse back apart.
func TestParseClusterName(t *testing.T) {
	t.Parallel()

	accepted := map[string]struct{ project, region, clusterID string }{
		"projects/my-project/regions/nl-ein/clusters/some-cluster": {"my-project", "nl-ein", "some-cluster"},
		"projects/tf-test-1234/regions/nl-ein/clusters/tf-test-c":  {"tf-test-1234", "nl-ein", "tf-test-c"},
	}
	for name, want := range accepted {
		t.Run(name, func(t *testing.T) {
			project, region, clusterID, ok := parseClusterName(name)
			if !ok {
				t.Fatalf("expected %q to parse", name)
			}
			if project != want.project || region != want.region || clusterID != want.clusterID {
				t.Errorf("got (%q, %q, %q), want (%q, %q, %q)",
					project, region, clusterID, want.project, want.region, want.clusterID)
			}
		})
	}

	rejected := map[string]string{
		"too few segments":        "projects/my-project/clusters/some-cluster",
		"too many segments":       "projects/my-project/regions/nl-ein/clusters/some-cluster/extra",
		"wrong first segment":     "project/my-project/regions/nl-ein/clusters/some-cluster",
		"wrong third segment":     "projects/my-project/region/nl-ein/clusters/some-cluster",
		"wrong fifth segment":     "projects/my-project/regions/nl-ein/cluster/some-cluster",
		"a bare cluster name":     "some-cluster",
		"empty":                   "",
		"a node pool name":        "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers",
		"trailing slash":          "projects/my-project/regions/nl-ein/clusters/",
		"empty region":            "projects/my-project/regions//clusters/some-cluster",
		"empty project":           "projects//regions/nl-ein/clusters/some-cluster",
		"leading slash":           "/projects/my-project/regions/nl-ein/clusters/some-cluster",
		"full resource name":      "//k8s.cbws.cloud/projects/my-project/regions/nl-ein/clusters/some-cluster",
		"a vpc name":              "projects/my-project/vpcs/default",
		"segments in wrong order": "clusters/some-cluster/projects/my-project/regions/nl-ein",
	}
	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, _, ok := parseClusterName(id); ok {
				t.Errorf("expected %q to be rejected", id)
			}
		})
	}
}

// TestParseNodePoolName covers the same ground for a pool, including the
// camelCase collection identifier the API uses and a practitioner pastes.
func TestParseNodePoolName(t *testing.T) {
	t.Parallel()

	name := "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers"

	clusterName, nodePoolID, ok := parseNodePoolName(name)
	if !ok {
		t.Fatalf("expected %q to parse", name)
	}
	if want := "projects/my-project/regions/nl-ein/clusters/some-cluster"; clusterName != want {
		t.Errorf("cluster: got %q, want %q", clusterName, want)
	}
	if nodePoolID != "workers" {
		t.Errorf("node pool: got %q, want %q", nodePoolID, "workers")
	}

	rejected := map[string]string{
		"a cluster name":          "projects/my-project/regions/nl-ein/clusters/some-cluster",
		"snake_case collection":   "projects/my-project/regions/nl-ein/clusters/some-cluster/node_pools/workers",
		"lowercase collection":    "projects/my-project/regions/nl-ein/clusters/some-cluster/nodepools/workers",
		"trailing slash":          "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/",
		"a malformed cluster":     "projects/my-project/region/nl-ein/clusters/some-cluster/nodePools/workers",
		"empty cluster id":        "projects/my-project/regions/nl-ein/clusters//nodePools/workers",
		"too many segments":       "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers/extra",
		"empty":                   "",
		"a bare node pool name":   "workers",
		"segments in wrong order": "nodePools/workers/projects/my-project/regions/nl-ein/clusters/some-cluster",
	}
	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, ok := parseNodePoolName(id); ok {
				t.Errorf("expected %q to be rejected", id)
			}
		})
	}
}

// TestK8sImportStateIDValidation covers the shape check in both importers,
// which runs before any API call and so needs no credentials.
func TestK8sImportStateIDValidation(t *testing.T) {
	t.Parallel()

	t.Run("cluster", func(t *testing.T) {
		rejected := []string{
			"",
			"some-cluster",
			"projects/my-project/clusters/some-cluster",
			"projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers",
		}

		for _, id := range rejected {
			t.Run(id, func(t *testing.T) {
				d := schema.TestResourceDataRaw(t, resourceK8sCluster().Schema, map[string]interface{}{})
				d.SetId(id)

				// meta is nil on purpose: a valid shape would go on to call Read
				// and dereference it, so reaching a panic would itself be the
				// failure.
				_, err := resourceK8sClusterImportState(context.Background(), d, nil)
				if err == nil {
					t.Fatalf("expected %q to be rejected", id)
				}
				if !strings.Contains(err.Error(), "projects/{project}/regions/{region}/clusters/{cluster_id}") {
					t.Errorf("error should state the expected format, got: %v", err)
				}
			})
		}
	})

	t.Run("node pool", func(t *testing.T) {
		rejected := []string{
			"",
			"workers",
			"projects/my-project/regions/nl-ein/clusters/some-cluster",
			"projects/my-project/regions/nl-ein/clusters/some-cluster/nodepools/workers",
		}

		for _, id := range rejected {
			t.Run(id, func(t *testing.T) {
				d := schema.TestResourceDataRaw(t, resourceK8sNodePool().Schema, map[string]interface{}{})
				d.SetId(id)

				_, err := resourceK8sNodePoolImportState(context.Background(), d, nil)
				if err == nil {
					t.Fatalf("expected %q to be rejected", id)
				}
				if !strings.Contains(err.Error(), "nodePools/{node_pool_id}") {
					t.Errorf("error should state the expected format, got: %v", err)
				}
			})
		}
	})
}

// TestExpandAutoscaling pins the difference between an absent block and a
// disabled one, which is what decides whether the create sends the setting at
// all.
func TestExpandAutoscaling(t *testing.T) {
	t.Parallel()

	t.Run("absent", func(t *testing.T) {
		if _, _, _, ok := expandAutoscaling([]interface{}{}); ok {
			t.Error("an absent block should report that there is nothing configured")
		}
		if _, _, _, ok := expandAutoscaling(nil); ok {
			t.Error("a nil value should report that there is nothing configured")
		}
	})

	t.Run("present and disabled", func(t *testing.T) {
		enabled, min, max, ok := expandAutoscaling([]interface{}{
			map[string]interface{}{"enabled": false, "min_node_count": 0, "max_node_count": 0},
		})
		if !ok {
			t.Fatal("a disabled block is still a configured block")
		}
		if enabled || min != 0 || max != 0 {
			t.Errorf("got (%v, %d, %d), want (false, 0, 0)", enabled, min, max)
		}
	})

	// Zero is a real minimum: it lets an idle pool cost nothing, so it must not
	// be dropped as if it were unset.
	t.Run("a minimum of zero survives", func(t *testing.T) {
		enabled, min, max, ok := expandAutoscaling([]interface{}{
			map[string]interface{}{"enabled": true, "min_node_count": 0, "max_node_count": 10},
		})
		if !ok || !enabled || min != 0 || max != 10 {
			t.Errorf("got (%v, %d, %d, %v), want (true, 0, 10, true)", enabled, min, max, ok)
		}
	})
}

func TestFlattenAutoscaling(t *testing.T) {
	t.Parallel()

	// Nothing reported is an empty list rather than a disabled block, so that
	// state says what the service said instead of inventing a setting.
	if got := flattenAutoscaling(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	got := flattenAutoscaling(&k8spb.NodePool_Autoscaling{
		Enabled:      true,
		MinNodeCount: 0,
		MaxNodeCount: 10,
	})
	want := []interface{}{
		map[string]interface{}{"enabled": true, "min_node_count": 0, "max_node_count": 10},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFlattenNodePoolStatus(t *testing.T) {
	t.Parallel()

	// Absent is not three zeros. The counts are published together or not at
	// all so that "nobody could count them" stays apart from a pool scaled down
	// to nothing, and an empty list is how that survives into state.
	if got := flattenNodePoolStatus(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	// A genuine zero does survive, in a pool that has been scaled to nothing.
	got := flattenNodePoolStatus(&k8spb.NodePool_NodeStatus{})
	want := []interface{}{
		map[string]interface{}{"total": 0, "ready": 0, "up_to_date": 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("an all-zero status: got %v, want %v", got, want)
	}

	// Mid-roll: one more node than asked for, and not all of them current yet.
	got = flattenNodePoolStatus(&k8spb.NodePool_NodeStatus{Total: 4, Ready: 3, UpToDate: 1})
	want = []interface{}{
		map[string]interface{}{"total": 4, "ready": 3, "up_to_date": 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestSuppressAutoscaledNodeCount is the guard against a pool that scaled with
// demand reading as drift on every plan.
func TestSuppressAutoscaledNodeCount(t *testing.T) {
	t.Parallel()

	withAutoscaling := func(block map[string]interface{}) *schema.ResourceData {
		raw := map[string]interface{}{"node_count": 3}
		if block != nil {
			raw["autoscaling"] = []interface{}{block}
		}

		return schema.TestResourceDataRaw(t, resourceK8sNodePool().Schema, raw)
	}

	t.Run("enabled", func(t *testing.T) {
		d := withAutoscaling(map[string]interface{}{"enabled": true, "min_node_count": 1, "max_node_count": 5})
		if !suppressAutoscaledNodeCount("node_count", "3", "7", d) {
			t.Error("a count set by demand should not read as a change")
		}
	})

	// With autoscaling off the count is the pool's size, so a difference is a
	// real change and has to reach the plan.
	t.Run("disabled", func(t *testing.T) {
		d := withAutoscaling(map[string]interface{}{"enabled": false})
		if suppressAutoscaledNodeCount("node_count", "3", "7", d) {
			t.Error("a configured count should still be a change")
		}
	})

	t.Run("no block at all", func(t *testing.T) {
		d := withAutoscaling(nil)
		if suppressAutoscaledNodeCount("node_count", "3", "7", d) {
			t.Error("a pool with no autoscaling should still see count changes")
		}
	})
}

// TestValidateMachineTypeName pins the node pool's machine type to a resource
// name. The zone is part of a machine type's identity, so a bare size is not a
// machine type the API can resolve.
func TestValidateMachineTypeName(t *testing.T) {
	t.Parallel()

	validate := validateMachineTypeName()

	for _, name := range []string{"zones/nl-ein-1/types/g4.16", "zones/nl-ein-2/types/c1.4"} {
		t.Run("accepted/"+name, func(t *testing.T) {
			if _, errs := validate(name, "machine_type"); len(errs) != 0 {
				t.Errorf("expected %q to be accepted, got %v", name, errs)
			}
		})
	}

	rejected := map[string]string{
		"a bare size":       "g4.16",
		"no zone":           "types/g4.16",
		"empty zone":        "zones//types/g4.16",
		"empty type":        "zones/nl-ein-1/types/",
		"machinesType":      "zones/nl-ein-1/machinesType/g4.16",
		"empty":             "",
		"a machine name":    "projects/my-project/machines/web-01",
		"too many segments": "zones/nl-ein-1/types/g4.16/extra",
	}
	for label, name := range rejected {
		t.Run("rejected/"+label, func(t *testing.T) {
			if _, errs := validate(name, "machine_type"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}

// TestValidateClusterName keeps a node pool from being pointed at anything that
// is not a cluster, since the pool's project and region come from that name.
func TestValidateClusterName(t *testing.T) {
	t.Parallel()

	validate := validateClusterName()

	if _, errs := validate("projects/my-project/regions/nl-ein/clusters/some-cluster", "cluster"); len(errs) != 0 {
		t.Errorf("expected a cluster resource name to be accepted, got %v", errs)
	}

	for label, name := range map[string]string{
		"a bare cluster name": "some-cluster",
		"a node pool name":    "projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers",
		"no region":           "projects/my-project/clusters/some-cluster",
		"empty":               "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, errs := validate(name, "cluster"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}
