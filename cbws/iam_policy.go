package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// The read-modify-write cycle every IAM resource in this provider shares.
//
// CBWS spells policy access as the getPolicy/setPolicy mixin rather than as
// RPCs belonging to one service, so the same pair of calls over the same
// cbws.iam.policy.v1alpha1 messages appears on Projects, on IAM and on the IAM
// backchannel. SetPolicy takes the whole policy rather than a patch, so every
// resource that changes part of a policy has to read it, edit it and write it
// back, and only the two ends differ: which policy is meant, and what to change
// about it. A resource supplies the first as a policyUpdater and the second as
// a policyModifier, and the cycle itself is written once here.
//
// The whole-policy resources do not read first and so do not need any of this
// beyond the mutex; the sliced _binding and _member resources are
// read-modify-write by construction and need all of it.

// policyMutex serialises read-modify-write cycles, one key per policy.
//
// It is package-level rather than a field on Config on purpose. LoadAndValidate
// runs more than once per operation, so Config is not a single shared instance
// and a mutex hanging off it would fail to serialise exactly the resources it
// exists to serialise. terraform-provider-google makes the same choice, for the
// same reason.
//
// It is not the whole of concurrency control and was never meant to be. It
// covers what happens inside one provider process, where several _member and
// _binding resources in one configuration would otherwise interleave their
// read-modify-write cycles. What it cannot see is a second Terraform state, a
// cbws-cli invocation or a human in the console, and that is the etag's job:
// IAM compares it, so a writer that lost the race gets
// ABORTED rather than silence, and classifyPolicyError sends the cycle back to
// a fresh read. The mutex remains worth having because it stops this process
// from generating those conflicts against itself.
var policyMutex = newMutexKV()

// policyWriteTimeout bounds one read-modify-write cycle including its retries,
// matching the 30 seconds terraform-provider-google allows for the same cycle.
// Losing the race repeatedly against a writer outside this state should give up
// and say so rather than hold the resource open for the whole apply.
//
// A variable rather than a constant so tests can shrink it; nothing changes it
// at runtime.
var policyWriteTimeout = 30 * time.Second

// policyUpdater reads and writes the policy of one concrete resource.
// Implementations are constructed per resource instance and carry the resource
// they refer to, which is why none of the methods takes a name.
type policyUpdater interface {
	// GetPolicy reads the policy as it currently stands. A resource that
	// carries no policy yet must come back as an empty policy rather than as
	// a NotFound, because that is what the first binding on it looks like.
	GetPolicy(ctx context.Context) (*policypb.Policy, error)

	// SetPolicy writes policy back in full. It must send the policy it was
	// given rather than rebuilding one from the bindings, because the etag
	// travels on that message: it is the etag GetPolicy returned, and sending
	// it is what makes the write a compare-and-swap instead of a blind
	// overwrite. An implementation that drops it silently gives up every
	// guarantee the cycle has against other writers.
	//
	// The server's response is discarded: modifyPolicy reads the policy back
	// separately, because a response only says what the server accepted, not
	// what survived.
	SetPolicy(ctx context.Context, policy *policypb.Policy) error

	// MutexKey identifies the policy for locking. Every updater aimed at the
	// same policy must return the same key, including across resource types
	// that reach that policy by different RPCs.
	MutexKey() string

	// DescribeResource names the resource in error messages, in whatever form
	// reads best in Terraform output, for example `project "example"`. It
	// need not be unique and need not be a resource name.
	DescribeResource() string
}

// policyModifier applies one resource's intent to a policy, in place, and
// reports whether it changed anything.
//
// It must be idempotent. modifyPolicy applies it to the policy it read, and
// then applies it again to the policy it reads back after writing, where a
// second report of "changed" is the only available evidence that the write did
// not survive. Reporting no change is not an error: it is how a resource that
// is already applied writes nothing at all.
type policyModifier func(policy *policypb.Policy) (changed bool, err error)

// modifyPolicy runs the read-modify-write cycle for one change and returns the
// policy as it stands afterwards.
//
// The cycle holds the mutex for the policy throughout, reads, applies modify,
// writes only if that changed something, and then reads back to confirm the
// change survived. Anything retryable, including losing the race, starts the
// whole cycle again from a fresh read, because the policy it applied its change
// to is by then out of date.
func modifyPolicy(ctx context.Context, updater policyUpdater, modify policyModifier) (*policypb.Policy, error) {
	key := updater.MutexKey()
	policyMutex.Lock(key)
	defer policyMutex.Unlock(key)

	var result *policypb.Policy

	err := retry.RetryContext(ctx, policyWriteTimeout, func() *retry.RetryError {
		current, err := updater.GetPolicy(ctx)
		if err != nil {
			return classifyPolicyError(err)
		}

		changed, err := modify(current)
		if err != nil {
			return retry.NonRetryableError(err)
		}
		if !changed {
			result = current

			return nil
		}

		if err := updater.SetPolicy(ctx, current); err != nil {
			return classifyPolicyError(err)
		}

		written, err := updater.GetPolicy(ctx)
		if err != nil {
			return classifyPolicyError(err)
		}

		// Applying the same change to what the server now holds has to be a
		// no-op. Anything else means the change is not there.
		//
		// The etag catches most of the ways that can happen, by refusing the
		// write outright, and this is what covers the rest: a policy that had
		// no etag to send, which is what a resource carrying no policy yet
		// looks like, and any future path where the write is accepted but
		// stored differently from what was sent. Neither reports an error, so
		// without reading back there would be nothing to notice.
		//
		// The modifier runs against a clone so that the policy handed back to
		// the caller is what the server holds rather than what this call
		// wanted it to hold.
		lost, err := modify(proto.Clone(written).(*policypb.Policy))
		if err != nil {
			return retry.NonRetryableError(err)
		}
		if lost {
			tflog.Warn(ctx, "IAM policy change did not survive, retrying", map[string]interface{}{
				"resource": updater.DescribeResource(),
			})

			return retry.RetryableError(fmt.Errorf("the IAM policy of %s does not carry this change after writing it, so the change was lost. The likely cause is another writer overwriting the policy in the moment between reading it and writing it back", updater.DescribeResource()))
		}

		result = written

		return nil
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

// classifyPolicyError decides whether a failed policy call is worth trying
// again.
//
// ABORTED is the etag conflict, reported when the policy moved between this
// cycle reading it and writing it back. It is the one error here that says
// "your request was fine, the world moved", and re-reading and re-applying is
// precisely the right response, which is what the cycle does. This is the whole
// mechanism that makes the provider safe against a second Terraform state,
// cbws-cli or a person in the console.
//
// UNAVAILABLE and DEADLINE_EXCEEDED are transport-level. They are safe to retry
// because SetPolicy writes a whole policy rather than applying a delta, so a
// repeat of a call that did in fact land is not a second change. Neither IAM
// nor Projects publishes a gRPC service config in DNS, unlike compute, so these
// retries do not stack on top of transport-level ones.
//
// Everything else, an invalid member, a role that does not exist, a refusal, is
// a statement about the request rather than about the moment, and will say the
// same thing on the next attempt.
func classifyPolicyError(err error) *retry.RetryError {
	switch status.Code(err) {
	case codes.Aborted, codes.Unavailable, codes.DeadlineExceeded:
		return retry.RetryableError(err)
	default:
		return retry.NonRetryableError(err)
	}
}
