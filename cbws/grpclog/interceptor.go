// Package grpclog records one log line per outgoing unary gRPC call.
//
// The provider used to log almost nothing: outside cbws_compute_machine no
// resource recorded the calls it made, and the LRO loop's only line said it was
// still waiting, so a TF_LOG run could not tell healthy waiting from stuck.
// Per-resource logging drifts the moment a resource is added, so this sits on
// the connection instead and covers every client at once.
//
// It deliberately holds no Terraform types. The caller supplies the sink, so
// cbws-cli, which has the same gap, or go-cbws can adopt it unchanged.
package grpclog

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// Field names for the structured output.
//
// These name what the interceptor itself measures. The field that matters for
// joining a provider line to a service's own line for the same call is
// idempotency_key, which the sink adds, because the header it comes from is a
// platform concept this package does not need to know about.
const (
	FieldMethod         = "method"
	FieldDurationMillis = "duration_ms"
	FieldCode           = "code"
)

// LogFunc receives one finished call.
//
// err is the call's error and is nil on success, so the sink decides the level:
// a failed RPC is not automatically noteworthy, since a DEADLINE_EXCEEDED from
// an LRO poll is how the platform says "not done yet".
//
// ctx is the call's context. Passing it is what lets a sink add request-scoped
// values of its own, which is how the provider logs the Idempotency-Key without
// this package having to know the header exists.
//
// fields is freshly allocated per call, so a sink may add to it.
type LogFunc func(ctx context.Context, fields map[string]any, err error)

// UnaryClientInterceptor returns an interceptor handing one record per call to
// log. A nil log makes it a pass-through, so a caller can wire it
// unconditionally and decide later whether to log.
func UnaryClientInterceptor(log LogFunc) grpc.UnaryClientInterceptor {
	return func(
		ctx context.Context,
		method string,
		req, reply any,
		cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker,
		opts ...grpc.CallOption,
	) error {
		if log == nil {
			return invoker(ctx, method, req, reply, cc, opts...)
		}

		start := time.Now()
		err := invoker(ctx, method, req, reply, cc, opts...)

		// status.Code answers OK for a nil error and Unknown for an error that
		// carries no status, so the field is always populated.
		log(ctx, map[string]any{
			FieldMethod:         method,
			FieldDurationMillis: time.Since(start).Milliseconds(),
			FieldCode:           status.Code(err).String(),
		}, err)

		return err
	}
}
