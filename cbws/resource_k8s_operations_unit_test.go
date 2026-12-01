package cbws

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// fakeK8sService serves the Kubernetes API and google.longrunning.Operations on
// one connection, the way k8s.cbws.cloud does, so the resources are exercised
// through the real client and the shared wait helper rather than around them.
//
// A mutation is recorded at once and takes effect only when its operation
// finishes, so a read that runs before the operation is done sees the old
// resource. That is the stale state an apply must never write into its state.
type fakeK8sService struct {
	k8spb.UnimplementedKubernetesServiceServer
	longrunningpb.UnimplementedOperationsServer

	// pollsUntilDone is how many WaitOperation calls an operation needs before
	// it finishes. Zero answers the mutation with a finished operation, which
	// is what a project without automatic rollout gets.
	pollsUntilDone int
	// failWith, when set, is what every operation finishes with instead of its
	// response, leaving the resource as the mutation found it.
	failWith *status.Status

	mu         sync.Mutex
	clusters   map[string]*k8spb.Cluster
	nodePools  map[string]*k8spb.NodePool
	operations map[string]*fakeK8sOperation
	waits      int
	staleReads int
}

type fakeK8sOperation struct {
	op        *longrunningpb.Operation
	remaining int
	// finish applies the change and returns the operation's response.
	finish func() proto.Message
}

func newFakeK8sService(t *testing.T, pollsUntilDone int) (*fakeK8sService, *Config) {
	t.Helper()

	minPollInterval = 0
	t.Cleanup(func() { minPollInterval = 2 * time.Second })

	fake := &fakeK8sService{
		pollsUntilDone: pollsUntilDone,
		clusters:       map[string]*k8spb.Cluster{},
		nodePools:      map[string]*k8spb.NodePool{},
		operations:     map[string]*fakeK8sOperation{},
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	k8spb.RegisterKubernetesServiceServer(server, fake)
	longrunningpb.RegisterOperationsServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///k8s.cbws.cloud",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dialling the fake: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client, err := k8s.NewClient(context.Background(), option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}

	return fake, &Config{clientK8s: client}
}

// start records an operation for a mutation and answers with it, finished
// already when the fake is set to finish operations on return.
func (f *fakeK8sService) start(finish func() proto.Message) (*longrunningpb.Operation, error) {
	operation := &fakeK8sOperation{
		op:        &longrunningpb.Operation{Name: "operations/" + uuid.NewString()},
		remaining: f.pollsUntilDone,
		finish:    finish,
	}
	f.operations[operation.op.Name] = operation

	if operation.remaining == 0 {
		if err := f.complete(operation); err != nil {
			return nil, err
		}
	}

	return proto.Clone(operation.op).(*longrunningpb.Operation), nil
}

func (f *fakeK8sService) complete(operation *fakeK8sOperation) error {
	operation.op.Done = true

	if f.failWith != nil {
		operation.op.Result = &longrunningpb.Operation_Error{Error: f.failWith.Proto()}

		return nil
	}

	response, err := anypb.New(operation.finish())
	if err != nil {
		return status.Errorf(codes.Internal, "packing the response: %v", err)
	}
	operation.op.Result = &longrunningpb.Operation_Response{Response: response}

	return nil
}

// noteRead counts a read that runs while any operation is still open.
func (f *fakeK8sService) noteRead() {
	for _, operation := range f.operations {
		if !operation.op.Done {
			f.staleReads++
		}
	}
}

func (f *fakeK8sService) WaitOperation(_ context.Context, in *longrunningpb.WaitOperationRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.waits++

	operation, ok := f.operations[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "operation %s not found", in.GetName())
	}

	if !operation.op.Done {
		operation.remaining--
		if operation.remaining <= 0 {
			if err := f.complete(operation); err != nil {
				return nil, err
			}
		}
	}

	return proto.Clone(operation.op).(*longrunningpb.Operation), nil
}

func (f *fakeK8sService) GetCluster(_ context.Context, in *k8spb.GetClusterRequest) (*k8spb.Cluster, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.noteRead()

	cluster, ok := f.clusters[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "cluster %s not found", in.GetName())
	}

	return proto.Clone(cluster).(*k8spb.Cluster), nil
}

func (f *fakeK8sService) UpdateCluster(_ context.Context, in *k8spb.UpdateClusterRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetCluster().GetName()
	if _, ok := f.clusters[name]; !ok {
		return nil, status.Errorf(codes.NotFound, "cluster %s not found", name)
	}
	version := in.GetCluster().GetVersion()

	return f.start(func() proto.Message {
		f.clusters[name].Version = version

		return proto.Clone(f.clusters[name])
	})
}

func (f *fakeK8sService) CreateNodePool(_ context.Context, in *k8spb.CreateNodePoolRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetParent() + "/nodePools/" + in.GetNodePoolId()
	f.nodePools[name] = &k8spb.NodePool{
		Name:        name,
		Parent:      in.GetParent(),
		MachineType: in.GetNodePool().GetMachineType(),
		NodeCount:   in.GetNodePool().GetNodeCount(),
		State:       k8spb.NodePool_STATE_PROVISIONING,
	}

	return f.start(func() proto.Message {
		f.nodePools[name].State = k8spb.NodePool_STATE_ACTIVE

		return proto.Clone(f.nodePools[name])
	})
}

func (f *fakeK8sService) GetNodePool(_ context.Context, in *k8spb.GetNodePoolRequest) (*k8spb.NodePool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.noteRead()

	nodePool, ok := f.nodePools[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "node pool %s not found", in.GetName())
	}

	return proto.Clone(nodePool).(*k8spb.NodePool), nil
}

func (f *fakeK8sService) UpdateNodePool(_ context.Context, in *k8spb.UpdateNodePoolRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetNodePool().GetName()
	if _, ok := f.nodePools[name]; !ok {
		return nil, status.Errorf(codes.NotFound, "node pool %s not found", name)
	}
	nodeCount := in.GetNodePool().GetNodeCount()

	return f.start(func() proto.Message {
		f.nodePools[name].NodeCount = nodeCount

		return proto.Clone(f.nodePools[name])
	})
}

func (f *fakeK8sService) DeleteNodePool(_ context.Context, in *k8spb.DeleteNodePoolRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetName()
	if _, ok := f.nodePools[name]; !ok {
		return nil, status.Errorf(codes.NotFound, "node pool %s not found", name)
	}

	return f.start(func() proto.Message {
		delete(f.nodePools, name)

		return &emptypb.Empty{}
	})
}

// snapshot returns the fake's counters under its lock.
func (f *fakeK8sService) snapshot() (waits, staleReads int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.waits, f.staleReads
}

// applyK8s runs one plan and apply of r against state, the way Terraform
// drives a resource, and fails the test on any diagnostic.
func applyK8s(t *testing.T, r *schema.Resource, state *terraform.InstanceState, raw map[string]interface{}, config *Config) *terraform.InstanceState {
	t.Helper()

	next, err := applyK8sRaw(r, state, raw, config)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}

	return next
}

func applyK8sRaw(r *schema.Resource, state *terraform.InstanceState, raw map[string]interface{}, config *Config) (*terraform.InstanceState, error) {
	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(raw), config)
	if err != nil {
		return nil, err
	}

	next, diags := r.Apply(context.Background(), state, diff, config)
	if diags.HasError() {
		return next, diagsError(diags)
	}

	return next, nil
}

func destroyK8s(t *testing.T, r *schema.Resource, state *terraform.InstanceState, config *Config) {
	t.Helper()

	next, diags := r.Apply(context.Background(), state, &terraform.InstanceDiff{Destroy: true}, config)
	if diags.HasError() {
		t.Fatalf("destroy: %v", diagsError(diags))
	}
	if next != nil && next.ID != "" {
		t.Fatalf("expected the destroy to clear the state, got ID %q", next.ID)
	}
}

// diagsError flattens diagnostics into one error, summary and detail both, so
// a test can look for a service's message wherever the renderer put it.
func diagsError(diags diag.Diagnostics) error {
	messages := make([]string, 0, len(diags))
	for _, entry := range diags {
		messages = append(messages, entry.Summary+": "+entry.Detail)
	}

	return errors.New(strings.Join(messages, "; "))
}

const testK8sCluster = "projects/p/regions/nl-ein/clusters/c"

// Each operation either finishes on return or stays open while a rollout is
// merged, synced and reconciled. The resources have to behave the same either
// way: nothing is reported as applied, and nothing is read back, until the
// operation is done.
var k8sOperationCases = map[string]int{
	"finished on return":      0,
	"open while it rolls out": 3,
}

func TestK8sNodePoolWaitsForItsOperations(t *testing.T) {
	for label, polls := range k8sOperationCases {
		t.Run(label, func(t *testing.T) {
			fake, config := newFakeK8sService(t, polls)
			r := resourceK8sNodePool()

			raw := map[string]interface{}{
				"cluster":      testK8sCluster,
				"node_pool_id": "workers",
				"machine_type": "zones/nl-ein-1/types/g4.16",
				"node_count":   1,
			}

			state := applyK8s(t, r, nil, raw, config)
			if want := testK8sCluster + "/nodePools/workers"; state.ID != want {
				t.Fatalf("got ID %q, want %q", state.ID, want)
			}
			if got := state.Attributes["state"]; got != k8spb.NodePool_STATE_ACTIVE.String() {
				t.Errorf("create read back %s, want the pool as its operation left it", got)
			}

			raw["node_count"] = 3
			state = applyK8s(t, r, state, raw, config)
			if got := state.Attributes["node_count"]; got != "3" {
				t.Errorf("update read back node_count %s, want the count its operation applied", got)
			}

			destroyK8s(t, r, state, config)
			if len(fake.nodePools) != 0 {
				t.Errorf("destroy returned before its operation removed the pool")
			}

			waits, staleReads := fake.snapshot()
			if want := 3 * polls; waits != want {
				t.Errorf("got %d polls, want %d: one operation per create, update and delete", waits, want)
			}
			if staleReads != 0 {
				t.Errorf("%d reads ran while an operation was still open", staleReads)
			}
		})
	}
}

// TestK8sClusterRefusesToBeCreated checks that an apply creating a cluster
// fails before it calls anything, and names the import that is the way in.
func TestK8sClusterRefusesToBeCreated(t *testing.T) {
	fake, config := newFakeK8sService(t, 0)

	_, err := applyK8sRaw(resourceK8sCluster(), nil, map[string]interface{}{
		"cluster_id": "c",
		"project":    "p",
		"region":     "nl-ein",
	}, config)
	if err == nil || !strings.Contains(err.Error(), "terraform import") {
		t.Fatalf("got %v, want an error pointing at terraform import", err)
	}
	if len(fake.clusters) != 0 || len(fake.operations) != 0 {
		t.Error("the refused create still reached the API")
	}
}

func TestK8sClusterWaitsForItsOperations(t *testing.T) {
	for label, polls := range k8sOperationCases {
		t.Run(label, func(t *testing.T) {
			fake, config := newFakeK8sService(t, polls)
			r := resourceK8sCluster()

			// Clusters are made outside the API, so the test starts from one
			// that exists and has been imported.
			fake.clusters[testK8sCluster] = &k8spb.Cluster{
				Name:    testK8sCluster,
				Parent:  "projects/p/regions/nl-ein",
				Version: "1.33",
				State:   k8spb.Cluster_STATE_ACTIVE,
			}
			state, diags := r.RefreshWithoutUpgrade(context.Background(),
				&terraform.InstanceState{ID: testK8sCluster, Attributes: map[string]string{"id": testK8sCluster}}, config)
			if diags.HasError() {
				t.Fatalf("import: %v", diagsError(diags))
			}

			raw := map[string]interface{}{
				"cluster_id": "c",
				"project":    "p",
				"region":     "nl-ein",
				"version":    "1.34",
			}
			state = applyK8s(t, r, state, raw, config)
			if got := state.Attributes["version"]; got != "1.34" {
				t.Errorf("update read back version %s, want the version its operation applied", got)
			}

			destroyK8s(t, r, state, config)
			if _, ok := fake.clusters[testK8sCluster]; !ok {
				t.Errorf("destroy deleted the cluster, want it left running and only forgotten")
			}

			waits, staleReads := fake.snapshot()
			if want := polls; waits != want {
				t.Errorf("got %d polls, want %d: one operation for the update and none for the destroy", waits, want)
			}
			if staleReads != 0 {
				t.Errorf("%d reads ran while an operation was still open", staleReads)
			}
		})
	}
}

// An operation that finishes with an error is the service's verdict on the
// change, so it has to reach the practitioner. The pool is recorded before the
// wait, so its ID survives the failure and the next refresh can adopt or clear
// it.
func TestK8sNodePoolReportsAFailedOperation(t *testing.T) {
	for label, polls := range k8sOperationCases {
		t.Run(label, func(t *testing.T) {
			fake, config := newFakeK8sService(t, polls)
			fake.failWith = status.New(codes.ResourceExhausted, "the project has no quota left for g4.16")

			state, err := applyK8sRaw(resourceK8sNodePool(), nil, map[string]interface{}{
				"cluster":      testK8sCluster,
				"node_pool_id": "workers",
				"machine_type": "zones/nl-ein-1/types/g4.16",
				"node_count":   1,
			}, config)
			if err == nil {
				t.Fatal("expected the operation's error to fail the apply")
			}
			if !strings.Contains(err.Error(), "no quota left") {
				t.Errorf("the operation's own message is missing from %q", err)
			}
			if state == nil || state.ID != testK8sCluster+"/nodePools/workers" {
				t.Errorf("expected the pool to stay in state after a failed operation, got %+v", state)
			}
		})
	}
}

// The resource's own timeout is the budget for the wait. An operation still
// open when it runs out fails the apply and is not read back.
func TestK8sNodePoolHonoursItsTimeout(t *testing.T) {
	fake, config := newFakeK8sService(t, 1<<30)

	_, err := applyK8sRaw(resourceK8sNodePool(), nil, map[string]interface{}{
		"cluster":      testK8sCluster,
		"node_pool_id": "workers",
		"machine_type": "zones/nl-ein-1/types/g4.16",
		"node_count":   1,
		"timeouts":     map[string]interface{}{"create": "50ms"},
	}, config)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected the create timeout to end the wait, got %v", err)
	}

	if _, staleReads := fake.snapshot(); staleReads != 0 {
		t.Errorf("%d reads ran while the operation was still open", staleReads)
	}
}

// The service refuses to move a pool to another zone, so a machine type in
// another zone has to plan as a replacement, while one in the same zone stays
// an in-place update.
func TestK8sNodePoolZoneChangeReplaces(t *testing.T) {
	_, config := newFakeK8sService(t, 0)
	r := resourceK8sNodePool()

	raw := map[string]interface{}{
		"cluster":      testK8sCluster,
		"node_pool_id": "workers",
		"machine_type": "zones/nl-ein-1/types/g4.16",
		"node_count":   1,
	}
	state := applyK8s(t, r, nil, raw, config)

	cases := map[string]struct {
		machineType string
		replace     bool
	}{
		"same zone":  {"zones/nl-ein-1/types/g4.4", false},
		"other zone": {"zones/nl-ein-2/types/g4.16", true},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			planned := map[string]interface{}{}
			for k, v := range raw {
				planned[k] = v
			}
			planned["machine_type"] = c.machineType

			diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(planned), config)
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			if diff == nil || diff.Attributes["machine_type"] == nil {
				t.Fatal("expected the plan to change machine_type")
			}
			if got := diff.RequiresNew(); got != c.replace {
				t.Errorf("got replacement %v, want %v", got, c.replace)
			}
		})
	}
}
