package cbws

import (
	"context"
	"fmt"
	"log"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// waitRequestTimeout is how long the server is asked to block on a single
// WaitOperation call.
//
// It has to stay comfortably below the per-RPC deadline, which we do not
// control: CBWS publishes gRPC service config over DNS, and the TXT record at
// _grpc_config.compute.cbws.cloud sets a 30s timeout on
// google.longrunning.Operations. grpc-go applies that with
// context.WithTimeout, which only ever shortens a deadline, so a caller cannot
// ask for longer than 30s no matter what it puts on the context. Asking the
// server to block for five minutes therefore guaranteed a DEADLINE_EXCEEDED on
// any operation slower than 30s, and that code is not in the record's
// retryableStatusCodes.
const waitRequestTimeout = 20 * time.Second

// minPollInterval is the floor between two polls. WaitOperation is a long poll,
// so it normally blocks for waitRequestTimeout and this never applies; it only
// guards against a server that returns "not done" immediately, which would
// otherwise spin. Overridden in tests.
var minPollInterval = 2 * time.Second

// operationWaiter is the slice of longrunningpb.OperationsClient that polling
// needs, so any service's operations client can be passed in.
type operationWaiter interface {
	WaitOperation(ctx context.Context, in *longrunningpb.WaitOperationRequest, opts ...grpc.CallOption) (*longrunningpb.Operation, error)
}

// waitForOperation polls op until it reports Done, the budget expires or ctx is
// cancelled, and returns the completed operation.
//
// Each poll asks the server to block for waitRequestTimeout. A poll that comes
// back DEADLINE_EXCEEDED means only that the operation had not finished within
// that window, so it is treated as "not done yet" rather than as a failure;
// the overall budget is what bounds the wait.
func waitForOperation(ctx context.Context, client operationWaiter, op *longrunningpb.Operation, budget time.Duration, description string) (*longrunningpb.Operation, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	started := time.Now()
	waitOperation := op

	for !waitOperation.Done {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("timed out after %s waiting for %s (operation %s): %w",
				time.Since(started).Truncate(time.Second), description, op.Name, err)
		}

		log.Printf("[DEBUG] Waiting for %s, operation %s, %s elapsed",
			description, op.Name, time.Since(started).Truncate(time.Second))

		polledAt := time.Now()
		next, err := client.WaitOperation(ctx, &longrunningpb.WaitOperationRequest{
			Name:    op.Name,
			Timeout: durationpb.New(waitRequestTimeout),
		})

		// A poll that returns straight away would otherwise spin the loop.
		if pause := minPollInterval - time.Since(polledAt); pause > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(pause):
			}
		}

		if err != nil {
			// The per-call deadline elapsing just means the operation is still
			// running. Only give up once the overall budget is gone, which the
			// check at the top of the loop handles. A poll is usually in flight
			// when the budget runs out, so its DEADLINE_EXCEEDED goes to that
			// check as well, which is what reports the wait as timed out.
			if status.Code(err) == codes.DeadlineExceeded {
				continue
			}

			return nil, fmt.Errorf("error while waiting for %s (operation %s): %w", description, op.Name, err)
		}

		waitOperation = next
	}

	log.Printf("[DEBUG] Finished %s, operation %s took %s",
		description, op.Name, time.Since(started).Truncate(time.Second))

	if result, ok := waitOperation.Result.(*longrunningpb.Operation_Error); ok {
		// Wrapped, not formatted. %s on the proto renders the whole status as
		// protobuf debug text, and hands back a plain error that status.FromError
		// cannot resolve, so diagnosticsFromError skips the renderer and prints
		// that dump at the practitioner. Wrapping keeps the status reachable
		// through errors.As, which is what the renderer looks for.
		//
		// This is the path that matters most for it: every mutating CBWS call is
		// an operation, so a machine that would not build reports here, and that
		// is exactly where a service has something structured to say.
		return nil, fmt.Errorf("error while %s (operation %s): %w",
			description, op.Name, status.ErrorProto(result.Error))
	}

	return waitOperation, nil
}
