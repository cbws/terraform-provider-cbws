package cbws

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestCreateErrorKeepsStateWhenIdIsSet pins the SDK behaviour that
// resourceComputeMachineCreate depends on: a create that fails *after* calling
// d.SetId still has its state recorded, while one that fails without an ID is
// discarded entirely.
//
// That is the whole reason the machine resource sets its ID before waiting on the
// long-running operation rather than after. If a future SDK bump changed this,
// the reordering would silently stop protecting anything and a failed wait would
// go back to orphaning a built machine, so it is worth a test rather than a
// comment.
func TestCreateErrorKeepsStateWhenIdIsSet(t *testing.T) {
	resourceWithFailingCreate := func(setID bool) *schema.Resource {
		return &schema.Resource{
			Schema: map[string]*schema.Schema{
				"thing": {Type: schema.TypeString, Optional: true},
			},
			CreateContext: withDiag(func(_ context.Context, d *schema.ResourceData, _ interface{}) error {
				if setID {
					// Stands in for "the API call succeeded, the remote object
					// exists"; the error below stands in for the LRO wait failing.
					d.SetId("projects/p/machines/m")
				}

				return errTestWaitFailed
			}),
			DeleteContext: withDiag(func(_ context.Context, d *schema.ResourceData, _ interface{}) error {
				d.SetId("")

				return nil
			}),
		}
	}

	apply := func(t *testing.T, r *schema.Resource) *terraform.InstanceState {
		t.Helper()

		config := terraform.NewResourceConfigRaw(map[string]interface{}{"thing": "value"})
		diff, err := r.Diff(context.Background(), nil, config, nil)
		if err != nil {
			t.Fatalf("diff: %v", err)
		}

		state, diags := r.Apply(context.Background(), nil, diff, nil)
		if !diags.HasError() {
			t.Fatal("expected the create to report an error")
		}

		return state
	}

	t.Run("id set: the resource is recorded despite the error", func(t *testing.T) {
		state := apply(t, resourceWithFailingCreate(true))

		if state == nil {
			t.Fatal("state was discarded, so a created machine would be orphaned")
		}
		if state.ID != "projects/p/machines/m" {
			t.Fatalf("expected the ID to survive, got %q", state.ID)
		}
	})

	t.Run("no id: the resource is discarded", func(t *testing.T) {
		state := apply(t, resourceWithFailingCreate(false))

		if state != nil && state.ID != "" {
			t.Fatalf("expected no state without an ID, got ID %q", state.ID)
		}
	})
}

// errTestWaitFailed stands in for an error from waitForOperation.
var errTestWaitFailed = errors.New("the long-running operation did not complete")

// TestIsNotFound covers the classification the deletes branch on. The wrapped
// case is the one worth pinning: gRPC errors reach a CRUD function through client
// wrappers that may add context, and status.Code only sees through that because
// status.FromError resolves the status with errors.As.
func TestIsNotFound(t *testing.T) {
	notFound := status.Error(codes.NotFound,
		"Machine name tf-test-1 does not exist in project marlinc-terraform-test.")

	cases := map[string]struct {
		err  error
		want bool
	}{
		"not found":                               {err: notFound, want: true},
		"not found, wrapped":                      {err: fmt.Errorf("error deleting machine: %w", notFound), want: true},
		"failed precondition":                     {err: status.Error(codes.FailedPrecondition, "in use"), want: false},
		"permission denied":                       {err: status.Error(codes.PermissionDenied, "nope"), want: false},
		"internal, as IAM reports a missing role": {err: status.Error(codes.Internal, "could not get role"), want: false},
		"an error with no status":                 {err: errTestWaitFailed, want: false},
		"nil":                                     {err: nil, want: false},
	}

	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			if got := isNotFound(tc.err); got != tc.want {
				t.Errorf("isNotFound(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}
