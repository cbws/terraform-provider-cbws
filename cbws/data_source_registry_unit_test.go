package cbws

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// page serves items one per page, the page token being the index of the next,
// so that every listing the data sources make has to follow its token.
func page[T any](items []T, token string) ([]T, string) {
	i, _ := strconv.Atoi(token)
	if i >= len(items) {
		return nil, ""
	}
	next := ""
	if i+1 < len(items) {
		next = strconv.Itoa(i + 1)
	}

	return items[i : i+1], next
}

// matchesParent reports whether a repository is under parent, where the region
// `-` stands for every region.
func matchesParent(name, parent string) bool {
	project, region, _, _ := parseRegistryRepositoryName(name)
	wantProject, wantRegion, _ := strings.Cut(strings.TrimPrefix(parent, "projects/"), "/regions/")

	return project == wantProject && (wantRegion == "-" || wantRegion == region)
}

func (f *fakeRegistryService) ListRepositories(_ context.Context, in *registrypb.ListRepositoriesRequest) (*registrypb.ListRepositoriesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var all []*registrypb.Repository
	for _, name := range slices.Sorted(maps.Keys(f.repositories)) {
		if matchesParent(name, in.GetParent()) {
			all = append(all, proto.Clone(f.repositories[name]).(*registrypb.Repository))
		}
	}
	items, next := page(all, in.GetPageToken())

	return &registrypb.ListRepositoriesResponse{Repositories: items, NextPageToken: next}, nil
}

func (f *fakeRegistryService) ListImages(_ context.Context, in *registrypb.ListImagesRequest) (*registrypb.ListImagesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	items, next := page(f.images[in.GetParent()], in.GetPageToken())

	return &registrypb.ListImagesResponse{Images: items, NextPageToken: next}, nil
}

func (f *fakeRegistryService) GetImage(_ context.Context, in *registrypb.GetImageRequest) (*registrypb.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, image := range f.images[in.GetName()[:strings.LastIndex(in.GetName(), "/images/")]] {
		if image.GetName() == in.GetName() {
			return image, nil
		}
	}

	return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
}

func (f *fakeRegistryService) ListManifests(_ context.Context, in *registrypb.ListManifestsRequest) (*registrypb.ListManifestsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	items, next := page(f.manifests[in.GetParent()], in.GetPageToken())

	return &registrypb.ListManifestsResponse{Manifests: items, NextPageToken: next}, nil
}

// GetManifest resolves a digest or a tag, and answers by digest either way, as
// the registry does.
func (f *fakeRegistryService) GetManifest(_ context.Context, in *registrypb.GetManifestRequest) (*registrypb.Manifest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	image, reference, _ := strings.Cut(in.GetName(), "/manifests/")
	for _, manifest := range f.manifests[image] {
		if manifest.GetDigest() == reference {
			return manifest, nil
		}
		for _, tag := range manifest.GetTags() {
			if tag.GetName() == reference {
				return manifest, nil
			}
		}
	}

	return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
}

const testRegistryImage = testRegistryRepository + "/images/app"

// seedRegistry fills the fake with a repository in nl-ein holding two images,
// the first with two manifests, newest first, and a repository in de-fra.
func seedRegistry(fake *fakeRegistryService) {
	pushed := timestamppb.New(timestamppb.Now().AsTime().Truncate(1e9))

	fake.repositories[testRegistryRepository] = &registrypb.Repository{Name: testRegistryRepository, ImageCount: 2}
	fake.repositories["projects/p/regions/de-fra/repositories/mirror"] = &registrypb.Repository{Name: "projects/p/regions/de-fra/repositories/mirror"}

	fake.images[testRegistryRepository] = []*registrypb.Image{
		{Name: testRegistryImage, Uri: "nl-ein.registry.cbws.cloud/p/releases/app", ManifestCount: 2, PullCount: 7, CreateTime: pushed},
		{Name: testRegistryRepository + "/images/worker", ManifestCount: 1},
	}
	fake.manifests[testRegistryImage] = []*registrypb.Manifest{
		{
			Name:      testRegistryImage + "/manifests/sha256:bbb",
			Digest:    "sha256:bbb",
			Uri:       "nl-ein.registry.cbws.cloud/p/releases/app@sha256:bbb",
			MediaType: "application/vnd.oci.image.index.v1+json",
			SizeBytes: 2048,
			Tags:      []*registrypb.Manifest_Tag{{Name: "latest", PushTime: pushed}, {Name: "v2"}},
			Platforms: []*registrypb.Manifest_Platform{{Os: "linux", Architecture: "arm64", Variant: "v8", Digest: "sha256:ccc"}},
			PushTime:  pushed,
		},
		{Name: testRegistryImage + "/manifests/sha256:aaa", Digest: "sha256:aaa", Tags: []*registrypb.Manifest_Tag{{Name: "v1"}}},
	}
}

func readDataSource(t *testing.T, r *schema.Resource, raw map[string]interface{}, config *Config) *schema.ResourceData {
	t.Helper()

	d := schema.TestResourceDataRaw(t, r.Schema, raw)
	if diags := r.ReadContext(context.Background(), d, config); diags.HasError() {
		t.Fatalf("read: %v", diagsError(diags))
	}

	return d
}

func TestDataSourceRegistryRepositoriesCoversEveryRegionByDefault(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	seedRegistry(fake)
	config.Region = "nl-ein"

	d := readDataSource(t, dataSourceRegistryRepositories(), map[string]interface{}{}, config)
	if got := d.Get("repositories.#"); got != 2 {
		t.Fatalf("listed %v repositories, want both regions' even with a provider region", got)
	}
	if d.Id() != "projects/p/regions/-/repositories" {
		t.Errorf("ID %q", d.Id())
	}
	if got := d.Get("repositories.1.repository_id"); got != "releases" {
		t.Errorf("second entry repository_id %v", got)
	}
	if got := d.Get("repositories.1.region"); got != "nl-ein" {
		t.Errorf("second entry region %v", got)
	}

	d = readDataSource(t, dataSourceRegistryRepositories(), map[string]interface{}{"region": "de-fra"}, config)
	if got := d.Get("repositories.#"); got != 1 {
		t.Errorf("listed %v repositories in de-fra, want 1", got)
	}
}

func TestDataSourceRegistryImages(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	seedRegistry(fake)

	d := readDataSource(t, dataSourceRegistryImages(), map[string]interface{}{"repository_id": "releases"}, config)
	if got := d.Get("images.#"); got != 2 {
		t.Fatalf("listed %v images, want both pages", got)
	}
	for attribute, want := range map[string]interface{}{
		"images.0.image":          "app",
		"images.0.manifest_count": 2,
		"images.0.pull_count":     7,
		"images.1.image":          "worker",
		"region":                  "nl-ein",
	} {
		if got := d.Get(attribute); got != want {
			t.Errorf("%s = %v, want %v", attribute, got, want)
		}
	}

	image := readDataSource(t, dataSourceRegistryImage(), map[string]interface{}{"repository_id": "releases", "image": "app"}, config)
	if image.Id() != testRegistryImage || image.Get("uri") != "nl-ein.registry.cbws.cloud/p/releases/app" {
		t.Errorf("image %q, uri %v", image.Id(), image.Get("uri"))
	}
	if image.Get("create_time") == "" {
		t.Error("image create_time unset")
	}
}

func TestDataSourceRegistryManifest(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	seedRegistry(fake)

	for _, reference := range []string{"latest", "sha256:bbb"} {
		t.Run(reference, func(t *testing.T) {
			d := readDataSource(t, dataSourceRegistryManifest(), map[string]interface{}{
				"repository_id": "releases",
				"image":         "app",
				"reference":     reference,
			}, config)

			for attribute, want := range map[string]interface{}{
				"digest":                   "sha256:bbb",
				"uri":                      "nl-ein.registry.cbws.cloud/p/releases/app@sha256:bbb",
				"media_type":               "application/vnd.oci.image.index.v1+json",
				"size_bytes":               2048,
				"tags.#":                   2,
				"tags.0.name":              "latest",
				"tags.1.push_time":         "",
				"platforms.0.variant":      "v8",
				"platforms.0.digest":       "sha256:ccc",
				"platforms.0.architecture": "arm64",
				"pull_time":                "",
			} {
				if got := d.Get(attribute); got != want {
					t.Errorf("%s = %v, want %v", attribute, got, want)
				}
			}
			if d.Id() != testRegistryImage+"/manifests/sha256:bbb" {
				t.Errorf("ID %q, want the manifest named by its digest", d.Id())
			}
			if d.Get("tags.0.push_time") == "" || d.Get("push_time") == "" {
				t.Error("push times unset")
			}
		})
	}

	missing := schema.TestResourceDataRaw(t, dataSourceRegistryManifest().Schema, map[string]interface{}{
		"repository_id": "releases", "image": "app", "reference": "v9",
	})
	if err := dataSourceRegistryManifestRead(context.Background(), missing, config); status.Code(err) != codes.NotFound {
		t.Errorf("a tag that names nothing = %v, want NotFound", err)
	}
}

func TestDataSourceRegistryManifests(t *testing.T) {
	fake, config := newFakeRegistryService(t)
	seedRegistry(fake)

	d := readDataSource(t, dataSourceRegistryManifests(), map[string]interface{}{"repository_id": "releases", "image": "app"}, config)
	if got := d.Get("manifests.#"); got != 2 {
		t.Fatalf("listed %v manifests, want both pages", got)
	}
	if d.Get("manifests.0.digest") != "sha256:bbb" || d.Get("manifests.1.digest") != "sha256:aaa" {
		t.Errorf("manifests out of the service's order: %v, %v", d.Get("manifests.0.digest"), d.Get("manifests.1.digest"))
	}
	if d.Get("manifests.1.tags.0.name") != "v1" {
		t.Errorf("second manifest's tag %v", d.Get("manifests.1.tags.0.name"))
	}
}

func TestRegistryPagesStopsOnARepeatedToken(t *testing.T) {
	calls := 0
	got, err := registryPages(context.Background(), func(context.Context, string) ([]int, string, error) {
		calls++

		return []int{calls}, "same", nil
	})
	if err != nil || calls != 2 || len(got) != 2 {
		t.Errorf("got %v, %v after %d calls, want two pages and a stop", got, err, calls)
	}
}
