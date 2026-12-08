package service_management

import (
	"context"
	"testing"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	pb "go.cbws.cloud/api/service_management/service_management/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakeRegistry records the request it was handed. The Client holds its stub as
// an interface, so this is the seam that makes request assembly testable
// without a server: what these tests are about is the names and the update mask
// the provider sends, which is exactly what a live test would find hardest to
// observe.
type fakeRegistry struct {
	createRequest *pb.CreateServiceRequest
	getRequest    *pb.GetServiceRequest
	listRequest   *pb.ListServicesRequest
	updateRequest *pb.UpdateServiceRequest
	deleteRequest *pb.DeleteServiceRequest
	policyRequest *policypb.SetPolicyRequest

	createConfigRequest *pb.CreateServiceConfigRequest
	getConfigRequest    *pb.GetServiceConfigRequest
	listConfigsRequest  *pb.ListServiceConfigsRequest

	listResponse        *pb.ListServicesResponse
	listConfigsResponse *pb.ListServiceConfigsResponse
}

func (f *fakeRegistry) CreateService(_ context.Context, in *pb.CreateServiceRequest, _ ...grpc.CallOption) (*pb.Service, error) {
	f.createRequest = in

	return in.GetService(), nil
}

func (f *fakeRegistry) GetService(_ context.Context, in *pb.GetServiceRequest, _ ...grpc.CallOption) (*pb.Service, error) {
	f.getRequest = in

	return &pb.Service{Name: in.GetName()}, nil
}

func (f *fakeRegistry) ListServices(_ context.Context, in *pb.ListServicesRequest, _ ...grpc.CallOption) (*pb.ListServicesResponse, error) {
	f.listRequest = in

	if f.listResponse == nil {
		return &pb.ListServicesResponse{}, nil
	}

	return f.listResponse, nil
}

func (f *fakeRegistry) ListServiceConsumers(_ context.Context, _ *pb.ListServiceConsumersRequest, _ ...grpc.CallOption) (*pb.ListServiceConsumersResponse, error) {
	return &pb.ListServiceConsumersResponse{}, nil
}

func (f *fakeRegistry) UpdateService(_ context.Context, in *pb.UpdateServiceRequest, _ ...grpc.CallOption) (*pb.Service, error) {
	f.updateRequest = in

	return in.GetService(), nil
}

func (f *fakeRegistry) DeleteService(_ context.Context, in *pb.DeleteServiceRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.deleteRequest = in

	return &emptypb.Empty{}, nil
}

func (f *fakeRegistry) GetPolicy(_ context.Context, in *policypb.GetPolicyRequest, _ ...grpc.CallOption) (*policypb.Policy, error) {
	return &policypb.Policy{Etag: []byte(in.GetResource())}, nil
}

func (f *fakeRegistry) SetPolicy(_ context.Context, in *policypb.SetPolicyRequest, _ ...grpc.CallOption) (*policypb.Policy, error) {
	f.policyRequest = in

	return in.GetPolicy(), nil
}

func (f *fakeRegistry) TestPermissions(_ context.Context, _ *policypb.TestPermissionsRequest, _ ...grpc.CallOption) (*policypb.TestPermissionsResponse, error) {
	return &policypb.TestPermissionsResponse{}, nil
}

func (f *fakeRegistry) CreateServiceConfig(_ context.Context, in *pb.CreateServiceConfigRequest, _ ...grpc.CallOption) (*pb.ServiceConfig, error) {
	f.createConfigRequest = in

	return in.GetServiceConfig(), nil
}

func (f *fakeRegistry) GetServiceConfig(_ context.Context, in *pb.GetServiceConfigRequest, _ ...grpc.CallOption) (*pb.ServiceConfig, error) {
	f.getConfigRequest = in

	return &pb.ServiceConfig{Name: in.GetName()}, nil
}

func (f *fakeRegistry) ListServiceConfigs(_ context.Context, in *pb.ListServiceConfigsRequest, _ ...grpc.CallOption) (*pb.ListServiceConfigsResponse, error) {
	f.listConfigsRequest = in

	if f.listConfigsResponse == nil {
		return &pb.ListServiceConfigsResponse{}, nil
	}

	return f.listConfigsResponse, nil
}

var _ pb.ServiceManagementServiceClient = (*fakeRegistry)(nil)

func testClient(stub pb.ServiceManagementServiceClient) *Client {
	return &Client{client: stub}
}

func TestServiceNameFromResource(t *testing.T) {
	accepted := map[string]string{
		"a resource name": "services/compute.cbws.cloud",
		"the full form":   "//servicemanagement.cbws.xyz/services/compute.cbws.cloud",
	}

	for label, name := range accepted {
		t.Run(label, func(t *testing.T) {
			got, err := ServiceNameFromResource(name)
			if err != nil {
				t.Fatalf("ServiceNameFromResource(%q): %v", name, err)
			}
			if got != "compute.cbws.cloud" {
				t.Errorf("got %q, want compute.cbws.cloud", got)
			}
		})
	}
}

func TestServiceNameFromResourceRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"a bare hostname":   "compute.cbws.cloud",
		"a consumer's view": "projects/my-project/services/compute.cbws.cloud",
		// The authority a *project's* policy names. Forwarding it to the policy
		// proxy would be asking Service Management to write someone else's
		// policy. The proxy refuses it too; this fails a round trip earlier.
		"the wrong authority": "//projects.cbws.xyz/services/compute.cbws.cloud",
		"a role":              "services/compute.cbws.cloud/roles/viewer",
		"no service":          "services/",
		"empty":               "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, err := ServiceNameFromResource(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", name, got)
			}
		})
	}
}

func TestGlobalPolicyResourceNameRoundTrips(t *testing.T) {
	name := GlobalPolicyResourceName("compute.cbws.cloud")
	if name != "services/compute.cbws.cloud/globalPolicy" {
		t.Fatalf("got %q, want services/compute.cbws.cloud/globalPolicy", name)
	}

	got, err := ServiceNameFromGlobalPolicyResource(name)
	if err != nil {
		t.Fatalf("ServiceNameFromGlobalPolicyResource(%q): %v", name, err)
	}
	if got != "compute.cbws.cloud" {
		t.Errorf("got %q, want compute.cbws.cloud", got)
	}
}

// The safety property the whole `/globalPolicy` suffix exists for. A service
// has two policies, one of them reaching every consumer's project, and the only
// thing telling them apart is this suffix: each parser has to refuse the
// other's name, or a truncated or mistyped resource quietly writes the wrong
// policy and succeeds.
func TestTheTwoPolicyNamesAreNotInterchangeable(t *testing.T) {
	definition := "services/compute.cbws.cloud"
	global := definition + "/globalPolicy"

	if _, err := ServiceNameFromResource(global); err == nil {
		t.Error("a global policy name was read as a definition name")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}

	if _, err := ServiceNameFromGlobalPolicyResource(definition); err == nil {
		t.Error("a definition name was read as a global policy name")
	} else if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}
}

func TestServiceNameFromGlobalPolicyResourceRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"a bare hostname":    "compute.cbws.cloud",
		"the IAM spelling":   "//compute.cbws.cloud/global",
		"a truncated suffix": "services/compute.cbws.cloud/global",
		"the wrong case":     "services/compute.cbws.cloud/globalpolicy",
		"no service":         "services//globalPolicy",
		"a consumer's view":  "projects/my-project/services/compute.cbws.cloud/globalPolicy",
		"empty":              "",
	}

	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, err := ServiceNameFromGlobalPolicyResource(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("expected InvalidArgument for %q, got %s", name, got)
			}
		})
	}
}

// Every name the provider sends is built in this package, so this is where a
// half-assembled one would show up: a bare project ID where projects/{project}
// is meant, or a dependency sent as a hostname rather than a resource name.
func TestCreateServiceBuildsTheResourceNames(t *testing.T) {
	stub := &fakeRegistry{}

	if _, err := testClient(stub).CreateService(context.Background(), "widgets.example.com", "Widgets", "my-project",
		WithCreateServiceDependencies([]string{"vpc.cbws.cloud"}),
		WithCreateServiceAgent("widget-agent", "widgets"),
		WithCreateServiceLaunchStage(pb.LaunchStage_LAUNCH_STAGE_PREVIEW),
	); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	service := stub.createRequest.GetService()
	if service.GetServiceName() != "widgets.example.com" {
		t.Errorf("got service_name %q", service.GetServiceName())
	}
	if service.GetProducerProject() != "projects/my-project" {
		t.Errorf("got producer_project %q, want projects/my-project", service.GetProducerProject())
	}
	if got := service.GetDependencies(); len(got) != 1 || got[0] != "services/vpc.cbws.cloud" {
		t.Errorf("got dependencies %v, want them as resource names", got)
	}
	if service.GetServiceAgentRole() != "widget-agent" || service.GetServiceAgentDomainLabel() != "widgets" {
		t.Errorf("got agent %q/%q", service.GetServiceAgentRole(), service.GetServiceAgentDomainLabel())
	}
	if service.GetLaunchStage() != pb.LaunchStage_LAUNCH_STAGE_PREVIEW {
		t.Errorf("got launch_stage %s, want LAUNCH_STAGE_PREVIEW", service.GetLaunchStage())
	}
	// Output only, and the server derives it. Sending one would be a claim
	// about a name the caller does not get to choose.
	if service.GetName() != "" {
		t.Errorf("got name %q, want it left to the server", service.GetName())
	}
}

func TestUpdateServiceMasksOnlyWhatItSends(t *testing.T) {
	stub := &fakeRegistry{}

	if _, err := testClient(stub).UpdateService(context.Background(), "widgets.example.com",
		WithUpdateServiceTitle("Widgets, renamed"),
		WithUpdateServiceDependencies([]string{"vpc.cbws.cloud"}),
	); err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	if got := stub.updateRequest.GetService().GetName(); got != "services/widgets.example.com" {
		t.Errorf("got name %q, want services/widgets.example.com", got)
	}

	paths := stub.updateRequest.GetUpdateMask().GetPaths()
	want := map[string]bool{"title": true, "dependencies": true}
	if len(paths) != len(want) {
		t.Fatalf("got mask %v, want exactly %v", paths, want)
	}
	for _, path := range paths {
		if !want[path] {
			t.Errorf("got unexpected mask path %q", path)
		}
	}
}

// Without its path in the mask the server keeps the stored stage, so a stage
// sent unmasked would be silently ignored.
func TestUpdateServiceMasksTheLaunchStage(t *testing.T) {
	stub := &fakeRegistry{}

	if _, err := testClient(stub).UpdateService(context.Background(), "widgets.example.com",
		WithUpdateServiceLaunchStage(pb.LaunchStage_LAUNCH_STAGE_GA),
	); err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	if got := stub.updateRequest.GetUpdateMask().GetPaths(); len(got) != 1 || got[0] != "launch_stage" {
		t.Fatalf("got mask %v, want [launch_stage]", got)
	}
	if got := stub.updateRequest.GetService().GetLaunchStage(); got != pb.LaunchStage_LAUNCH_STAGE_GA {
		t.Errorf("got launch_stage %s, want LAUNCH_STAGE_GA", got)
	}
}

func TestLaunchStageNamesRoundTrip(t *testing.T) {
	names := LaunchStageNames()
	want := []string{"INTERNAL", "PRIVATE_PREVIEW", "PREVIEW", "GA"}
	if len(names) != len(want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("got %v, want %v", names, want)

			break
		}

		stage, err := ParseLaunchStage(name)
		if err != nil {
			t.Fatalf("ParseLaunchStage(%q): %v", name, err)
		}
		if got := LaunchStageName(stage); got != name {
			t.Errorf("got %q back from %s, want %q", got, stage, name)
		}
	}
}

func TestParseLaunchStageRejectsOtherNames(t *testing.T) {
	for _, name := range []string{"UNSPECIFIED", "LAUNCH_STAGE_GA", "ga", "BETA", ""} {
		if _, err := ParseLaunchStage(name); err == nil {
			t.Errorf("expected %q to be rejected", name)
		} else if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("expected InvalidArgument for %q, got %s", name, got)
		}
	}
}

// Neither UNSPECIFIED nor a number this build does not know is a stage the
// provider could send back, so neither gets a name in state.
func TestLaunchStageNameLeavesUnknownStagesEmpty(t *testing.T) {
	for _, stage := range []pb.LaunchStage{pb.LaunchStage_LAUNCH_STAGE_UNSPECIFIED, pb.LaunchStage(99)} {
		if got := LaunchStageName(stage); got != "" {
			t.Errorf("got %q for %d, want empty", got, stage)
		}
	}
}

// An empty dependency set is a real instruction rather than an absent one: the
// server replaces the set wholesale, so "no dependencies" has to reach it as a
// masked path carrying nothing.
func TestUpdateServiceCanClearDependencies(t *testing.T) {
	stub := &fakeRegistry{}

	if _, err := testClient(stub).UpdateService(context.Background(), "widgets.example.com",
		WithUpdateServiceDependencies(nil),
	); err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	if got := stub.updateRequest.GetUpdateMask().GetPaths(); len(got) != 1 || got[0] != "dependencies" {
		t.Fatalf("got mask %v, want [dependencies]", got)
	}
	if got := stub.updateRequest.GetService().GetDependencies(); len(got) != 0 {
		t.Errorf("got dependencies %v, want none", got)
	}
}

// The one call this package refuses to make. An empty mask means every mutable
// field under AIP-134 and the server implements that, so an option-less update
// would blank the title, the description, the agent role and the dependency
// set at once.
func TestUpdateServiceRefusesAnEmptyMask(t *testing.T) {
	stub := &fakeRegistry{}

	_, err := testClient(stub).UpdateService(context.Background(), "widgets.example.com")
	if err == nil {
		t.Fatal("expected an option-less update to be refused")
	}
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("got %s, want InvalidArgument", got)
	}
	if stub.updateRequest != nil {
		t.Error("expected nothing to be sent")
	}
}

func TestGetAndDeleteBuildTheResourceName(t *testing.T) {
	stub := &fakeRegistry{}
	client := testClient(stub)

	if _, err := client.GetService(context.Background(), "widgets.example.com"); err != nil {
		t.Fatalf("GetService: %v", err)
	}
	if got := stub.getRequest.GetName(); got != "services/widgets.example.com" {
		t.Errorf("got get name %q", got)
	}

	if err := client.DeleteService(context.Background(), "widgets.example.com"); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}
	if got := stub.deleteRequest.GetName(); got != "services/widgets.example.com" {
		t.Errorf("got delete name %q", got)
	}
}

func TestPaginateServicesScopesToTheProducer(t *testing.T) {
	stub := &fakeRegistry{
		listResponse: &pb.ListServicesResponse{
			Services:      []*pb.Service{{Name: "services/widgets.example.com"}},
			NextPageToken: "more",
		},
	}

	connection, err := testClient(stub).PaginateServices("my-project")(context.Background(), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("PaginateServices: %v", err)
	}

	if got := stub.listRequest.GetParent(); got != "projects/my-project" {
		t.Errorf("got parent %q, want projects/my-project", got)
	}
	if len(connection.Edges) != 1 {
		t.Fatalf("got %d edges, want 1", len(connection.Edges))
	}
	if !connection.PageInfo.HasNextPage {
		t.Error("a next page token should report another page")
	}
}

// The policy calls take the resource whole. They are a proxy to IAM, and the
// only name the proxy accepts is the definition's own.
func TestSetPolicyPassesTheResourceThrough(t *testing.T) {
	stub := &fakeRegistry{}
	policy := &policypb.Policy{Etag: []byte("an-etag")}

	if _, err := testClient(stub).SetPolicy(context.Background(), "services/widgets.example.com", policy); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}

	if got := stub.policyRequest.GetResource(); got != "services/widgets.example.com" {
		t.Errorf("got resource %q", got)
	}
	if got := string(stub.policyRequest.GetPolicy().GetEtag()); got != "an-etag" {
		t.Errorf("got etag %q, want the one it was read with", got)
	}
}
