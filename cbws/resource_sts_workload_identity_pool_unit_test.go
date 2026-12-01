package cbws

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	stspb "go.cbws.cloud/api/sts/v1alpha1"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// fakeStsService serves the workload identity pool API the way sts.cbws.cloud
// does: Delete and Undelete toggle a resource's state rather than removing or
// restoring a row, and Create refuses a name already in use, deleted or not,
// with ALREADY_EXISTS.
type fakeStsService struct {
	stspb.UnimplementedWorkloadIdentityPoolServiceServer

	mu        sync.Mutex
	pools     map[string]*stspb.WorkloadIdentityPool
	providers map[string]*stspb.WorkloadIdentityProvider
}

func newFakeStsService(t *testing.T) (*fakeStsService, *Config) {
	t.Helper()

	fake := &fakeStsService{
		pools:     map[string]*stspb.WorkloadIdentityPool{},
		providers: map[string]*stspb.WorkloadIdentityProvider{},
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	stspb.RegisterWorkloadIdentityPoolServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///sts.cbws.cloud",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dialling the fake: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client, err := sts.NewClient(context.Background(), option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}

	return fake, &Config{clientSts: client, Project: "p"}
}

func (f *fakeStsService) CreateWorkloadIdentityPool(_ context.Context, in *stspb.CreateWorkloadIdentityPoolRequest) (*stspb.WorkloadIdentityPool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetParent() + "/workloadIdentityPools/" + in.GetWorkloadIdentityPoolId()
	if _, ok := f.pools[name]; ok {
		return nil, status.Errorf(codes.AlreadyExists, "%s already exists", name)
	}

	p := &stspb.WorkloadIdentityPool{
		Name:        name,
		DisplayName: in.GetWorkloadIdentityPool().GetDisplayName(),
		State:       stspb.WorkloadIdentityPool_STATE_ACTIVE,
		CreateTime:  timestamppb.Now(),
		UpdateTime:  timestamppb.Now(),
	}
	f.pools[name] = p

	return proto.Clone(p).(*stspb.WorkloadIdentityPool), nil
}

func (f *fakeStsService) GetWorkloadIdentityPool(_ context.Context, in *stspb.GetWorkloadIdentityPoolRequest) (*stspb.WorkloadIdentityPool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.pools[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}

	return proto.Clone(p).(*stspb.WorkloadIdentityPool), nil
}

func (f *fakeStsService) UpdateWorkloadIdentityPool(_ context.Context, in *stspb.UpdateWorkloadIdentityPoolRequest) (*stspb.WorkloadIdentityPool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.pools[in.GetWorkloadIdentityPool().GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetWorkloadIdentityPool().GetName())
	}
	for _, path := range in.GetUpdateMask().GetPaths() {
		switch path {
		case "display_name":
			p.DisplayName = in.GetWorkloadIdentityPool().GetDisplayName()
		default:
			return nil, status.Errorf(codes.InvalidArgument, "%s cannot be updated", path)
		}
	}
	p.UpdateTime = timestamppb.Now()

	return proto.Clone(p).(*stspb.WorkloadIdentityPool), nil
}

func (f *fakeStsService) DeleteWorkloadIdentityPool(_ context.Context, in *stspb.DeleteWorkloadIdentityPoolRequest) (*stspb.WorkloadIdentityPool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.pools[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	p.State = stspb.WorkloadIdentityPool_STATE_DELETED
	p.DeleteTime = timestamppb.Now()

	return proto.Clone(p).(*stspb.WorkloadIdentityPool), nil
}

func (f *fakeStsService) UndeleteWorkloadIdentityPool(_ context.Context, in *stspb.UndeleteWorkloadIdentityPoolRequest) (*stspb.WorkloadIdentityPool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.pools[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	p.State = stspb.WorkloadIdentityPool_STATE_ACTIVE
	p.DeleteTime = nil

	return proto.Clone(p).(*stspb.WorkloadIdentityPool), nil
}

const testWorkloadIdentityPool = "projects/p/workloadIdentityPools/ci"

func TestWorkloadIdentityPoolLifecycle(t *testing.T) {
	fake, config := newFakeStsService(t)
	r := resourceStsWorkloadIdentityPool()

	raw := map[string]interface{}{
		"pool_id":      "ci",
		"display_name": "CI pipelines",
	}

	state := applyK8s(t, r, nil, raw, config)
	if state.ID != testWorkloadIdentityPool {
		t.Fatalf("got ID %q, want %q", state.ID, testWorkloadIdentityPool)
	}
	if got := state.Attributes["state"]; got != "STATE_ACTIVE" {
		t.Errorf("state after create = %q, want STATE_ACTIVE", got)
	}

	raw["display_name"] = "Pipelines"
	state = applyK8s(t, r, state, raw, config)
	if got := state.Attributes["display_name"]; got != "Pipelines" {
		t.Errorf("update read back display_name %q", got)
	}

	destroyK8s(t, r, state, config)
	if fake.pools[testWorkloadIdentityPool].State != stspb.WorkloadIdentityPool_STATE_DELETED {
		t.Error("destroy did not leave the pool in STATE_DELETED")
	}
}

func TestWorkloadIdentityPoolReadTreatsNotFoundAsGone(t *testing.T) {
	_, config := newFakeStsService(t)

	d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPool().Schema, map[string]interface{}{})
	d.SetId(testWorkloadIdentityPool)

	if err := resourceStsWorkloadIdentityPoolRead(context.Background(), d, config); err != nil {
		t.Fatalf("read of a missing pool: %v", err)
	}
	if d.Id() != "" {
		t.Errorf("read kept ID %q for a pool that is gone", d.Id())
	}
}

func TestWorkloadIdentityPoolReadTreatsDeletedAsGone(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_DELETED,
	}

	d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPool().Schema, map[string]interface{}{})
	d.SetId(testWorkloadIdentityPool)

	if err := resourceStsWorkloadIdentityPoolRead(context.Background(), d, config); err != nil {
		t.Fatalf("read of a deleted pool: %v", err)
	}
	if d.Id() != "" {
		t.Errorf("read kept ID %q for a pool that is deleted", d.Id())
	}
}

// TestWorkloadIdentityPoolCreateUndeletesADeletedPool covers the recovery path:
// creating a pool whose name is held by a soft-deleted one undeletes it and
// applies the configuration, rather than failing with ALREADY_EXISTS.
func TestWorkloadIdentityPoolCreateUndeletesADeletedPool(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:        testWorkloadIdentityPool,
		DisplayName: "Old name",
		State:       stspb.WorkloadIdentityPool_STATE_DELETED,
	}

	state := applyK8s(t, resourceStsWorkloadIdentityPool(), nil, map[string]interface{}{
		"pool_id":      "ci",
		"display_name": "CI pipelines",
	}, config)

	if state.ID != testWorkloadIdentityPool {
		t.Fatalf("got ID %q, want %q", state.ID, testWorkloadIdentityPool)
	}
	if got := state.Attributes["state"]; got != "STATE_ACTIVE" {
		t.Errorf("state after undelete-on-create = %q, want STATE_ACTIVE", got)
	}
	if got := fake.pools[testWorkloadIdentityPool].DisplayName; got != "CI pipelines" {
		t.Errorf("display name after undelete-on-create = %q, want the new configuration applied", got)
	}
}

// TestWorkloadIdentityPoolCreateRefusesAnActiveConflict makes sure the
// recovery path above does not swallow a real conflict: a pool that is already
// active under the name still fails with the server's ALREADY_EXISTS.
func TestWorkloadIdentityPoolCreateRefusesAnActiveConflict(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}

	_, err := applyK8sRaw(resourceStsWorkloadIdentityPool(), nil, map[string]interface{}{
		"pool_id": "ci",
	}, config)
	if err == nil {
		t.Fatal("create over an active pool succeeded, want an error")
	}
	// applyK8sRaw flattens the diagnostic into plain text, which drops the
	// gRPC status code, so the message is what is left to check.
	if got := err.Error(); !strings.Contains(got, "AlreadyExists") {
		t.Errorf("create over an active pool = %q, want it to mention AlreadyExists", got)
	}
}

func TestParseWorkloadIdentityPoolName(t *testing.T) {
	t.Parallel()

	project, poolID, ok := parseWorkloadIdentityPoolName(testWorkloadIdentityPool)
	if !ok || project != "p" || poolID != "ci" {
		t.Errorf("got (%q, %q, %v)", project, poolID, ok)
	}

	for label, name := range map[string]string{
		"empty":               "",
		"no pool":             "projects/p/workloadIdentityPools/",
		"no project":          "projects//workloadIdentityPools/ci",
		"wrong collection":    "projects/p/regions/ci",
		"a provider name":     testWorkloadIdentityPool + "/providers/gitlab",
		"full resource name":  "//sts.cbws.cloud/" + testWorkloadIdentityPool,
		"wrong first segment": "project/p/workloadIdentityPools/ci",
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, ok := parseWorkloadIdentityPoolName(name); ok {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}

func TestResourceStsWorkloadIdentityPoolImportStateIDValidation(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"ci", "projects/p/workloadIdentityPools/", ""} {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPool().Schema, map[string]interface{}{})
			d.SetId(id)

			_, err := resourceStsWorkloadIdentityPoolImportState(context.Background(), d, nil)
			if err == nil || status.Code(err) != codes.InvalidArgument {
				t.Errorf("import of %q = %v, want InvalidArgument", id, err)
			}
		})
	}
}

func TestDataSourceStsWorkloadIdentityPool(t *testing.T) {
	_, config := newFakeStsService(t)
	applyK8s(t, resourceStsWorkloadIdentityPool(), nil, map[string]interface{}{
		"pool_id":      "ci",
		"display_name": "CI pipelines",
	}, config)

	d := schema.TestResourceDataRaw(t, dataSourceStsWorkloadIdentityPool().Schema, map[string]interface{}{
		"pool_id": "ci",
	})
	if err := dataSourceStsWorkloadIdentityPoolRead(context.Background(), d, config); err != nil {
		t.Fatal(err)
	}
	if d.Id() != testWorkloadIdentityPool || d.Get("display_name") != "CI pipelines" {
		t.Errorf("data source read %q, display_name %q", d.Id(), d.Get("display_name"))
	}

	missing := schema.TestResourceDataRaw(t, dataSourceStsWorkloadIdentityPool().Schema, map[string]interface{}{
		"pool_id": "nothing",
	})
	if err := dataSourceStsWorkloadIdentityPoolRead(context.Background(), missing, config); status.Code(err) != codes.NotFound {
		t.Errorf("data source read of a missing pool = %v, want NotFound", err)
	}
}
