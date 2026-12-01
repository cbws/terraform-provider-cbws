package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestProjectPolicyID pins the ID format, which the importer parses back apart
// and which Read depends on to recover the project.
func TestProjectPolicyID(t *testing.T) {
	if got, want := projectPolicyID("my-project"), "projects/my-project"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	project, err := parseProjectPolicyID("projects/my-project")
	if err != nil {
		t.Fatalf("parseProjectPolicyID: %v", err)
	}
	if project != "my-project" {
		t.Errorf("got %q, want my-project", project)
	}
}

func TestParseProjectPolicyIDRejectsOtherShapes(t *testing.T) {
	rejected := map[string]string{
		"too many segments":     "projects/my-project/policy",
		"wrong first segment":   "project/my-project",
		"a bare project name":   "my-project",
		"no project":            "projects/",
		"empty":                 "",
		"machine resource name": "projects/my-project/machines/web-01",
	}

	for label, id := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, err := parseProjectPolicyID(id); err == nil {
				t.Fatalf("expected %q to be rejected", id)
			} else {
				if got := status.Code(err); got != codes.InvalidArgument {
					t.Errorf("expected InvalidArgument for %q, got %s", id, got)
				}
				if !strings.Contains(err.Error(), "projects/{project}") {
					t.Errorf("error should state the expected format, got: %v", err)
				}
			}
		})
	}
}

// The importer rejects a malformed ID before reaching any API call, so the
// mistake is reported as what it is rather than as a failed request.
func TestResourceProjectIAMPolicyImportStateIDValidation(t *testing.T) {
	resource := resourceProjectIAMPolicy()

	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})
	d.SetId("my-project")

	// meta is nil on purpose: a valid shape would go on to call Read and
	// dereference it, so reaching a panic would itself be the failure.
	if _, err := resource.Importer.StateContext(context.Background(), d, nil); err == nil {
		t.Fatal("expected a bare project name to be rejected")
	}
}

// Every updater aimed at one project's policy has to take the same lock,
// including the sliced resources still to come and a future cbws_iam_policy
// reaching the same project over the backchannel. Keying on the policy rather
// than on the resource type is what makes that hold.
func TestProjectPolicyUpdaterKeysOnThePolicy(t *testing.T) {
	first := newProjectPolicyUpdater(&Config{}, "my-project")
	second := newProjectPolicyUpdater(&Config{Project: "unrelated"}, "my-project")
	other := newProjectPolicyUpdater(&Config{}, "other-project")

	if first.MutexKey() != second.MutexKey() {
		t.Errorf("two updaters for one project disagree: %q and %q", first.MutexKey(), second.MutexKey())
	}
	if first.MutexKey() == other.MutexKey() {
		t.Errorf("two projects share the key %q, so they would serialise on each other", first.MutexKey())
	}
	if !strings.Contains(first.DescribeResource(), "my-project") {
		t.Errorf("got %q, want the project named for error messages", first.DescribeResource())
	}
}

// The configuration goes to the API and comes back through the same pair of
// functions on every refresh, so anything they disagree about is a permanent
// diff.
func TestPolicyBindingsRoundTripThroughTheSchema(t *testing.T) {
	declared := []interface{}{
		map[string]interface{}{
			"role":        "roles/owner",
			"description": "Owner access for project creator",
			"members":     []interface{}{"user:someone@example.com", "group:tech@example.com"},
		},
		map[string]interface{}{
			"role":        "roles/tech-support",
			"description": "",
			"members":     []interface{}{"group:tech@example.com"},
		},
	}

	resource := resourceProjectIAMPolicy()
	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{"binding": declared})

	bindings := expandPolicyBindings(d.Get("binding"))
	if len(bindings) != 2 {
		t.Fatalf("got %d bindings, want 2", len(bindings))
	}

	if err := d.Set("binding", flattenPolicyBindings(bindings)); err != nil {
		t.Fatalf("set binding: %v", err)
	}

	// The comparison is the binding algebra's own, which is what the plan
	// effectively asks: a policy is unchanged when it says the same thing.
	if changed, err := setPolicyBindings(&policypb.Policy{Bindings: bindings}, expandPolicyBindings(d.Get("binding"))); err != nil || changed {
		t.Errorf("round trip reported changed=%v err=%v, want no change", changed, err)
	}
}

// A duplicated role is the case the sliced tiers refuse and this one exists to
// handle, so it has to survive the schema as two bindings rather than collapse
// into one.
func TestPolicyBindingsKeepDuplicateRoles(t *testing.T) {
	bindings := []*policypb.Binding{
		{Role: "roles/owner", Description: "first", Members: []string{"user:someone@example.com"}},
		{Role: "roles/owner", Description: "second", Members: []string{"group:tech@example.com"}},
	}

	resource := resourceProjectIAMPolicy()
	d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{})

	if err := d.Set("binding", flattenPolicyBindings(bindings)); err != nil {
		t.Fatalf("set binding: %v", err)
	}

	if got := len(expandPolicyBindings(d.Get("binding"))); got != 2 {
		t.Fatalf("got %d bindings, want both kept", got)
	}
}

// Two bindings that differ only in the order of their members are one binding,
// which is what keeps the set from diffing on whatever order IAM returns.
func TestPolicyBindingSetIgnoresMemberOrder(t *testing.T) {
	resource := resourceProjectIAMPolicy()
	set := schema.NewSet(schema.HashResource(resource.Schema["binding"].Elem.(*schema.Resource)), nil)

	set.Add(map[string]interface{}{
		"role":        "roles/owner",
		"description": "",
		"members":     schema.NewSet(schema.HashString, []interface{}{"user:someone@example.com", "group:tech@example.com"}),
	})
	set.Add(map[string]interface{}{
		"role":        "roles/owner",
		"description": "",
		"members":     schema.NewSet(schema.HashString, []interface{}{"group:tech@example.com", "user:someone@example.com"}),
	})

	if got := set.Len(); got != 1 {
		t.Errorf("got %d elements, want the reordered members to hash the same", got)
	}
}

// The schema is what the generated documentation is made from, and the warnings
// this resource carries are the whole reason it is safe to offer: it replaces a
// policy wholesale and its destroy removes every binding.
func TestResourceProjectIAMPolicyDocumentsWhatItReplaces(t *testing.T) {
	resource := resourceProjectIAMPolicy()

	for _, want := range []string{"authoritative", "replaces", "destroying"} {
		if !strings.Contains(strings.ToLower(resource.Description), want) {
			t.Errorf("the description does not mention %q:\n%s", want, resource.Description)
		}
	}

	if resource.Schema["binding"].MinItems != 1 {
		t.Error("binding should require at least one element, so an empty policy is a destroy rather than an apply")
	}

	members := resource.Schema["binding"].Elem.(*schema.Resource).Schema["members"]
	if members.MinItems != 1 {
		t.Error("members should require at least one element, because the API rejects a binding with none")
	}
}
