package service_usage

import (
	"context"
	"strings"
	"testing"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	pb_service_usage "go.cbws.cloud/api/service_management/service_usage/v1alpha1"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeServiceUsage answers Enable and Disable with a canned operation. The Client
// holds its stub as an interface, so this is the seam that makes the
// operation-checking testable without a server.
type fakeServiceUsage struct {
	// Left nil, so a method this fake does not answer panics rather than
	// passing silently.
	pb_service_usage.ServiceUsageServiceClient

	op  *longrunningpb.Operation
	err error

	enableCalls  int
	disableCalls int
}

func (f *fakeServiceUsage) ListServices(context.Context, *pb_service_usage.ListServicesRequest, ...grpc.CallOption) (*pb_service_usage.ListServicesResponse, error) {
	return &pb_service_usage.ListServicesResponse{}, nil
}

func (f *fakeServiceUsage) EnableService(context.Context, *pb_service_usage.EnableServiceRequest, ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.enableCalls++

	return f.op, f.err
}

func (f *fakeServiceUsage) DisableService(context.Context, *pb_service_usage.DisableServiceRequest, ...grpc.CallOption) (*longrunningpb.Operation, error) {
	f.disableCalls++

	return f.op, f.err
}

// The shape service-management actually returns today: the work is done inline,
// so the operation comes back already finished.
func doneOperation() *longrunningpb.Operation {
	return &longrunningpb.Operation{
		Name: "operations/blabla",
		Done: true,
		Result: &longrunningpb.Operation_Response{
			Response: nil,
		},
	}
}

func TestEnableService_doneOperationSucceeds(t *testing.T) {
	fake := &fakeServiceUsage{op: doneOperation()}
	c := &Client{client: fake}

	if err := c.EnableService(context.Background(), "tf-test-1", "iam.cbws.xyz"); err != nil {
		t.Fatalf("EnableService returned %v, want nil for an operation that is Done", err)
	}
	if fake.enableCalls != 1 {
		t.Errorf("EnableService called the RPC %d times, want 1", fake.enableCalls)
	}
}

// The case the old code could not see: an operation that has not finished used to
// be discarded, so the apply reported success while the service was still being
// enabled.
func TestEnableService_pendingOperationFails(t *testing.T) {
	fake := &fakeServiceUsage{op: &longrunningpb.Operation{Name: "operations/blabla"}}
	c := &Client{client: fake}

	err := c.EnableService(context.Background(), "tf-test-1", "iam.cbws.xyz")
	if err == nil {
		t.Fatal("EnableService returned nil for an operation that is not Done, which would " +
			"report success before the service is enabled")
	}
	if !strings.Contains(err.Error(), "iam.cbws.xyz") || !strings.Contains(err.Error(), "tf-test-1") {
		t.Errorf("error %q should name the service and the project", err)
	}
}

// A Done operation still carries an outcome, and a failed one used to be
// indistinguishable from a successful one.
func TestEnableService_failedOperationFails(t *testing.T) {
	fake := &fakeServiceUsage{op: &longrunningpb.Operation{
		Name: "operations/blabla",
		Done: true,
		Result: &longrunningpb.Operation_Error{
			Error: &statuspb.Status{
				Code:    int32(codes.PermissionDenied),
				Message: "not allowed to bind service",
			},
		},
	}}
	c := &Client{client: fake}

	err := c.EnableService(context.Background(), "tf-test-1", "iam.cbws.xyz")
	if err == nil {
		t.Fatal("EnableService returned nil for an operation carrying an error")
	}
	if got := status.Code(err); got != codes.PermissionDenied {
		t.Errorf("status code = %s, want %s so callers can classify it", got, codes.PermissionDenied)
	}
}

// The transport error has to win, and reach the caller unwrapped, because
// resourceProjectServiceCreate classifies it by gRPC code.
func TestEnableService_transportErrorIsReturned(t *testing.T) {
	want := status.Error(codes.NotFound, "service not found")
	fake := &fakeServiceUsage{err: want}
	c := &Client{client: fake}

	err := c.EnableService(context.Background(), "tf-test-1", "nope.cbws.xyz")
	if status.Code(err) != codes.NotFound {
		t.Fatalf("EnableService returned %v, want the RPC's own %v", err, want)
	}
}

func TestDisableService_checksTheOperationToo(t *testing.T) {
	fake := &fakeServiceUsage{op: doneOperation()}
	c := &Client{client: fake}

	if err := c.DisableService(context.Background(), "tf-test-1", "iam.cbws.xyz"); err != nil {
		t.Fatalf("DisableService returned %v, want nil", err)
	}

	pending := &fakeServiceUsage{op: &longrunningpb.Operation{Name: "operations/blabla"}}
	c = &Client{client: pending}

	if err := c.DisableService(context.Background(), "tf-test-1", "iam.cbws.xyz"); err == nil {
		t.Error("DisableService returned nil for an operation that is not Done")
	}
}

// grpc-go never does this, but a nil operation with a nil error would otherwise
// read as success.
func TestEnableService_nilOperationFails(t *testing.T) {
	c := &Client{client: &fakeServiceUsage{}}

	if err := c.EnableService(context.Background(), "tf-test-1", "iam.cbws.xyz"); err == nil {
		t.Error("EnableService returned nil when the RPC answered no operation and no error")
	}
}
