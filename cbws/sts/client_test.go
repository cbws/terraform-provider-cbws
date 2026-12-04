package sts

import (
	"context"
	"testing"

	pb "go.cbws.cloud/api/sts/v1alpha1"
	"google.golang.org/grpc"
)

// fakeWorkloadIdentityPoolService records the request it was handed. The
// Client holds its stub as an interface, so this is the seam that makes
// request assembly testable without a server: what these tests are about is
// the names and the update mask the provider sends.
type fakeWorkloadIdentityPoolService struct {
	createPool   *pb.CreateWorkloadIdentityPoolRequest
	getPool      *pb.GetWorkloadIdentityPoolRequest
	updatePool   *pb.UpdateWorkloadIdentityPoolRequest
	deletePool   *pb.DeleteWorkloadIdentityPoolRequest
	undeletePool *pb.UndeleteWorkloadIdentityPoolRequest
	listPools    *pb.ListWorkloadIdentityPoolsRequest

	createProvider   *pb.CreateWorkloadIdentityProviderRequest
	getProvider      *pb.GetWorkloadIdentityProviderRequest
	updateProvider   *pb.UpdateWorkloadIdentityProviderRequest
	deleteProvider   *pb.DeleteWorkloadIdentityProviderRequest
	undeleteProvider *pb.UndeleteWorkloadIdentityProviderRequest
	listProviders    *pb.ListWorkloadIdentityProvidersRequest
}

func (f *fakeWorkloadIdentityPoolService) ListWorkloadIdentityPools(_ context.Context, in *pb.ListWorkloadIdentityPoolsRequest, _ ...grpc.CallOption) (*pb.ListWorkloadIdentityPoolsResponse, error) {
	f.listPools = in
	return &pb.ListWorkloadIdentityPoolsResponse{}, nil
}

func (f *fakeWorkloadIdentityPoolService) GetWorkloadIdentityPool(_ context.Context, in *pb.GetWorkloadIdentityPoolRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityPool, error) {
	f.getPool = in
	return &pb.WorkloadIdentityPool{Name: in.GetName()}, nil
}

func (f *fakeWorkloadIdentityPoolService) CreateWorkloadIdentityPool(_ context.Context, in *pb.CreateWorkloadIdentityPoolRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityPool, error) {
	f.createPool = in
	return &pb.WorkloadIdentityPool{Name: in.GetParent() + "/workloadIdentityPools/" + in.GetWorkloadIdentityPoolId()}, nil
}

func (f *fakeWorkloadIdentityPoolService) UpdateWorkloadIdentityPool(_ context.Context, in *pb.UpdateWorkloadIdentityPoolRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityPool, error) {
	f.updatePool = in
	return &pb.WorkloadIdentityPool{Name: in.GetWorkloadIdentityPool().GetName()}, nil
}

func (f *fakeWorkloadIdentityPoolService) DeleteWorkloadIdentityPool(_ context.Context, in *pb.DeleteWorkloadIdentityPoolRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityPool, error) {
	f.deletePool = in
	return &pb.WorkloadIdentityPool{Name: in.GetName(), State: pb.WorkloadIdentityPool_STATE_DELETED}, nil
}

func (f *fakeWorkloadIdentityPoolService) UndeleteWorkloadIdentityPool(_ context.Context, in *pb.UndeleteWorkloadIdentityPoolRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityPool, error) {
	f.undeletePool = in
	return &pb.WorkloadIdentityPool{Name: in.GetName(), State: pb.WorkloadIdentityPool_STATE_ACTIVE}, nil
}

func (f *fakeWorkloadIdentityPoolService) ListWorkloadIdentityProviders(_ context.Context, in *pb.ListWorkloadIdentityProvidersRequest, _ ...grpc.CallOption) (*pb.ListWorkloadIdentityProvidersResponse, error) {
	f.listProviders = in
	return &pb.ListWorkloadIdentityProvidersResponse{}, nil
}

func (f *fakeWorkloadIdentityPoolService) GetWorkloadIdentityProvider(_ context.Context, in *pb.GetWorkloadIdentityProviderRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityProvider, error) {
	f.getProvider = in
	return &pb.WorkloadIdentityProvider{Name: in.GetName()}, nil
}

func (f *fakeWorkloadIdentityPoolService) CreateWorkloadIdentityProvider(_ context.Context, in *pb.CreateWorkloadIdentityProviderRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityProvider, error) {
	f.createProvider = in
	return &pb.WorkloadIdentityProvider{Name: in.GetParent() + "/providers/" + in.GetWorkloadIdentityProviderId()}, nil
}

func (f *fakeWorkloadIdentityPoolService) UpdateWorkloadIdentityProvider(_ context.Context, in *pb.UpdateWorkloadIdentityProviderRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityProvider, error) {
	f.updateProvider = in
	return &pb.WorkloadIdentityProvider{Name: in.GetWorkloadIdentityProvider().GetName()}, nil
}

func (f *fakeWorkloadIdentityPoolService) DeleteWorkloadIdentityProvider(_ context.Context, in *pb.DeleteWorkloadIdentityProviderRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityProvider, error) {
	f.deleteProvider = in
	return &pb.WorkloadIdentityProvider{Name: in.GetName(), State: pb.WorkloadIdentityProvider_STATE_DELETED}, nil
}

func (f *fakeWorkloadIdentityPoolService) UndeleteWorkloadIdentityProvider(_ context.Context, in *pb.UndeleteWorkloadIdentityProviderRequest, _ ...grpc.CallOption) (*pb.WorkloadIdentityProvider, error) {
	f.undeleteProvider = in
	return &pb.WorkloadIdentityProvider{Name: in.GetName(), State: pb.WorkloadIdentityProvider_STATE_ACTIVE}, nil
}

func testClient() (*Client, *fakeWorkloadIdentityPoolService) {
	fake := &fakeWorkloadIdentityPoolService{}

	return &Client{client: fake}, fake
}

func TestResourceNamesAreBuiltFromTheirParts(t *testing.T) {
	t.Parallel()

	pool := PoolResourceName("my-project", "ci")
	if want := "projects/my-project/workloadIdentityPools/ci"; pool != want {
		t.Errorf("got %q, want %q", pool, want)
	}

	if got, want := ProviderResourceName(pool, "gitlab"), pool+"/providers/gitlab"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	if got, want := PoolParent("my-project"), "projects/my-project"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCreatePoolBuildsTheParentAndId(t *testing.T) {
	t.Parallel()

	client, fake := testClient()

	if _, err := client.CreatePool(context.Background(), "my-project", "ci", "CI pipelines"); err != nil {
		t.Fatalf("CreatePool: %v", err)
	}

	if got, want := fake.createPool.GetParent(), "projects/my-project"; got != want {
		t.Errorf("parent: got %q, want %q", got, want)
	}
	if got, want := fake.createPool.GetWorkloadIdentityPoolId(), "ci"; got != want {
		t.Errorf("pool id: got %q, want %q", got, want)
	}
	if got, want := fake.createPool.GetWorkloadIdentityPool().GetDisplayName(), "CI pipelines"; got != want {
		t.Errorf("display name: got %q, want %q", got, want)
	}
	if got := fake.createPool.GetWorkloadIdentityPool().GetName(); got != "" {
		t.Errorf("name on the message: got %q, want it left empty", got)
	}
}

func TestUpdatePoolSendsOnlyDisplayName(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	name := PoolResourceName("my-project", "ci")

	if _, err := client.UpdatePool(context.Background(), name, "New name"); err != nil {
		t.Fatalf("UpdatePool: %v", err)
	}

	if got, want := fake.updatePool.GetWorkloadIdentityPool().GetName(), name; got != want {
		t.Errorf("name: got %q, want %q", got, want)
	}
	if got, want := fake.updatePool.GetWorkloadIdentityPool().GetDisplayName(), "New name"; got != want {
		t.Errorf("display name: got %q, want %q", got, want)
	}
	if got, want := fake.updatePool.GetUpdateMask().GetPaths(), []string{"display_name"}; len(got) != 1 || got[0] != want[0] {
		t.Errorf("mask: got %v, want %v", got, want)
	}
}

func TestDeleteAndUndeletePoolBuildTheResourceName(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	name := PoolResourceName("my-project", "ci")

	if _, err := client.DeletePool(context.Background(), name); err != nil {
		t.Fatalf("DeletePool: %v", err)
	}
	if got := fake.deletePool.GetName(); got != name {
		t.Errorf("delete name: got %q, want %q", got, name)
	}

	if _, err := client.UndeletePool(context.Background(), name); err != nil {
		t.Fatalf("UndeletePool: %v", err)
	}
	if got := fake.undeletePool.GetName(); got != name {
		t.Errorf("undelete name: got %q, want %q", got, name)
	}
}

func TestPaginatePoolsCarriesShowDeleted(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	paginate := client.PaginatePools("my-project", true)

	if _, err := paginate(context.Background(), nil, nil, nil, nil); err != nil {
		t.Fatalf("PaginatePools: %v", err)
	}

	if got, want := fake.listPools.GetParent(), "projects/my-project"; got != want {
		t.Errorf("parent: got %q, want %q", got, want)
	}
	if !fake.listPools.GetShowDeleted() {
		t.Error("show_deleted was not sent through")
	}
}

func TestCreateProviderSendsTheRequiredFieldsAndOptions(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	poolName := PoolResourceName("my-project", "ci")
	mapping := &pb.AttributeMapping{Subject: "assertion.sub"}

	if _, err := client.CreateProvider(context.Background(), poolName, "gitlab",
		"https://gitlab.com", mapping,
		WithCreateProviderJWKSJSON(`{"keys":[]}`),
		WithCreateProviderAllowedAudiences([]string{"sts.cbws.cloud"}),
		WithCreateProviderAttributeCondition("assertion.ref_protected == 'true'"),
	); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	if got, want := fake.createProvider.GetParent(), poolName; got != want {
		t.Errorf("parent: got %q, want %q", got, want)
	}
	if got, want := fake.createProvider.GetWorkloadIdentityProviderId(), "gitlab"; got != want {
		t.Errorf("provider id: got %q, want %q", got, want)
	}
	got := fake.createProvider.GetWorkloadIdentityProvider()
	if got.GetIssuerUri() != "https://gitlab.com" {
		t.Errorf("issuer: got %q", got.GetIssuerUri())
	}
	if got.GetJwksJson() != `{"keys":[]}` {
		t.Errorf("jwks: got %q", got.GetJwksJson())
	}
	if got.GetAttributeMapping().GetSubject() != "assertion.sub" {
		t.Errorf("mapping: got %v", got.GetAttributeMapping())
	}
	if len(got.GetAllowedAudiences()) != 1 || got.GetAllowedAudiences()[0] != "sts.cbws.cloud" {
		t.Errorf("audiences: got %v", got.GetAllowedAudiences())
	}
	if got.GetAttributeCondition() != "assertion.ref_protected == 'true'" {
		t.Errorf("condition: got %q", got.GetAttributeCondition())
	}
}

func TestUpdateProviderMasksOnlyWhatItSends(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	name := ProviderResourceName(PoolResourceName("my-project", "ci"), "gitlab")

	if _, err := client.UpdateProvider(context.Background(), name,
		WithUpdateProviderIssuerURI("https://gitlab.example.com"),
	); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}

	if got, want := fake.updateProvider.GetUpdateMask().GetPaths(), []string{"issuer_uri"}; len(got) != 1 || got[0] != want[0] {
		t.Errorf("mask: got %v, want %v", got, want)
	}
	if got := fake.updateProvider.GetWorkloadIdentityProvider().GetIssuerUri(); got != "https://gitlab.example.com" {
		t.Errorf("issuer: got %q", got)
	}
}

func TestUpdateProviderRefusesAnEmptyMask(t *testing.T) {
	t.Parallel()

	client, _ := testClient()
	name := ProviderResourceName(PoolResourceName("my-project", "ci"), "gitlab")

	if _, err := client.UpdateProvider(context.Background(), name); err == nil {
		t.Fatal("UpdateProvider with no options succeeded, want an error")
	}
}

func TestPaginateProvidersScopesToThePool(t *testing.T) {
	t.Parallel()

	client, fake := testClient()
	poolName := PoolResourceName("my-project", "ci")
	paginate := client.PaginateProviders(poolName, false)

	if _, err := paginate(context.Background(), nil, nil, nil, nil); err != nil {
		t.Fatalf("PaginateProviders: %v", err)
	}

	if got, want := fake.listProviders.GetParent(), poolName; got != want {
		t.Errorf("parent: got %q, want %q", got, want)
	}
	if fake.listProviders.GetShowDeleted() {
		t.Error("show_deleted was sent true, want false")
	}
}
