package cbws

import (
	"context"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// fieldIdempotencyKey is the log field name for the Idempotency-Key. It matches
// service-toolbox/interceptors/zerolog_interceptor.go, which puts the same
// header on the server's log context under this name, so a provider line and the
// service's line for one call join on it.
const fieldIdempotencyKey = "idempotency_key"

// logGRPCCall is the sink handed to grpclog.UnaryClientInterceptor. It writes
// every outgoing call to Terraform's log output: DEBUG when the call succeeded,
// ERROR when it did not.
//
// It adds the Idempotency-Key when the call carried one. Only compute mutations
// do, so the field's absence is meaningful rather than missing information; see
// withIdempotencyKey for why it is not attached everywhere.
//
// # Which calls this actually logs
//
// tflog writes to the logger the SDK puts on the request context, and is a
// deliberate no-op when the context has no logger rather than an error. So calls
// made on a bare context log nothing: the sweepers, and the client construction
// in LoadAndValidate itself. Everything reached from a CRUD function logs,
// because those contexts come from the SDK. Reading any of it needs TF_LOG set.
func logGRPCCall(ctx context.Context, fields map[string]any, err error) {
	if key := idempotencyKey(ctx); key != "" {
		fields[fieldIdempotencyKey] = key
	}

	if err != nil {
		tflog.Error(ctx, "outgoing gRPC call failed", fields)

		return
	}

	tflog.Debug(ctx, "outgoing gRPC call", fields)
}
