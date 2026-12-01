package k8s

import (
	"context"
	"reflect"
	"testing"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	pb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// fakeKubernetes records the request it was handed. The Client holds its stub
// as an interface, so this is the seam that makes request assembly testable
// without a server: what these tests are about is the names and the update mask
// the provider sends, which is exactly what a live test would find hardest to
// observe.
type fakeKubernetes struct {
	// Left nil, so a method this fake does not record panics rather than
	// passing silently.
	pb.KubernetesServiceClient

	getCluster    *pb.GetClusterRequest
	listClusters  *pb.ListClustersRequest
	updateCluster *pb.UpdateClusterRequest

	createNodePool *pb.CreateNodePoolRequest
	getNodePool    *pb.GetNodePoolRequest
	listNodePools  *pb.ListNodePoolsRequest
	updateNodePool *pb.UpdateNodePoolRequest
	deleteNodePool *pb.DeleteNodePoolRequest

	getNode   *pb.GetNodeRequest
	listNodes *pb.ListNodesRequest
}

func (f *fakeKubernetes) GetCluster(_ context.Context, in *pb.GetClusterRequest, _ ...grpc.CallOption) (*pb.Cluster, error) {
	f.getCluster = in

	return &pb.Cluster{Name: in.GetName()}, nil
}

func (f *fakeKubernetes) ListClusters(_ context.Context, in *pb.ListClustersRequest, _ ...grpc.CallOption) (*pb.ListClustersResponse, error) {
	f.listClusters = in

	return &pb.ListClustersResponse{}, nil
}

func (f *fakeKubernetes) UpdateCluster(_ context.Context, in *pb.UpdateClusterRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.updateCluster = in

	return &longrunningpb.Operation{}, nil
}

func (f *fakeKubernetes) CreateNodePool(_ context.Context, in *pb.CreateNodePoolRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.createNodePool = in

	return &longrunningpb.Operation{}, nil
}

func (f *fakeKubernetes) GetNodePool(_ context.Context, in *pb.GetNodePoolRequest, _ ...grpc.CallOption) (*pb.NodePool, error) {
	f.getNodePool = in

	return &pb.NodePool{Name: in.GetName()}, nil
}

func (f *fakeKubernetes) ListNodePools(_ context.Context, in *pb.ListNodePoolsRequest, _ ...grpc.CallOption) (*pb.ListNodePoolsResponse, error) {
	f.listNodePools = in

	return &pb.ListNodePoolsResponse{}, nil
}

func (f *fakeKubernetes) UpdateNodePool(_ context.Context, in *pb.UpdateNodePoolRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.updateNodePool = in

	return &longrunningpb.Operation{}, nil
}

func (f *fakeKubernetes) DeleteNodePool(_ context.Context, in *pb.DeleteNodePoolRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.deleteNodePool = in

	return &longrunningpb.Operation{}, nil
}

func (f *fakeKubernetes) GetNode(_ context.Context, in *pb.GetNodeRequest, _ ...grpc.CallOption) (*pb.Node, error) {
	f.getNode = in

	return &pb.Node{Name: in.GetName()}, nil
}

func (f *fakeKubernetes) ListNodes(_ context.Context, in *pb.ListNodesRequest, _ ...grpc.CallOption) (*pb.ListNodesResponse, error) {
	f.listNodes = in

	return &pb.ListNodesResponse{}, nil
}

func testClient() (*Client, *fakeKubernetes) {
	fake := &fakeKubernetes{}

	return &Client{client: fake}, fake
}

func TestResourceNamesAreBuiltFromTheirParts(t *testing.T) {
	t.Parallel()

	cluster := ClusterResourceName("my-project", "nl-ein", "some-cluster")
	if want := "projects/my-project/regions/nl-ein/clusters/some-cluster"; cluster != want {
		t.Errorf("got %q, want %q", cluster, want)
	}

	// The collection identifier is camelCase, which is how the API spells it
	// and therefore how it has to appear in a terraform import.
	if got, want := NodePoolResourceName(cluster, "workers"), cluster+"/nodePools/workers"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	pool := NodePoolResourceName(cluster, "workers")
	if got, want := NodeResourceName(pool, "some-node"), pool+"/nodes/some-node"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	// The wildcard is a pool name like any other as far as assembly goes, which
	// is what lets a caller read a node it found without knowing its pool.
	wildcard := NodePoolResourceName(cluster, NodePoolsWildcard)
	if got, want := NodeResourceName(wildcard, "some-node"),
		cluster+"/nodePools/-/nodes/some-node"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestUpdateClusterMasksOnlyWhatItSends(t *testing.T) {
	t.Parallel()

	name := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	for label, tc := range map[string]struct {
		opts []UpdateClusterOption
		want []string
	}{
		"version alone": {
			opts: []UpdateClusterOption{WithUpdateClusterVersion("1.31.4")},
			want: []string{"version"},
		},
		// The etag is a precondition on the write rather than a field being
		// written, so naming it in the mask would ask the service to set it.
		"an etag beside a field names no extra path": {
			opts: []UpdateClusterOption{
				WithUpdateClusterVersion("1.31.4"),
				WithUpdateClusterEtag("abc123"),
			},
			want: []string{"version"},
		},
	} {
		t.Run(label, func(t *testing.T) {
			client, fake := testClient()

			if _, err := client.UpdateCluster(context.Background(), name, tc.opts...); err != nil {
				t.Fatalf("UpdateCluster: %v", err)
			}

			if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("mask: got %v, want %v", got, tc.want)
			}
			if got := fake.updateCluster.GetCluster().GetName(); got != name {
				t.Errorf("name: got %q, want %q", got, name)
			}
		})
	}
}

// TestUpdateClusterNamesEachAutoscalerSetting pins the two halves of an
// autoscaler update apart: the mask decides which settings are written, the
// message carries the values, and the service drops a value whose setting the
// mask does not name.
func TestUpdateClusterNamesEachAutoscalerSetting(t *testing.T) {
	t.Parallel()

	name := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	t.Run("one path per setting, never the message", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterAutoscaler(&pb.Cluster_ControlPlane_ClusterAutoscaler{
				ScaleDownUnneededTime: durationpb.New(20 * time.Minute),
			}, SettingScaleDownUnneededTime, SettingExpander),
		); err != nil {
			t.Fatalf("UpdateCluster: %v", err)
		}

		want := []string{
			"control_plane.cluster_autoscaler.scale_down_unneeded_time",
			"control_plane.cluster_autoscaler.expander",
		}
		if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, want) {
			t.Errorf("mask: got %v, want %v", got, want)
		}

		// The second setting is named with nothing behind it, which is how the
		// platform's default is asked for back rather than a value written.
		autoscaler := fake.updateCluster.GetCluster().GetControlPlane().GetClusterAutoscaler()
		if got := autoscaler.GetScaleDownUnneededTime().AsDuration(); got != 20*time.Minute {
			t.Errorf("scale_down_unneeded_time: got %v, want 20m", got)
		}
		if autoscaler.GetExpander() != pb.Cluster_ControlPlane_ClusterAutoscaler_EXPANDER_UNSPECIFIED {
			t.Errorf("expander: got %v, want it left unset", autoscaler.GetExpander())
		}
	})

	t.Run("settings beside the version", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterVersion("1.31.4"),
			WithUpdateClusterAutoscaler(&pb.Cluster_ControlPlane_ClusterAutoscaler{},
				SettingSkipNodesWithLocalStorage),
			WithUpdateClusterEtag("abc123"),
		); err != nil {
			t.Fatalf("UpdateCluster: %v", err)
		}

		want := []string{
			"version",
			"control_plane.cluster_autoscaler.skip_nodes_with_local_storage",
		}
		if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, want) {
			t.Errorf("mask: got %v, want %v", got, want)
		}
		if got, want := fake.updateCluster.GetCluster().GetEtag(), "abc123"; got != want {
			t.Errorf("etag: got %q, want %q", got, want)
		}
	})

	// Settings with nothing named is the same empty mask an option-less call
	// makes, and it is refused for the same reason.
	t.Run("settings naming nothing", func(t *testing.T) {
		client, fake := testClient()

		_, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterAutoscaler(&pb.Cluster_ControlPlane_ClusterAutoscaler{}))
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("got %v, want InvalidArgument", err)
		}
		if fake.updateCluster != nil {
			t.Error("the request was sent anyway")
		}
	})
}

func TestUpdateRefusesAnEmptyMask(t *testing.T) {
	t.Parallel()

	name := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	t.Run("no options at all", func(t *testing.T) {
		client, fake := testClient()

		_, err := client.UpdateCluster(context.Background(), name)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("got %v, want InvalidArgument", err)
		}
		if fake.updateCluster != nil {
			t.Error("the request was sent anyway")
		}
	})

	// An etag on its own is a precondition with nothing to write, which is the
	// same empty mask: the service would read it as "every mutable field".
	t.Run("an etag on its own", func(t *testing.T) {
		client, fake := testClient()

		_, err := client.UpdateCluster(context.Background(), name, WithUpdateClusterEtag("abc123"))
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("got %v, want InvalidArgument", err)
		}
		if fake.updateCluster != nil {
			t.Error("the request was sent anyway")
		}
	})

	t.Run("a node pool with no options", func(t *testing.T) {
		client, fake := testClient()

		_, err := client.UpdateNodePool(context.Background(), NodePoolResourceName(name, "workers"))
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("got %v, want InvalidArgument", err)
		}
		if fake.updateNodePool != nil {
			t.Error("the request was sent anyway")
		}
	})
}

func TestCreateNodePoolCarriesTheMachineTypeAndAutoscaling(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	cluster := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	// A minimum of zero is a real value rather than an unset one: it lets an
	// idle pool cost nothing.
	if _, err := client.CreateNodePool(context.Background(), cluster, "workers", "zones/nl-ein-1/types/g4.16",
		WithCreateNodePoolAutoscaling(true, 0, 10),
		WithCreateNodePoolVersion("1.30.11"),
	); err != nil {
		t.Fatalf("CreateNodePool: %v", err)
	}

	if got := fake.createNodePool.GetParent(); got != cluster {
		t.Errorf("parent: got %q, want %q", got, cluster)
	}
	if got, want := fake.createNodePool.GetNodePoolId(), "workers"; got != want {
		t.Errorf("node pool id: got %q, want %q", got, want)
	}
	if got, want := fake.createNodePool.GetNodePool().GetMachineType(), "zones/nl-ein-1/types/g4.16"; got != want {
		t.Errorf("machine type: got %q, want %q", got, want)
	}

	if got, want := fake.createNodePool.GetNodePool().GetVersion(), "1.30.11"; got != want {
		t.Errorf("version: got %q, want %q", got, want)
	}

	autoscaling := fake.createNodePool.GetNodePool().GetAutoscaling()
	if !autoscaling.GetEnabled() || autoscaling.GetMinNodeCount() != 0 || autoscaling.GetMaxNodeCount() != 10 {
		t.Errorf("autoscaling: got %v, want enabled from 0 to 10", autoscaling)
	}
}

func TestUpdateNodePoolMasksOnlyWhatItSends(t *testing.T) {
	t.Parallel()

	name := NodePoolResourceName(ClusterResourceName("my-project", "nl-ein", "some-cluster"), "workers")

	for label, tc := range map[string]struct {
		opts []UpdateNodePoolOption
		want []string
	}{
		"machine type alone": {
			opts: []UpdateNodePoolOption{WithUpdateNodePoolMachineType("zones/nl-ein-1/types/g4.32")},
			want: []string{"machine_type"},
		},
		"node count alone": {
			opts: []UpdateNodePoolOption{WithUpdateNodePoolNodeCount(3)},
			want: []string{"node_count"},
		},
		// Disabling autoscaling is a value rather than an omission, so it still
		// names the path.
		"autoscaling turned off": {
			opts: []UpdateNodePoolOption{WithUpdateNodePoolAutoscaling(false, 0, 0)},
			want: []string{"autoscaling"},
		},
		"version alone": {
			opts: []UpdateNodePoolOption{WithUpdateNodePoolVersion("1.30.11")},
			want: []string{"version"},
		},
		"everything at once": {
			opts: []UpdateNodePoolOption{
				WithUpdateNodePoolMachineType("zones/nl-ein-1/types/g4.32"),
				WithUpdateNodePoolNodeCount(3),
				WithUpdateNodePoolAutoscaling(true, 1, 5),
				WithUpdateNodePoolVersion("1.30.11"),
			},
			want: []string{"machine_type", "node_count", "autoscaling", "version"},
		},
	} {
		t.Run(label, func(t *testing.T) {
			client, fake := testClient()

			if _, err := client.UpdateNodePool(context.Background(), name, tc.opts...); err != nil {
				t.Fatalf("UpdateNodePool: %v", err)
			}

			if got := fake.updateNodePool.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("mask: got %v, want %v", got, tc.want)
			}
			if got := fake.updateNodePool.GetNodePool().GetName(); got != name {
				t.Errorf("name: got %q, want %q", got, name)
			}
		})
	}
}

func TestPaginateClustersScopesToTheParent(t *testing.T) {
	t.Parallel()

	t.Run("one region", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.PaginateClusters("my-project", "nl-ein")(context.Background(), nil, nil, nil, nil); err != nil {
			t.Fatalf("PaginateClusters: %v", err)
		}

		if got, want := fake.listClusters.GetParent(), "projects/my-project/regions/nl-ein"; got != want {
			t.Errorf("parent: got %q, want %q", got, want)
		}
	})

	// A region of "-" is how the API is asked for every region at once, so the
	// wildcard belongs in the parent rather than in a second call per region.
	t.Run("every region", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.PaginateClusters("my-project", RegionsWildcard)(context.Background(), nil, nil, nil, nil); err != nil {
			t.Fatalf("PaginateClusters: %v", err)
		}

		if got, want := fake.listClusters.GetParent(), "projects/my-project/regions/-"; got != want {
			t.Errorf("parent: got %q, want %q", got, want)
		}
	})
}

func TestGetAndDeleteBuildTheResourceName(t *testing.T) {
	// The cluster is only read: clusters are created and deleted outside the
	// API, which serves neither.
	t.Parallel()

	client, fake := testClient()
	cluster := ClusterResourceName("my-project", "nl-ein", "some-cluster")
	nodePool := NodePoolResourceName(cluster, "workers")

	if _, err := client.GetCluster(context.Background(), cluster); err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if _, err := client.GetNodePool(context.Background(), nodePool); err != nil {
		t.Fatalf("GetNodePool: %v", err)
	}
	if _, err := client.DeleteNodePool(context.Background(), nodePool); err != nil {
		t.Fatalf("DeleteNodePool: %v", err)
	}

	if got := fake.getCluster.GetName(); got != cluster {
		t.Errorf("GetCluster: got %q, want %q", got, cluster)
	}
	if got := fake.getNodePool.GetName(); got != nodePool {
		t.Errorf("GetNodePool: got %q, want %q", got, nodePool)
	}
	if got := fake.deleteNodePool.GetName(); got != nodePool {
		t.Errorf("DeleteNodePool: got %q, want %q", got, nodePool)
	}
}

// TestUpdateClusterNamesEachAccessSetting holds the access settings to the same
// bargain the autoscaler's are held to: the mask decides what is written and
// the message only carries values, so a setting named with nothing behind it is
// a request for its default rather than a no-op.
func TestUpdateClusterNamesEachAccessSetting(t *testing.T) {
	t.Parallel()

	name := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	t.Run("one path per setting, never the message", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterAccess(proto.Bool(true), nil, nil,
				SettingAuthentication, SettingRoleBindings),
		); err != nil {
			t.Fatalf("UpdateCluster: %v", err)
		}

		want := []string{"access.authentication", "access.role_bindings"}
		if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, want) {
			t.Errorf("mask: got %v, want %v", got, want)
		}
		// role_bindings was named with no value, which asks for its default
		// back. The absence has to survive as an absence, because false and
		// unset mean different things to a setting whose default is true.
		if got := fake.updateCluster.GetCluster().GetAccess().RoleBindings; got != nil {
			t.Errorf("role_bindings: got %v, want nil", *got)
		}
		if got := fake.updateCluster.GetCluster().GetAccess().GetAuthentication(); !got {
			t.Error("authentication: got false, want true")
		}
	})

	// A value carried without its path is the shape a caller falls into by
	// reading a cluster and writing the message back. The service drops it, and
	// the point of the option taking names separately is that the provider
	// never relies on that.
	t.Run("a value the mask does not name is still only a value", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterAccess(proto.Bool(true), proto.Bool(false), nil,
				SettingAuthentication),
		); err != nil {
			t.Fatalf("UpdateCluster: %v", err)
		}

		want := []string{"access.authentication"}
		if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, want) {
			t.Errorf("mask: got %v, want %v", got, want)
		}
	})

	t.Run("naming nothing leaves the mask empty and is refused", func(t *testing.T) {
		client, _ := testClient()

		_, err := client.UpdateCluster(context.Background(), name,
			WithUpdateClusterAccess(proto.Bool(true), nil, nil))
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("got %v, want InvalidArgument", err)
		}
	})
}

// TestUpdateClusterLoggingReplacesTheSet pins the one thing about this field
// that a caller can get wrong: it is a set that is replaced whole, so an empty
// list is a request to collect nothing rather than a request to change nothing.
func TestUpdateClusterLoggingReplacesTheSet(t *testing.T) {
	t.Parallel()

	name := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	for label, tc := range map[string]struct {
		components []pb.Cluster_ControlPlaneLogging_Component
	}{
		"two components": {
			components: []pb.Cluster_ControlPlaneLogging_Component{
				pb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_APISERVER,
				pb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_SCHEDULER,
			},
		},
		"none at all": {components: nil},
	} {
		t.Run(label, func(t *testing.T) {
			client, fake := testClient()

			if _, err := client.UpdateCluster(context.Background(), name,
				WithUpdateClusterLogging(tc.components...)); err != nil {
				t.Fatalf("UpdateCluster: %v", err)
			}

			want := []string{"control_plane_logging.components"}
			if got := fake.updateCluster.GetUpdateMask().GetPaths(); !reflect.DeepEqual(got, want) {
				t.Errorf("mask: got %v, want %v", got, want)
			}
			got := fake.updateCluster.GetCluster().GetControlPlaneLogging().GetComponents()
			if !reflect.DeepEqual(got, tc.components) {
				t.Errorf("components: got %v, want %v", got, tc.components)
			}
		})
	}
}

func TestPaginateNodesScopesToThePool(t *testing.T) {
	t.Parallel()

	cluster := ClusterResourceName("my-project", "nl-ein", "some-cluster")

	t.Run("one pool", func(t *testing.T) {
		client, fake := testClient()

		pool := NodePoolResourceName(cluster, "workers")
		if _, err := client.PaginateNodes(pool)(context.Background(), nil, nil, nil, nil); err != nil {
			t.Fatalf("PaginateNodes: %v", err)
		}

		if got := fake.listNodes.GetParent(); got != pool {
			t.Errorf("parent: got %q, want %q", got, pool)
		}
	})

	// The wildcard is how the API is asked which node in a cluster is unready
	// without working out which pool holds it first, so it belongs in the
	// parent rather than in a call per pool.
	t.Run("every pool", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.PaginateNodes(NodePoolResourceName(cluster, NodePoolsWildcard))(
			context.Background(), nil, nil, nil, nil); err != nil {
			t.Fatalf("PaginateNodes: %v", err)
		}

		if got, want := fake.listNodes.GetParent(), cluster+"/nodePools/-"; got != want {
			t.Errorf("parent: got %q, want %q", got, want)
		}
	})

	// Sending no read mask is what asks for node_status, which is most of the
	// reason to read a node at all. A mask naming anything else would silently
	// drop it.
	t.Run("no read mask, so the status comes back", func(t *testing.T) {
		client, fake := testClient()

		if _, err := client.PaginateNodes(NodePoolResourceName(cluster, "workers"))(
			context.Background(), nil, nil, nil, nil); err != nil {
			t.Fatalf("PaginateNodes: %v", err)
		}

		if got := fake.listNodes.GetReadMask(); got != nil {
			t.Errorf("read mask: got %v, want nil", got)
		}
	})
}

func TestGetNodeBuildsTheResourceName(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	cluster := ClusterResourceName("my-project", "nl-ein", "some-cluster")
	node := NodeResourceName(NodePoolResourceName(cluster, NodePoolsWildcard), "some-node")

	if _, err := client.GetNode(context.Background(), node); err != nil {
		t.Fatalf("GetNode: %v", err)
	}

	if got := fake.getNode.GetName(); got != node {
		t.Errorf("name: got %q, want %q", got, node)
	}
	if got := fake.getNode.GetReadMask(); got != nil {
		t.Errorf("read mask: got %v, want nil", got)
	}
}
