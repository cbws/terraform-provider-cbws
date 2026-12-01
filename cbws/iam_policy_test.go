package cbws

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// fakePolicyUpdater stands in for a service holding one policy. It clones on
// the way out and on the way in, as a real server does, so a test that mutates
// what it read cannot accidentally mutate what the server holds and hide a bug
// in the cycle.
type fakePolicyUpdater struct {
	mu sync.Mutex

	key    string
	policy *policypb.Policy

	gets int
	sets []*policypb.Policy

	// getErr and setErr fail the nth call, counting from one, so a test can
	// say "the first write is aborted" without reaching for a channel.
	getErr func(call int) error
	setErr func(call int) error

	// afterSet runs with the lock held once a write has landed, standing in
	// for another writer that gets in afterwards.
	afterSet func(f *fakePolicyUpdater)

	// delay is slept in GetPolicy, to widen the window between the read and
	// the write that the mutex exists to close.
	delay time.Duration
}

func (f *fakePolicyUpdater) GetPolicy(_ context.Context) (*policypb.Policy, error) {
	f.mu.Lock()
	f.gets++
	call := f.gets
	getErr := f.getErr
	policy := proto.Clone(f.policy).(*policypb.Policy)
	f.mu.Unlock()

	if getErr != nil {
		if err := getErr(call); err != nil {
			return nil, err
		}
	}

	time.Sleep(f.delay)

	return policy, nil
}

func (f *fakePolicyUpdater) SetPolicy(_ context.Context, policy *policypb.Policy) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sets = append(f.sets, proto.Clone(policy).(*policypb.Policy))

	if f.setErr != nil {
		if err := f.setErr(len(f.sets)); err != nil {
			return err
		}
	}

	f.policy = proto.Clone(policy).(*policypb.Policy)

	if f.afterSet != nil {
		f.afterSet(f)
	}

	return nil
}

func (f *fakePolicyUpdater) MutexKey() string { return f.key }

func (f *fakePolicyUpdater) DescribeResource() string { return fmt.Sprintf("project %q", f.key) }

func (f *fakePolicyUpdater) stored() *policypb.Policy {
	f.mu.Lock()
	defer f.mu.Unlock()

	return proto.Clone(f.policy).(*policypb.Policy)
}

func (f *fakePolicyUpdater) counts() (gets, sets int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.gets, len(f.sets)
}

// shortenPolicyWriteTimeout keeps the tests that deliberately exhaust the retry
// budget from taking the production 30 seconds.
func shortenPolicyWriteTimeout(t *testing.T, d time.Duration) {
	t.Helper()

	previous := policyWriteTimeout
	policyWriteTimeout = d
	t.Cleanup(func() { policyWriteTimeout = previous })
}

func TestModifyPolicyWritesTheChange(t *testing.T) {
	updater := &fakePolicyUpdater{key: "writes-the-change", policy: policyWith()}

	result, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	})
	if err != nil {
		t.Fatalf("modifyPolicy: %v", err)
	}

	gets, sets := updater.counts()
	if sets != 1 {
		t.Errorf("got %d writes, want exactly one", sets)
	}
	// Read, then read back afterwards to confirm the change survived.
	if gets != 2 {
		t.Errorf("got %d reads, want the write followed by a read-back", gets)
	}

	// What comes back has to be what the server holds, not what this call
	// asked for; otherwise a server that normalises the policy would be
	// reported to Terraform as having agreed to something it did not.
	if !proto.Equal(result, updater.stored()) {
		t.Errorf("got %v, want the policy the server now holds (%v)", result, updater.stored())
	}
}

// A resource whose change is already applied must not write at all. This is
// what keeps a refresh, or a second apply of an unchanged configuration, from
// rewriting a policy and so from racing anything.
func TestModifyPolicyWritesNothingWhenAlreadyApplied(t *testing.T) {
	updater := &fakePolicyUpdater{
		key:    "already-applied",
		policy: policyWith(binding("roles/owner", "", "user:someone@example.com")),
	}

	if _, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	}); err != nil {
		t.Fatalf("modifyPolicy: %v", err)
	}

	gets, sets := updater.counts()
	if sets != 0 {
		t.Errorf("got %d writes, want none", sets)
	}
	if gets != 1 {
		t.Errorf("got %d reads, want one", gets)
	}
}

// The etag the server hands out has to travel back with the policy. IAM
// compares it, so this is the difference between a compare-and-swap and a blind
// overwrite: an updater that rebuilt the request from the bindings alone would
// drop it, the write would still succeed, and every guarantee against a second
// writer would be gone with no symptom to notice.
func TestModifyPolicyRoundTripsTheEtag(t *testing.T) {
	updater := &fakePolicyUpdater{
		key:    "etag",
		policy: &policypb.Policy{Etag: []byte("version-1")},
	}

	if _, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	}); err != nil {
		t.Fatalf("modifyPolicy: %v", err)
	}

	if got := string(updater.sets[0].GetEtag()); got != "version-1" {
		t.Errorf("got etag %q on the write, want the one the read returned", got)
	}
}

// ABORTED is what IAM reports when the etag no longer matches, which is the
// normal outcome of two writers racing. Re-reading and re-applying is the whole
// answer to it, and the cycle already does that, so the retry needs no more
// than the classification.
func TestModifyPolicyRetriesOnAborted(t *testing.T) {
	shortenPolicyWriteTimeout(t, 5*time.Second)

	updater := &fakePolicyUpdater{
		key:    "aborted",
		policy: policyWith(),
		setErr: func(call int) error {
			if call == 1 {
				return status.Error(codes.Aborted, "etag mismatch")
			}

			return nil
		},
	}

	if _, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	}); err != nil {
		t.Fatalf("modifyPolicy: %v", err)
	}

	if _, sets := updater.counts(); sets != 2 {
		t.Errorf("got %d writes, want the aborted one and its retry", sets)
	}
	if got := updater.stored().GetBindings(); len(got) != 1 {
		t.Errorf("got %v, want the change applied by the retry", got)
	}
}

// A refusal says something about the request, not about the moment. Retrying it
// for thirty seconds would turn a clear error into a slow one.
func TestModifyPolicyDoesNotRetryARefusal(t *testing.T) {
	shortenPolicyWriteTimeout(t, 5*time.Second)

	updater := &fakePolicyUpdater{
		key:    "refused",
		policy: policyWith(),
		setErr: func(int) error {
			return status.Error(codes.PermissionDenied, "iam.policies.set denied")
		},
	}

	started := time.Now()
	_, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	})

	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("got %v, want the refusal passed through unchanged", err)
	}
	if _, sets := updater.counts(); sets != 1 {
		t.Errorf("got %d writes, want exactly one", sets)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("took %s, want the refusal reported immediately", elapsed)
	}
}

// A write that is accepted and then does not hold is what the read-back exists
// for. The etag turns most of those into an ABORTED on the write itself, but
// not a write that had no etag to send, which is what a resource carrying no
// policy yet looks like. There the exchange reports nothing at all, and the
// read-back is the difference between saying what happened and reporting
// success on a change that is not there.
func TestModifyPolicyReportsALostWrite(t *testing.T) {
	shortenPolicyWriteTimeout(t, 1200*time.Millisecond)

	original := policyWith(binding("roles/viewer", "", "group:tech@example.com"))

	updater := &fakePolicyUpdater{
		key:    "clobbered",
		policy: proto.Clone(original).(*policypb.Policy),
		// Another writer overwrites the policy immediately after every
		// write, which is what an etag-less write leaves room for.
		afterSet: func(f *fakePolicyUpdater) {
			f.policy = proto.Clone(original).(*policypb.Policy)
		},
	}

	_, err := modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
		return addMember(policy, "roles/owner", nil, "user:someone@example.com")
	})
	if err == nil {
		t.Fatal("got no error, want the lost write reported")
	}
	for _, want := range []string{"lost", "overwriting", `project "clobbered"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message does not mention %q:\n%s", want, err.Error())
		}
	}

	if _, sets := updater.counts(); sets < 2 {
		t.Errorf("got %d writes, want the cycle to have tried again", sets)
	}
}

// Several _member resources in one configuration all target the same policy,
// and the plugin applies them concurrently. The mutex is what makes that
// correct: without it each goroutine reads before the others write and the
// last write wins, losing every other grant.
//
// The delay in the fake widens that window so the test is a real exercise of
// the lock rather than a coincidence of scheduling.
func TestModifyPolicySerialisesConcurrentChanges(t *testing.T) {
	updater := &fakePolicyUpdater{
		key:    "concurrent",
		policy: policyWith(),
		delay:  5 * time.Millisecond,
	}

	const members = 8

	var wg sync.WaitGroup
	errs := make([]error, members)

	for i := range members {
		wg.Add(1)
		go func() {
			defer wg.Done()

			member := fmt.Sprintf("user:someone-%d@example.com", i)
			_, errs[i] = modifyPolicy(context.Background(), updater, func(policy *policypb.Policy) (bool, error) {
				return addMember(policy, "roles/owner", nil, member)
			})
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("modifyPolicy for member %d: %v", i, err)
		}
	}

	bindings := updater.stored().GetBindings()
	if len(bindings) != 1 {
		t.Fatalf("got %v, want a single roles/owner binding", bindings)
	}
	if got := len(bindings[0].GetMembers()); got != members {
		t.Errorf("got %d members, want all %d grants to have survived", got, members)
	}
}

// Two policies are not each other's problem. A lock covering every policy at
// once would serialise a configuration that touches many projects for no
// reason.
func TestMutexKVDoesNotBlockOtherKeys(t *testing.T) {
	kv := newMutexKV()

	kv.Lock("first")
	defer kv.Unlock("first")

	done := make(chan struct{})
	go func() {
		kv.Lock("second")
		kv.Unlock("second")
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("locking a second key blocked on the first")
	}
}

func TestMutexKVSerialisesTheSameKey(t *testing.T) {
	kv := newMutexKV()

	kv.Lock("shared")

	entered := make(chan struct{})
	go func() {
		kv.Lock("shared")
		close(entered)
		kv.Unlock("shared")
	}()

	select {
	case <-entered:
		t.Fatal("the same key was locked twice at once")
	case <-time.After(50 * time.Millisecond):
	}

	kv.Unlock("shared")

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter never acquired the lock after it was released")
	}
}
