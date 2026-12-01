package cbws

import (
	"context"
	"testing"

	option2 "go.cbws.cloud/sdk/option"
)

// clientOptions is the only place every client is built, which is the whole
// reason the interceptor lives there: a dial option that does not reach
// DialSettings means no client logs anything at all.
func TestClientOptions_carriesTheLoggingInterceptor(t *testing.T) {
	var ds option2.DialSettings
	for _, o := range (&Config{}).clientOptions("") {
		o.Apply(&ds)
	}

	if len(ds.GRPCDialOpts) != 1 {
		t.Errorf("GRPCDialOpts: got %d, want the one chained unary interceptor",
			len(ds.GRPCDialOpts))
	}
}

// The sink mutates the field map in place, which is what makes it testable:
// tflog itself is a no-op here, because a bare context carries no logger.
func TestLogGRPCCall_addsIdempotencyKey(t *testing.T) {
	ctx := withIdempotencyKey(context.Background())

	fields := map[string]any{}
	logGRPCCall(ctx, fields, nil)

	got, ok := fields[fieldIdempotencyKey]
	if !ok {
		t.Fatalf("%s is missing; a compute mutation could not be joined to the "+
			"service's own log line for the same call", fieldIdempotencyKey)
	}
	if got != idempotencyKey(ctx) {
		t.Errorf("%s = %v, want the key on the outgoing context %q",
			fieldIdempotencyKey, got, idempotencyKey(ctx))
	}
}

// Absence is meaningful: only compute mutations carry a key, so the field must
// not appear as an empty string on every other call.
func TestLogGRPCCall_omitsAbsentIdempotencyKey(t *testing.T) {
	fields := map[string]any{}
	logGRPCCall(context.Background(), fields, nil)

	if got, ok := fields[fieldIdempotencyKey]; ok {
		t.Errorf("%s = %q, want it absent when the call carried no key",
			fieldIdempotencyKey, got)
	}
}
