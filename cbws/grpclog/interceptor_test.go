package grpclog

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// record is what a sink captured, so a test can assert on one call.
type record struct {
	fields map[string]any
	err    error
	calls  int
}

func (r *record) log(_ context.Context, fields map[string]any, err error) {
	r.fields = fields
	r.err = err
	r.calls++
}

// invoker returns a grpc.UnaryInvoker answering err, and reports whether it ran.
func invoker(err error, ran *bool) grpc.UnaryInvoker {
	return func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
		*ran = true

		return err
	}
}

func TestUnaryClientInterceptor_success(t *testing.T) {
	var rec record
	var ran bool

	err := UnaryClientInterceptor(rec.log)(
		context.Background(), "/cbws.compute.v1alpha1.MachinesService/GetMachine",
		nil, nil, nil, invoker(nil, &ran),
	)
	if err != nil {
		t.Fatalf("interceptor returned %v, want nil", err)
	}
	if !ran {
		t.Error("the interceptor did not call the invoker")
	}
	if rec.calls != 1 {
		t.Fatalf("sink called %d times, want 1", rec.calls)
	}
	if rec.err != nil {
		t.Errorf("sink got err %v, want nil so it can pick a level", rec.err)
	}
	if got := rec.fields[FieldMethod]; got != "/cbws.compute.v1alpha1.MachinesService/GetMachine" {
		t.Errorf("%s = %v, want the full method", FieldMethod, got)
	}
	// A nil error has to read as OK rather than as a missing field, or a
	// successful call would be indistinguishable from one that never reported.
	if got := rec.fields[FieldCode]; got != codes.OK.String() {
		t.Errorf("%s = %v, want %s", FieldCode, got, codes.OK)
	}
	if _, ok := rec.fields[FieldDurationMillis].(int64); !ok {
		t.Errorf("%s = %v (%T), want an int64", FieldDurationMillis,
			rec.fields[FieldDurationMillis], rec.fields[FieldDurationMillis])
	}
}

// A failed call has to reach both the sink and the caller: swallowing the error
// would turn every RPC failure into a silent success.
func TestUnaryClientInterceptor_failure(t *testing.T) {
	var rec record
	var ran bool

	// DEADLINE_EXCEEDED on purpose: it is what an LRO poll answers while the
	// operation is still running, and the reason the level is the sink's call
	// rather than the interceptor's.
	want := status.Error(codes.DeadlineExceeded, "context deadline exceeded")

	err := UnaryClientInterceptor(rec.log)(
		context.Background(), "/google.longrunning.Operations/WaitOperation",
		nil, nil, nil, invoker(want, &ran),
	)
	if !errors.Is(err, want) {
		t.Fatalf("interceptor returned %v, want the invoker's error %v", err, want)
	}
	if !errors.Is(rec.err, want) {
		t.Errorf("sink got err %v, want %v", rec.err, want)
	}
	if got := rec.fields[FieldCode]; got != codes.DeadlineExceeded.String() {
		t.Errorf("%s = %v, want %s", FieldCode, got, codes.DeadlineExceeded)
	}
}

// An error with no gRPC status still has to produce a code, so the field is
// never absent.
func TestUnaryClientInterceptor_errorWithoutStatus(t *testing.T) {
	var rec record
	var ran bool

	_ = UnaryClientInterceptor(rec.log)(
		context.Background(), "/cbws.iam.v1alpha1.IAMService/GetRole",
		nil, nil, nil, invoker(errors.New("dial failed"), &ran),
	)
	if got := rec.fields[FieldCode]; got != codes.Unknown.String() {
		t.Errorf("%s = %v, want %s", FieldCode, got, codes.Unknown)
	}
}

// A nil sink is a pass-through, so a caller can wire the interceptor
// unconditionally.
func TestUnaryClientInterceptor_nilLog(t *testing.T) {
	var ran bool

	want := status.Error(codes.NotFound, "no such machine")
	err := UnaryClientInterceptor(nil)(
		context.Background(), "/cbws.compute.v1alpha1.MachinesService/GetMachine",
		nil, nil, nil, invoker(want, &ran),
	)
	if !errors.Is(err, want) {
		t.Fatalf("interceptor returned %v, want %v", err, want)
	}
	if !ran {
		t.Error("a nil sink must not stop the call")
	}
}
