package cbws

import (
	"context"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"
)

// fakeWaiter returns the queued results in order, one per WaitOperation call.
type fakeWaiter struct {
	results []waitResult
	calls   int
}

type waitResult struct {
	op  *longrunningpb.Operation
	err error
}

func (f *fakeWaiter) WaitOperation(_ context.Context, _ *longrunningpb.WaitOperationRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	if f.calls >= len(f.results) {
		// Never completes: used for the budget test.
		return &longrunningpb.Operation{Name: "operations/1"}, nil
	}
	r := f.results[f.calls]
	f.calls++

	return r.op, r.err
}

// blockingWaiter holds every poll until the caller's context ends and then
// fails it the way grpc-go does, which is how a long poll behaves when the
// deadline on the call is shorter than the wait it asked for.
type blockingWaiter struct{}

func (blockingWaiter) WaitOperation(ctx context.Context, _ *longrunningpb.WaitOperationRequest, _ ...grpc.CallOption) (*longrunningpb.Operation, error) {
	<-ctx.Done()

	return nil, status.FromContextError(ctx.Err()).Err()
}

func running() *longrunningpb.Operation {
	return &longrunningpb.Operation{Name: "operations/1"}
}

func succeeded(t *testing.T) *longrunningpb.Operation {
	t.Helper()
	payload, err := anypb.New(&longrunningpb.Operation{Name: "payload"})
	if err != nil {
		t.Fatalf("building payload: %v", err)
	}

	return &longrunningpb.Operation{
		Name:   "operations/1",
		Done:   true,
		Result: &longrunningpb.Operation_Response{Response: payload},
	}
}

func TestWaitForOperation(t *testing.T) {
	minPollInterval = 0
	t.Cleanup(func() { minPollInterval = 2 * time.Second })

	t.Run("returns once the operation reports done", func(t *testing.T) {
		w := &fakeWaiter{results: []waitResult{
			{op: running()},
			{op: succeeded(t)},
		}}

		op, err := waitForOperation(context.Background(), w, running(), time.Minute, "creation of machine m")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !op.Done {
			t.Fatal("expected a completed operation")
		}
		if w.calls != 2 {
			t.Fatalf("expected 2 polls, got %d", w.calls)
		}
	})

	// The per-RPC deadline is capped at 30s by the DNS service config, well
	// under how long a machine takes, so this is the normal path rather than an
	// edge case.
	t.Run("treats a per-call deadline as still running", func(t *testing.T) {
		w := &fakeWaiter{results: []waitResult{
			{err: status.Error(codes.DeadlineExceeded, "context deadline exceeded")},
			{err: status.Error(codes.DeadlineExceeded, "context deadline exceeded")},
			{op: succeeded(t)},
		}}

		op, err := waitForOperation(context.Background(), w, running(), time.Minute, "creation of machine m")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !op.Done {
			t.Fatal("expected a completed operation")
		}
	})

	t.Run("gives up when the budget is spent", func(t *testing.T) {
		w := &fakeWaiter{} // never completes

		_, err := waitForOperation(context.Background(), w, running(), 20*time.Millisecond, "creation of machine m")
		if err == nil {
			t.Fatal("expected a timeout error")
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("expected a timeout error, got %v", err)
		}
	})

	t.Run("surfaces an operation that failed server-side", func(t *testing.T) {
		w := &fakeWaiter{results: []waitResult{{op: &longrunningpb.Operation{
			Name:   "operations/1",
			Done:   true,
			Result: &longrunningpb.Operation_Error{Error: status.New(codes.Internal, "boom").Proto()},
		}}}}

		_, err := waitForOperation(context.Background(), w, running(), time.Minute, "creation of machine m")
		if err == nil {
			t.Fatal("expected the operation error to surface")
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected the server message in %v", err)
		}
	})

	// The failure of a long-running operation is where a service has the most to
	// say and the practitioner the least other context, so the status has to
	// reach the renderer rather than being flattened into the message.
	t.Run("keeps a failed operation's details reachable", func(t *testing.T) {
		failure, err := status.New(codes.DeadlineExceeded, "the create of machine m is no longer being tracked").
			WithDetails(
				&errdetails.ErrorInfo{
					Domain:   "compute.cbws.cloud",
					Reason:   "MACHINE_ACTION_ABANDONED",
					Metadata: map[string]string{"cleaned_up": "false", "machine": "projects/p/machines/m"},
				},
				&errdetails.RequestInfo{RequestId: "4bf92f3577b34da6a3ce929d0e0e4736"},
			)
		if err != nil {
			t.Fatalf("building the failure: %v", err)
		}

		w := &fakeWaiter{results: []waitResult{{op: &longrunningpb.Operation{
			Name:   "operations/1",
			Done:   true,
			Result: &longrunningpb.Operation_Error{Error: failure.Proto()},
		}}}}

		_, waitErr := waitForOperation(context.Background(), w, running(), time.Minute, "creation of machine m")
		if waitErr == nil {
			t.Fatal("expected the operation error to surface")
		}

		// The wrapping context is still in the message a human reads.
		if !strings.Contains(waitErr.Error(), "creation of machine m") {
			t.Errorf("expected the description in %v", waitErr)
		}

		// And the status is still reachable, which is what the renderer needs.
		st, ok := status.FromError(waitErr)
		if !ok {
			t.Fatalf("the status must survive wrapping, got %v", waitErr)
		}
		if st.Code() != codes.DeadlineExceeded {
			t.Errorf("code: want DeadlineExceeded, got %s", st.Code())
		}

		diags := diagnosticsFromError(waitErr)
		if len(diags) != 1 {
			t.Fatalf("want one diagnostic, got %d", len(diags))
		}

		for _, want := range []string{
			"MACHINE_ACTION_ABANDONED",
			"cleaned_up = false",
			"4bf92f3577b34da6a3ce929d0e0e4736",
		} {
			if !strings.Contains(diags[0].Detail, want) {
				t.Errorf("expected %q in the rendered detail:\n%s", want, diags[0].Detail)
			}
		}

		// The protobuf debug rendering is what this replaced; seeing it again
		// means the status was formatted rather than wrapped.
		if strings.Contains(diags[0].Detail, "type.googleapis.com/google.rpc.ErrorInfo") {
			t.Errorf("the raw proto dump reached the practitioner:\n%s", diags[0].Detail)
		}
	})

	// Each poll blocks on the server for up to waitRequestTimeout, so the
	// budget almost always runs out with one in flight, and that poll fails
	// with the budget's own deadline.
	t.Run("reports a budget spent during a poll as a timeout", func(t *testing.T) {
		w := blockingWaiter{}

		_, err := waitForOperation(context.Background(), w, running(), 20*time.Millisecond, "creation of machine m")
		if err == nil {
			t.Fatal("expected a timeout error")
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("expected a timeout error, got %v", err)
		}
	})

	t.Run("does not retry a non-transient error", func(t *testing.T) {
		w := &fakeWaiter{results: []waitResult{
			{err: status.Error(codes.PermissionDenied, "nope")},
			{op: succeeded(t)},
		}}

		_, err := waitForOperation(context.Background(), w, running(), time.Minute, "creation of machine m")
		if err == nil {
			t.Fatal("expected PermissionDenied to fail the wait")
		}
		if w.calls != 1 {
			t.Fatalf("expected to stop after the first poll, got %d", w.calls)
		}
	})
}
