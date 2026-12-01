package cbws

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
	registrysdk "go.cbws.cloud/sdk/cbws/registry/v1alpha1"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// fakeRegistryService serves the registry API and google.longrunning.Operations
// on one connection, the way registry.cbws.cloud does. Like the service, it
// finishes every change inline and answers with an operation already done, and
// it refuses a stale etag with ABORTED and a repository holding images with
// REPOSITORY_NOT_EMPTY.
type fakeRegistryService struct {
	registrypb.UnimplementedRegistryServiceServer
	longrunningpb.UnimplementedOperationsServer

	mu           sync.Mutex
	repositories map[string]*registrypb.Repository
	// images and manifests hold what has been pushed, keyed by their parent.
	images    map[string][]*registrypb.Image
	manifests map[string][]*registrypb.Manifest

	updates []*registrypb.UpdateRepositoryRequest
	deletes []*registrypb.DeleteRepositoryRequest
	keys    []string
}

func newFakeRegistryService(t *testing.T) (*fakeRegistryService, *Config) {
	t.Helper()

	fake := &fakeRegistryService{
		repositories: map[string]*registrypb.Repository{},
		images:       map[string][]*registrypb.Image{},
		manifests:    map[string][]*registrypb.Manifest{},
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	registrypb.RegisterRegistryServiceServer(server, fake)
	longrunningpb.RegisterOperationsServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///registry.cbws.cloud",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dialling the fake: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client, err := registrysdk.NewClient(context.Background(), "p",
		option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}

	return fake, &Config{clientRegistry: client, Project: "p", Region: "nl-ein"}
}

// done answers a change with a finished operation carrying response.
func (f *fakeRegistryService) done(ctx context.Context, response proto.Message) (*longrunningpb.Operation, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.keys = append(f.keys, md.Get(idempotencyKeyHeader)...)

	packed, err := anypb.New(response)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "packing the response: %v", err)
	}

	return &longrunningpb.Operation{
		Name:   "operations/" + uuid.NewString(),
		Done:   true,
		Result: &longrunningpb.Operation_Response{Response: packed},
	}, nil
}

// bump records a change to a repository the way the service does, as a new
// version and update time.
func bump(r *registrypb.Repository) {
	version, _ := strconv.Atoi(strings.Trim(r.Etag, `W/"`))
	r.Etag = `W/"` + strconv.Itoa(version+1) + `"`
	r.UpdateTime = timestamppb.Now()
}

func (f *fakeRegistryService) CreateRepository(ctx context.Context, in *registrypb.CreateRepositoryRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	name := in.GetParent() + "/repositories/" + in.GetRepositoryId()
	if _, ok := f.repositories[name]; ok {
		return nil, status.Errorf(codes.AlreadyExists, "%s already exists", name)
	}

	parts := strings.Split(name, "/")
	r := &registrypb.Repository{
		Name:        name,
		Parent:      in.GetParent(),
		Description: in.GetRepository().GetDescription(),
		Labels:      in.GetRepository().GetLabels(),
		Uid:         uuid.NewString(),
		Uri:         parts[3] + ".registry.cbws.cloud/" + parts[1] + "/" + parts[5],
		CreateTime:  timestamppb.Now(),
	}
	bump(r)
	f.repositories[name] = r

	return f.done(ctx, proto.Clone(r))
}

func (f *fakeRegistryService) GetRepository(_ context.Context, in *registrypb.GetRepositoryRequest) (*registrypb.Repository, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	r, ok := f.repositories[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}

	return proto.Clone(r).(*registrypb.Repository), nil
}

func (f *fakeRegistryService) UpdateRepository(ctx context.Context, in *registrypb.UpdateRepositoryRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.updates = append(f.updates, in)

	r, ok := f.repositories[in.GetRepository().GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetRepository().GetName())
	}
	if etag := in.GetRepository().GetEtag(); etag != "" && etag != r.Etag {
		return nil, status.Errorf(codes.Aborted, "%s has changed since it was read", r.Name)
	}

	for _, path := range in.GetUpdateMask().GetPaths() {
		switch path {
		case "description":
			r.Description = in.GetRepository().GetDescription()
		case "labels":
			r.Labels = in.GetRepository().GetLabels()
		default:
			return nil, status.Errorf(codes.InvalidArgument, "%s cannot be updated", path)
		}
	}
	bump(r)

	return f.done(ctx, proto.Clone(r))
}

func (f *fakeRegistryService) DeleteRepository(ctx context.Context, in *registrypb.DeleteRepositoryRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.deletes = append(f.deletes, in)

	r, ok := f.repositories[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	if etag := in.GetEtag(); etag != "" && etag != r.Etag {
		return nil, status.Errorf(codes.Aborted, "%s has changed since it was read", r.Name)
	}
	if r.ImageCount > 0 {
		refusal, _ := status.New(codes.FailedPrecondition,
			r.Name+" holds images; delete them through the Docker registry API before deleting the repository").
			WithDetails(&errdetails.ErrorInfo{
				Domain:   "registry.cbws.cloud",
				Reason:   reasonRepositoryNotEmpty,
				Metadata: map[string]string{"repository": r.Name, "images": strconv.Itoa(int(r.ImageCount))},
			})

		return nil, refusal.Err()
	}

	delete(f.repositories, in.GetName())

	return f.done(ctx, &emptypb.Empty{})
}

const testRegistryRepository = "projects/p/regions/nl-ein/repositories/releases"

func TestRegistryRepositoryLifecycle(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	r := resourceRegistryRepository()

	raw := map[string]interface{}{
		"repository_id": "releases",
		"description":   "Release images",
		"labels":        map[string]interface{}{"team": "core"},
	}

	state := applyK8s(t, r, nil, raw, config)
	if state.ID != testRegistryRepository {
		t.Fatalf("got ID %q, want %q", state.ID, testRegistryRepository)
	}
	for attribute, want := range map[string]string{
		"project":     "p",
		"region":      "nl-ein",
		"uri":         "nl-ein.registry.cbws.cloud/p/releases",
		"labels.team": "core",
		"etag":        `W/"1"`,
	} {
		if got := state.Attributes[attribute]; got != want {
			t.Errorf("create read back %s = %q, want %q", attribute, got, want)
		}
	}
	if state.Attributes["uid"] == "" || state.Attributes["create_time"] == "" {
		t.Errorf("create left uid or create_time unset: %v", state.Attributes)
	}

	raw["labels"] = map[string]interface{}{"team": "registry"}
	state = applyK8s(t, r, state, raw, config)
	update := fake.updates[len(fake.updates)-1]
	if paths := update.GetUpdateMask().GetPaths(); !slices.Equal(paths, []string{"labels"}) {
		t.Errorf("update masked %v, want only the labels that changed", paths)
	}
	if update.GetRepository().GetEtag() != `W/"1"` {
		t.Errorf("update sent etag %q, want the one read back after create", update.GetRepository().GetEtag())
	}
	if got := state.Attributes["labels.team"]; got != "registry" {
		t.Errorf("update read back labels.team %q", got)
	}

	delete(raw, "description")
	state = applyK8s(t, r, state, raw, config)
	update = fake.updates[len(fake.updates)-1]
	if paths := update.GetUpdateMask().GetPaths(); !slices.Equal(paths, []string{"description"}) {
		t.Errorf("clearing the description masked %v, want description", paths)
	}
	if got := fake.repositories[testRegistryRepository].GetDescription(); got != "" {
		t.Errorf("description after clearing it = %q", got)
	}

	destroyK8s(t, r, state, config)
	if len(fake.repositories) != 0 {
		t.Errorf("destroy left the repository behind")
	}
	if etag := fake.deletes[len(fake.deletes)-1].GetEtag(); etag != `W/"3"` {
		t.Errorf("delete sent etag %q, want the one last read", etag)
	}

	for i, key := range fake.keys {
		if _, err := uuid.Parse(key); err != nil {
			t.Errorf("change %d sent Idempotency-Key %q, want a UUID", i, key)
		}
	}
	if len(fake.keys) != 4 {
		t.Errorf("sent an Idempotency-Key on %d changes, want one on each", len(fake.keys))
	}
}

func TestRegistryRepositoryDeleteRefusedWhileItHoldsImages(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	r := resourceRegistryRepository()

	state := applyK8s(t, r, nil, map[string]interface{}{"repository_id": "releases"}, config)
	fake.repositories[testRegistryRepository].ImageCount = 2

	_, diags := r.Apply(context.Background(), state, &terraform.InstanceDiff{Destroy: true}, config)
	if !diags.HasError() {
		t.Fatal("destroy of a repository holding images succeeded")
	}
	got := diagsError(diags).Error()
	for _, want := range []string{
		"Cannot delete repository " + testRegistryRepository + " while it holds images",
		"Delete the images through the Docker registry API first",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("diagnostic %q does not say %q", got, want)
		}
	}
	if _, ok := fake.repositories[testRegistryRepository]; !ok {
		t.Error("the refused destroy removed the repository")
	}
}

func TestRegistryRepositoryReadTreatsNotFoundAsGone(t *testing.T) {
	_, config := newFakeRegistryService(t)

	d := schema.TestResourceDataRaw(t, resourceRegistryRepository().Schema, map[string]interface{}{})
	d.SetId(testRegistryRepository)

	if err := resourceRegistryRepositoryRead(context.Background(), d, config); err != nil {
		t.Fatalf("read of a missing repository: %v", err)
	}
	if d.Id() != "" {
		t.Errorf("read kept ID %q for a repository that is gone", d.Id())
	}
}

// TestRegistryRepositoryRegion pins the order a region is taken in: the
// resource's own, then the provider's, then the registry's default.
func TestRegistryRepositoryRegion(t *testing.T) {
	cases := map[string]struct {
		resource, provider, want string
	}{
		"the resource's own":            {resource: "de-fra", provider: "be-bru", want: "de-fra"},
		"the provider's":                {provider: "be-bru", want: "be-bru"},
		"the registry's default region": {want: registrysdk.DefaultRegion},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			_, config := newFakeRegistryService(t)
			config.Region = c.provider

			raw := map[string]interface{}{"repository_id": "releases"}
			if c.resource != "" {
				raw["region"] = c.resource
			}

			state := applyK8s(t, resourceRegistryRepository(), nil, raw, config)
			if want := "projects/p/regions/" + c.want + "/repositories/releases"; state.ID != want {
				t.Errorf("got ID %q, want %q", state.ID, want)
			}
			if got := state.Attributes["region"]; got != c.want {
				t.Errorf("got region %q, want %q", got, c.want)
			}

			d := schema.TestResourceDataRaw(t, dataSourceRegistryRepository().Schema, raw)
			if err := dataSourceRegistryRepositoryRead(context.Background(), d, config); err != nil {
				t.Fatalf("data source: %v", err)
			}
			if d.Id() != state.ID {
				t.Errorf("data source read %q, want %q", d.Id(), state.ID)
			}
		})
	}
}

func TestDataSourceRegistryRepository(t *testing.T) {
	_, config := newFakeRegistryService(t)
	applyK8s(t, resourceRegistryRepository(), nil, map[string]interface{}{
		"repository_id": "releases",
		"description":   "Release images",
	}, config)

	d := schema.TestResourceDataRaw(t, dataSourceRegistryRepository().Schema, map[string]interface{}{
		"repository_id": "releases",
	})
	if err := dataSourceRegistryRepositoryRead(context.Background(), d, config); err != nil {
		t.Fatal(err)
	}
	if d.Id() != testRegistryRepository || d.Get("description") != "Release images" {
		t.Errorf("data source read %q, description %q", d.Id(), d.Get("description"))
	}

	missing := schema.TestResourceDataRaw(t, dataSourceRegistryRepository().Schema, map[string]interface{}{
		"repository_id": "nothing",
	})
	if err := dataSourceRegistryRepositoryRead(context.Background(), missing, config); status.Code(err) != codes.NotFound {
		t.Errorf("data source read of a missing repository = %v, want NotFound", err)
	}
}

func TestParseRegistryRepositoryName(t *testing.T) {
	t.Parallel()

	project, region, repositoryID, ok := parseRegistryRepositoryName(testRegistryRepository)
	if !ok || project != "p" || region != "nl-ein" || repositoryID != "releases" {
		t.Errorf("got (%q, %q, %q, %v)", project, region, repositoryID, ok)
	}

	rejected := map[string]string{
		"empty":               "",
		"no repository":       "projects/p/regions/nl-ein/repositories/",
		"no region":           "projects/p/regions//repositories/releases",
		"wrong collection":    "projects/p/regions/nl-ein/clusters/releases",
		"an image name":       testRegistryRepository + "/images/app",
		"full resource name":  "//registry.cbws.cloud/" + testRegistryRepository,
		"a bare id":           "releases",
		"no region segment":   "projects/p/repositories/releases",
		"segments misplaced":  "regions/nl-ein/projects/p/repositories/releases",
		"wrong first segment": "project/p/regions/nl-ein/repositories/releases",
	}
	for label, name := range rejected {
		t.Run(label, func(t *testing.T) {
			if _, _, _, ok := parseRegistryRepositoryName(name); ok {
				t.Errorf("expected %q to be rejected", name)
			}
		})
	}
}

// TestResourceRegistryRepositoryImportStateIDValidation covers the shape check
// in the importer, which runs before any API call.
func TestResourceRegistryRepositoryImportStateIDValidation(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"releases", "projects/p/repositories/releases", ""} {
		t.Run(id, func(t *testing.T) {
			d := schema.TestResourceDataRaw(t, resourceRegistryRepository().Schema, map[string]interface{}{})
			d.SetId(id)

			// meta is nil on purpose, as in TestResourceVpcImportStateIDValidation.
			_, err := resourceRegistryRepositoryImportState(context.Background(), d, nil)
			if err == nil || !strings.Contains(err.Error(), "projects/{project}/regions/{region}/repositories/{repository_id}") {
				t.Errorf("import of %q = %v, want the expected format", id, err)
			}
		})
	}
}

func TestValidateRegistryRepositoryID(t *testing.T) {
	t.Parallel()

	validate := validateRegexp(registryRepositoryIDPattern)

	for _, id := range []string{"a", "releases", "team-a", "r2", strings.Repeat("a", 63)} {
		if _, errs := validate(id, "repository_id"); len(errs) != 0 {
			t.Errorf("expected %q to be accepted, got %v", id, errs)
		}
	}
	for _, id := range []string{"", "2r", "Releases", "team_a", "team-", "-team", "a/b", strings.Repeat("a", 64)} {
		if _, errs := validate(id, "repository_id"); len(errs) == 0 {
			t.Errorf("expected %q to be rejected", id)
		}
	}
}
