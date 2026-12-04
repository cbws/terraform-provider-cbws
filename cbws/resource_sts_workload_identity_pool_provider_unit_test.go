package cbws

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	stspb "go.cbws.cloud/api/sts/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (f *fakeStsService) CreateWorkloadIdentityProvider(_ context.Context, in *stspb.CreateWorkloadIdentityProviderRequest) (*stspb.WorkloadIdentityProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetParent() + "/providers/" + in.GetWorkloadIdentityProviderId()
	if _, ok := f.providers[name]; ok {
		return nil, status.Errorf(codes.AlreadyExists, "%s already exists", name)
	}
	if _, ok := f.pools[in.GetParent()]; !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetParent())
	}

	p := proto.Clone(in.GetWorkloadIdentityProvider()).(*stspb.WorkloadIdentityProvider)
	p.Name = name
	p.State = stspb.WorkloadIdentityProvider_STATE_ACTIVE
	p.CreateTime = timestamppb.Now()
	p.UpdateTime = timestamppb.Now()
	f.providers[name] = p

	return proto.Clone(p).(*stspb.WorkloadIdentityProvider), nil
}

func (f *fakeStsService) GetWorkloadIdentityProvider(_ context.Context, in *stspb.GetWorkloadIdentityProviderRequest) (*stspb.WorkloadIdentityProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.providers[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}

	return proto.Clone(p).(*stspb.WorkloadIdentityProvider), nil
}

func (f *fakeStsService) UpdateWorkloadIdentityProvider(_ context.Context, in *stspb.UpdateWorkloadIdentityProviderRequest) (*stspb.WorkloadIdentityProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetWorkloadIdentityProvider().GetName()
	p, ok := f.providers[name]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", name)
	}

	update := in.GetWorkloadIdentityProvider()
	for _, path := range in.GetUpdateMask().GetPaths() {
		switch path {
		case "issuer_uri":
			p.IssuerUri = update.GetIssuerUri()
		case "allowed_audiences":
			p.AllowedAudiences = update.GetAllowedAudiences()
		case "attribute_mapping":
			p.AttributeMapping = update.GetAttributeMapping()
		case "attribute_condition":
			p.AttributeCondition = update.GetAttributeCondition()
		case "jwks_json":
			p.JwksJson = update.GetJwksJson()
		default:
			return nil, status.Errorf(codes.InvalidArgument, "%s cannot be updated", path)
		}
	}
	p.UpdateTime = timestamppb.Now()

	return proto.Clone(p).(*stspb.WorkloadIdentityProvider), nil
}

func (f *fakeStsService) DeleteWorkloadIdentityProvider(_ context.Context, in *stspb.DeleteWorkloadIdentityProviderRequest) (*stspb.WorkloadIdentityProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.providers[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	p.State = stspb.WorkloadIdentityProvider_STATE_DELETED
	p.DeleteTime = timestamppb.Now()

	return proto.Clone(p).(*stspb.WorkloadIdentityProvider), nil
}

func (f *fakeStsService) UndeleteWorkloadIdentityProvider(_ context.Context, in *stspb.UndeleteWorkloadIdentityProviderRequest) (*stspb.WorkloadIdentityProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p, ok := f.providers[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	p.State = stspb.WorkloadIdentityProvider_STATE_ACTIVE
	p.DeleteTime = nil

	return proto.Clone(p).(*stspb.WorkloadIdentityProvider), nil
}

const testWorkloadIdentityProvider = testWorkloadIdentityPool + "/providers/gitlab"

func rawProvider() map[string]interface{} {
	return map[string]interface{}{
		"pool":        testWorkloadIdentityPool,
		"provider_id": "gitlab",
		"issuer_uri":  "https://gitlab.com",
		"jwks_json":   `{"keys":[]}`,
		"attribute_mapping": []interface{}{
			map[string]interface{}{
				"subject": "assertion.sub",
			},
		},
	}
}

func TestWorkloadIdentityPoolProviderLifecycle(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}

	r := resourceStsWorkloadIdentityPoolProvider()
	raw := rawProvider()

	state := applyK8s(t, r, nil, raw, config)
	if state.ID != testWorkloadIdentityProvider {
		t.Fatalf("got ID %q, want %q", state.ID, testWorkloadIdentityProvider)
	}
	if got := state.Attributes["issuer_uri"]; got != "https://gitlab.com" {
		t.Errorf("issuer_uri after create = %q", got)
	}
	if got := state.Attributes["attribute_mapping.0.subject"]; got != "assertion.sub" {
		t.Errorf("attribute_mapping.0.subject after create = %q", got)
	}

	raw["issuer_uri"] = "https://gitlab.example.com"
	state = applyK8s(t, r, state, raw, config)
	if got := fake.providers[testWorkloadIdentityProvider].IssuerUri; got != "https://gitlab.example.com" {
		t.Errorf("issuer_uri after update = %q", got)
	}

	destroyK8s(t, r, state, config)
	if fake.providers[testWorkloadIdentityProvider].State != stspb.WorkloadIdentityProvider_STATE_DELETED {
		t.Error("destroy did not leave the provider in STATE_DELETED")
	}
}

// TestWorkloadIdentityPoolProviderWithoutJWKS pins that a provider can be
// created without a key set, which leaves STS to discover the keys.
func TestWorkloadIdentityPoolProviderWithoutJWKS(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}

	r := resourceStsWorkloadIdentityPoolProvider()
	raw := rawProvider()
	delete(raw, "jwks_json")

	state := applyK8s(t, r, nil, raw, config)
	if got := fake.providers[testWorkloadIdentityProvider].JwksJson; got != "" {
		t.Errorf("created with jwks_json %q, want none", got)
	}
	if got := state.Attributes["jwks_json"]; got != "" {
		t.Errorf("jwks_json after create = %q, want empty", got)
	}
}

// TestWorkloadIdentityPoolProviderJWKSRemoved pins that removing jwks_json from
// the configuration clears the stored key set, rather than leaving it in place
// because the new value is empty.
func TestWorkloadIdentityPoolProviderJWKSRemoved(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}

	r := resourceStsWorkloadIdentityPoolProvider()
	raw := rawProvider()

	state := applyK8s(t, r, nil, raw, config)
	if got := fake.providers[testWorkloadIdentityProvider].JwksJson; got == "" {
		t.Fatal("created without the configured jwks_json")
	}

	delete(raw, "jwks_json")
	state = applyK8s(t, r, state, raw, config)
	if got := fake.providers[testWorkloadIdentityProvider].JwksJson; got != "" {
		t.Errorf("jwks_json after removal = %q, want it cleared", got)
	}
	if got := state.Attributes["jwks_json"]; got != "" {
		t.Errorf("jwks_json in state after removal = %q, want empty", got)
	}
}

// TestWorkloadIdentityPoolProviderJWKSDiffSuppressesSemanticEquality pins that
// a JWKS written back with different formatting, but the same keys, plans
// clean, so that a value echoed by a different JSON encoder does not loop a
// plan forever.
func TestWorkloadIdentityPoolProviderJWKSDiffSuppressesSemanticEquality(t *testing.T) {
	t.Parallel()

	suppress := resourceStsWorkloadIdentityPoolProvider().Schema["jwks_json"].DiffSuppressFunc
	if suppress == nil {
		t.Fatal("jwks_json has no DiffSuppressFunc")
	}

	d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPoolProvider().Schema, map[string]interface{}{})

	old := `{"keys":[{"kty":"RSA","kid":"1","n":"abc","e":"AQAB"}]}`
	reformatted := "{\n  \"keys\": [\n    {\"e\": \"AQAB\", \"kid\": \"1\", \"kty\": \"RSA\", \"n\": \"abc\"}\n  ]\n}"

	if !suppress("jwks_json", old, reformatted, d) {
		t.Error("a semantically equal JWKS, reformatted, was not suppressed")
	}
	if suppress("jwks_json", old, `{"keys":[]}`, d) {
		t.Error("a JWKS with different keys was suppressed")
	}
}

func TestWorkloadIdentityPoolProviderReadTreatsDeletedAsGone(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.providers[testWorkloadIdentityProvider] = &stspb.WorkloadIdentityProvider{
		Name:  testWorkloadIdentityProvider,
		State: stspb.WorkloadIdentityProvider_STATE_DELETED,
	}

	d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPoolProvider().Schema, map[string]interface{}{})
	d.SetId(testWorkloadIdentityProvider)

	if err := resourceStsWorkloadIdentityPoolProviderRead(context.Background(), d, config); err != nil {
		t.Fatalf("read of a deleted provider: %v", err)
	}
	if d.Id() != "" {
		t.Errorf("read kept ID %q for a provider that is deleted", d.Id())
	}
}

// TestWorkloadIdentityPoolProviderCreateUndeletesADeletedProvider covers the
// recovery path: creating a provider whose name is held by a soft-deleted one
// undeletes it and applies the configuration, rather than failing with
// ALREADY_EXISTS.
func TestWorkloadIdentityPoolProviderCreateUndeletesADeletedProvider(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}
	fake.providers[testWorkloadIdentityProvider] = &stspb.WorkloadIdentityProvider{
		Name:      testWorkloadIdentityProvider,
		IssuerUri: "https://old.example.com",
		State:     stspb.WorkloadIdentityProvider_STATE_DELETED,
	}

	state := applyK8s(t, resourceStsWorkloadIdentityPoolProvider(), nil, rawProvider(), config)

	if state.ID != testWorkloadIdentityProvider {
		t.Fatalf("got ID %q, want %q", state.ID, testWorkloadIdentityProvider)
	}
	if got := fake.providers[testWorkloadIdentityProvider].IssuerUri; got != "https://gitlab.com" {
		t.Errorf("issuer after undelete-on-create = %q, want the new configuration applied", got)
	}
	if fake.providers[testWorkloadIdentityProvider].State != stspb.WorkloadIdentityProvider_STATE_ACTIVE {
		t.Error("provider was not left active after undelete-on-create")
	}
}

func TestWorkloadIdentityPoolProviderCreateRefusesAnActiveConflict(t *testing.T) {
	fake, config := newFakeStsService(t)
	fake.pools[testWorkloadIdentityPool] = &stspb.WorkloadIdentityPool{
		Name:  testWorkloadIdentityPool,
		State: stspb.WorkloadIdentityPool_STATE_ACTIVE,
	}
	fake.providers[testWorkloadIdentityProvider] = &stspb.WorkloadIdentityProvider{
		Name:  testWorkloadIdentityProvider,
		State: stspb.WorkloadIdentityProvider_STATE_ACTIVE,
	}

	_, err := applyK8sRaw(resourceStsWorkloadIdentityPoolProvider(), nil, rawProvider(), config)
	if err == nil {
		t.Fatal("create over an active provider succeeded, want an error")
	}
	if got := err.Error(); !strings.Contains(got, "AlreadyExists") {
		t.Errorf("create over an active provider = %q, want it to mention AlreadyExists", got)
	}
}

func TestParseWorkloadIdentityProviderName(t *testing.T) {
	t.Parallel()

	poolName, providerID, ok := parseWorkloadIdentityProviderName(testWorkloadIdentityProvider)
	if !ok || poolName != testWorkloadIdentityPool || providerID != "gitlab" {
		t.Errorf("got (%q, %q, %v)", poolName, providerID, ok)
	}

	for label, name := range map[string]string{
		"empty":               "",
		"no provider":         testWorkloadIdentityPool + "/providers/",
		"a pool name":         testWorkloadIdentityPool,
		"wrong collection":    "projects/p/workloadIdentityPools/ci/providersx/gitlab",
		"wrong first segment": "project/p/workloadIdentityPools/ci/providers/gitlab",
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, ok := parseWorkloadIdentityProviderName(name); ok {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}

func TestResourceStsWorkloadIdentityPoolProviderImportStateIDValidation(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"gitlab", testWorkloadIdentityPool, ""} {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceStsWorkloadIdentityPoolProvider().Schema, map[string]interface{}{})
			d.SetId(id)

			_, err := resourceStsWorkloadIdentityPoolProviderImportState(context.Background(), d, nil)
			if err == nil || status.Code(err) != codes.InvalidArgument {
				t.Errorf("import of %q = %v, want InvalidArgument", id, err)
			}
		})
	}
}
