package cbws

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"
)

func TestWithIdempotencyKey(t *testing.T) {
	t.Run("mints a UUID on a bare context", func(t *testing.T) {
		key := idempotencyKey(withIdempotencyKey(context.Background()))

		if key == "" {
			t.Fatal("no Idempotency-Key was attached")
		}
		// Compute rejects anything that does not parse as a UUID, and uses
		// uuid.Nil as its "absent" value.
		parsed, err := uuid.Parse(key)
		if err != nil {
			t.Fatalf("key %q does not parse as a UUID: %v", key, err)
		}
		if parsed == uuid.Nil {
			t.Fatal("key is the nil UUID, which the service rejects")
		}
	})

	t.Run("keeps the existing key on a second call", func(t *testing.T) {
		first := withIdempotencyKey(context.Background())
		second := withIdempotencyKey(first)

		if got, want := idempotencyKey(second), idempotencyKey(first); got != want {
			t.Fatalf("key changed on the second call: got %q, want %q", got, want)
		}

		// A repeat must not append a second value either: readers take the
		// first, so an appended key would be sent and silently ignored.
		md, _ := metadata.FromOutgoingContext(second)
		if values := md.Get(idempotencyKeyHeader); len(values) != 1 {
			t.Fatalf("expected exactly one Idempotency-Key, got %d: %v", len(values), values)
		}
	})

	t.Run("mints a distinct key per logical operation", func(t *testing.T) {
		one := idempotencyKey(withIdempotencyKey(context.Background()))
		two := idempotencyKey(withIdempotencyKey(context.Background()))

		if one == two {
			t.Fatalf("two operations share key %q; the service would return the first one's operation", one)
		}
	})

	t.Run("respects a key already set by the caller", func(t *testing.T) {
		want := uuid.NewString()
		ctx := metadata.AppendToOutgoingContext(context.Background(), idempotencyKeyHeader, want)

		if got := idempotencyKey(withIdempotencyKey(ctx)); got != want {
			t.Fatalf("overwrote the caller's key: got %q, want %q", got, want)
		}
	})
}

func TestIdempotencyKey(t *testing.T) {
	t.Run("empty without outgoing metadata", func(t *testing.T) {
		if got := idempotencyKey(context.Background()); got != "" {
			t.Fatalf("expected no key, got %q", got)
		}
	})

	t.Run("empty when other metadata is present", func(t *testing.T) {
		ctx := metadata.AppendToOutgoingContext(context.Background(), "X-Cloudbear-Principal-Id", "irrelevant")

		if got := idempotencyKey(ctx); got != "" {
			t.Fatalf("expected no key, got %q", got)
		}
	})
}
