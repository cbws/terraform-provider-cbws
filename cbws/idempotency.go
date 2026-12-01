package cbws

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"
)

// idempotencyKeyHeader is the gRPC metadata key the platform's idempotency
// contract uses. It travels as a header rather than a request field, so it is
// attached to the outgoing context and never to the protobuf message.
//
// See CORE_PLATFORM_DESIGN.md section 6.2: the client generates a UUID, the
// service adopts it as the ID of the long-running operation it creates, and a
// repeat carrying the same key returns that existing operation instead of
// starting a second one.
const idempotencyKeyHeader = "Idempotency-Key"

// withIdempotencyKey returns a context carrying an Idempotency-Key for one
// logical operation, minting a fresh UUID the first time it is called.
//
// Calling it again on a context that already carries a key is a no-op, and that
// is the point. The key identifies the operation, not the attempt, so every
// retry of the same logical operation has to send the same value or the service
// treats it as new work. Making the helper itself idempotent means a retry
// wrapper can sit anywhere above the call site — around the whole CRUD function
// or around a single RPC — without having to know whether the key was minted
// yet.
//
// It also avoids a quieter failure. metadata.AppendToOutgoingContext appends, so
// a second call would put two values under the same header and the reader takes
// the first. The second key would be sent and silently ignored.
//
// # The services that act on it
//
// These services the provider talks to act on the key:
//
//   - compute looks the key up as an operation ID before doing any work, and
//     rejects a mutating call that arrives without one.
//   - vpc requires it on every mutating RPC, answering InvalidArgument when the
//     header is absent, and resolves a repeated key to the operation the first
//     call started before touching anything, for VPCs, private networks and
//     subnets alike.
//   - k8s adopts it as the id of the operation it records and answers a repeat
//     with that operation rather than proposing the change again. A node pool
//     mutation without one is accepted and gets a key of the service's own; a
//     cluster create or delete without one is refused.
//   - registry adopts it as the id of the operation a repository change
//     returns, and answers a repeat of the same change on the same repository
//     with that operation. A key reused for another change is refused.
//
// IAM and service-management only record it as a log field, and projects and
// accounts ignore it entirely, so sending it there would suggest a guarantee
// that does not exist. Extend this to another resource when the service behind
// it actually deduplicates on the key.
//
// # Not stable across applies
//
// The key is minted per invocation of a CRUD function and lost when that
// function returns, so it deduplicates retries within one apply and not a
// re-apply after a failed one. Resuming an operation started by a previous
// apply needs the key persisted in state, which in turn needs the resource ID
// written before the operation is awaited; that is part of the retry work
// rather than this helper.
func withIdempotencyKey(ctx context.Context) context.Context {
	if idempotencyKey(ctx) != "" {
		return ctx
	}

	return metadata.AppendToOutgoingContext(ctx, idempotencyKeyHeader, uuid.NewString())
}

// idempotencyKey returns the Idempotency-Key on the outgoing context, or the
// empty string when there is none. Where a header carries several values the
// first wins, matching what the services read.
func idempotencyKey(ctx context.Context) string {
	md, ok := metadata.FromOutgoingContext(ctx)
	if !ok {
		return ""
	}

	values := md.Get(idempotencyKeyHeader)
	if len(values) == 0 {
		return ""
	}

	return values[0]
}
