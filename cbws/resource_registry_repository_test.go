package cbws

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
	registrysdk "go.cbws.cloud/sdk/cbws/registry/v1alpha1"
)

func init() {
	resource.AddTestSweepers("RegistryRepository", &resource.Sweeper{
		Name: "RegistryRepository",
		F:    testSweepRegistryRepository,
	})
}

// testSweepRegistryRepository deletes the test repositories in every region,
// deleting the images in one first through the Docker registry API, since the
// registry refuses to delete a repository that holds images and a run that
// failed part way through can leave its test image behind.
func testSweepRegistryRepository(region string) error {
	config, err := sharedConfigForRegion(region)
	if err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error getting shared config for region: %s", err)
		return err
	}

	ctx := context.Background()
	if err := config.LoadAndValidate(ctx); err != nil {
		log.Printf("[INFO][SWEEPER_LOG] error loading: %s", err)
		return err
	}

	pageToken := ""
	for {
		response, err := config.clientRegistry.UnderlyingClient().ListRepositories(ctx, &registrypb.ListRepositoriesRequest{
			Parent:    registryRegionName(getTestProjectFromEnv(), "-"),
			PageToken: pageToken,
		})
		if err != nil {
			log.Printf("[INFO][SWEEPER_LOG] Error listing repositories: %s", err)
			return nil
		}

		for _, r := range response.GetRepositories() {
			_, _, repositoryID, ok := parseRegistryRepositoryName(r.GetName())
			if !ok || !isSweepableTestResource(repositoryID) {
				log.Printf("[INFO][SWEEPER_LOG] Not sweeping non test repository: %s", r.GetName())

				continue
			}

			log.Printf("[INFO][SWEEPER_LOG] Sweeping repository: %s", r.GetName())

			if r.GetImageCount() > 0 {
				if err := deleteRepositoryImages(ctx, config, r); err != nil {
					log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete the images in repository %s: %s", r.GetName(), err)

					continue
				}
			}

			operation, err := config.clientRegistry.UnderlyingClient().DeleteRepository(
				withIdempotencyKey(ctx), &registrypb.DeleteRepositoryRequest{Name: r.GetName()})
			if err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed to delete repository %s: %s", r.GetName(), err)

				continue
			}
			if _, err := waitForOperation(ctx, config.clientRegistry.Longrunning(), operation,
				config.synchronousTimeout(), fmt.Sprintf("deletion of repository %s", r.GetName())); err != nil {
				log.Printf("[INFO][SWEEPER_LOG] Error, failed waiting on repository %s deletion: %s", r.GetName(), err)
			}
		}

		if response.GetNextPageToken() == "" || response.GetNextPageToken() == pageToken {
			return nil
		}
		pageToken = response.GetNextPageToken()
	}
}

// getTestRegistryRegion is the region the registry suite runs in: CBWS_REGION,
// else the registry's default region. The suite does not skip without
// CBWS_REGION, unlike the Kubernetes suites, because setting that variable in
// CI is what arms those, and the registry suite is meant to run on every
// pipeline.
func getTestRegistryRegion() string {
	if region := multiEnvSearch(regionEnvVars); region != "" {
		return region
	}

	return registrysdk.DefaultRegion
}

// TestAccRegistryRepository_create covers the lifecycle of an empty
// repository: create with a description and labels, read back, re-import,
// change both, and destroy.
func TestAccRegistryRepository_create(t *testing.T) {
	t.Parallel()

	region := getTestRegistryRegion()
	repositoryID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckRegistryRepositoryDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccRegistryRepository(repositoryID, region, "Acceptance test images", "a"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckRegistryRepositoryExists("cbws_registry_repository.acceptance"),
					testAccCheckRegistryRepositoryRemote("cbws_registry_repository.acceptance", "Acceptance test images", "a"),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "repository_id", repositoryID),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "region", region),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "labels.suite", "a"),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "image_count", "0"),
					resource.TestCheckResourceAttrSet("cbws_registry_repository.acceptance", "uid"),
					resource.TestCheckResourceAttrSet("cbws_registry_repository.acceptance", "uri"),
					resource.TestCheckResourceAttrSet("cbws_registry_repository.acceptance", "etag"),
				),
			},
			{
				ResourceName:      "cbws_registry_repository.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccRegistryRepository(repositoryID, region, "Changed", "b"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckRegistryRepositoryRemote("cbws_registry_repository.acceptance", "Changed", "b"),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "description", "Changed"),
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "labels.suite", "b"),
				),
			},
			{
				ResourceName:      "cbws_registry_repository.acceptance",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccRegistryRepository_holdsImages pushes an image into a repository
// through the Docker registry API and checks the two things that follow: the
// registry counts it, and a destroy is refused while it is there. Deleting the
// image's manifest is what lets the destroy through.
func TestAccRegistryRepository_holdsImages(t *testing.T) {
	t.Parallel()

	region := getTestRegistryRegion()
	repositoryID := fmt.Sprintf("%s-%d", testPrefix, randInt(t))

	// Set by the push in the first step and read by the delete in the last.
	var name, image, digest string

	resource.Test(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckRegistryRepositoryDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccRegistryRepository(repositoryID, region, "Acceptance test images", "images"),
				Check: resource.ComposeTestCheckFunc(
					testAccCheckRegistryRepositoryExists("cbws_registry_repository.acceptance"),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources["cbws_registry_repository.acceptance"]
						name = rs.Primary.ID
						image = rs.Primary.Attributes["uri"] + "/app"

						var err error
						digest, err = pushTestImage(context.Background(), testAccProvider.Meta().(*Config), image+":"+testRegistryTag)

						return err
					},
					func(*terraform.State) error {
						return verifyTestImage(context.Background(), testAccProvider.Meta().(*Config), image, testRegistryTag, digest)
					},
					testAccCheckRegistryManifestDigest(&name, &digest),
					testAccCheckRegistryRepositoryImageCount(&name, 1),
				),
			},
			// The same repository again, so that the refresh before its plan
			// reads the count back into state, with every registry data source
			// reading the pushed image.
			{
				Config: testAccRegistryRepository(repositoryID, region, "Acceptance test images", "images") +
					testAccRegistryDataSources,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("cbws_registry_repository.acceptance", "image_count", "1"),
					resource.TestCheckResourceAttrPtr("data.cbws_registry_manifest.by_tag", "digest", &digest),
					resource.TestCheckResourceAttrPtr("data.cbws_registry_manifest.by_digest", "digest", &digest),
					resource.TestCheckResourceAttr("data.cbws_registry_manifest.by_tag", "tags.0.name", testRegistryTag),
					resource.TestCheckResourceAttr("data.cbws_registry_image.app", "manifest_count", "1"),
					resource.TestCheckResourceAttr("data.cbws_registry_images.all", "images.#", "1"),
					resource.TestCheckResourceAttr("data.cbws_registry_images.all", "images.0.image", "app"),
					resource.TestCheckResourceAttr("data.cbws_registry_manifests.all", "manifests.#", "1"),
					resource.TestCheckResourceAttrPtr("data.cbws_registry_manifests.all", "manifests.0.digest", &digest),
					resource.TestCheckTypeSetElemNestedAttrs("data.cbws_registry_repositories.all", "repositories.*",
						map[string]string{"repository_id": repositoryID, "image_count": "1"}),
				),
			},
			{
				// \s+ rather than spaces, because the CLI may wrap the diagnostic.
				Config:      testAccRegistryRepositoryRemoved,
				ExpectError: regexp.MustCompile(`Cannot\s+delete\s+repository\s+\S+\s+while\s+it\s+holds\s+images`),
			},
			{
				PreConfig: func() {
					if err := deleteTestManifest(context.Background(), testAccProvider.Meta().(*Config), image, digest); err != nil {
						t.Fatalf("deleting the test image: %v", err)
					}
				},
				Config: testAccRegistryRepositoryRemoved,
				Check:  testAccCheckRegistryRepositoryGone(&name),
			},
		},
	})
}

// testRegistryTag is the tag the test image is pushed under.
const testRegistryTag = "tf-test"

// testAccCheckRegistryManifestDigest asserts the registry API resolves the
// test image's tag, in the repository named by *name, to the pushed digest.
func testAccCheckRegistryManifestDigest(name, digest *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		config := testAccProvider.Meta().(*Config)
		manifest := *name + "/images/app/manifests/" + testRegistryTag

		got, err := config.clientRegistry.UnderlyingClient().GetManifest(context.Background(),
			&registrypb.GetManifestRequest{Name: manifest})
		if err != nil {
			return fmt.Errorf("error reading manifest %s: %w", manifest, err)
		}
		if got.GetDigest() != *digest {
			return fmt.Errorf("the registry API resolves %s to %s, want the pushed %s", manifest, got.GetDigest(), *digest)
		}

		return nil
	}
}

// testAccCheckRegistryRepositoryImageCount asserts the registry counts this
// many images in the repository named by *name.
func testAccCheckRegistryRepositoryImageCount(name *string, want int32) resource.TestCheckFunc {
	return func(*terraform.State) error {
		config := testAccProvider.Meta().(*Config)
		repository, err := config.clientRegistry.UnderlyingClient().GetRepository(context.Background(),
			&registrypb.GetRepositoryRequest{Name: *name})
		if err != nil {
			return fmt.Errorf("error reading repository %s: %w", *name, err)
		}
		if repository.GetImageCount() != want {
			return fmt.Errorf("repository %s counts %d images, want %d", *name, repository.GetImageCount(), want)
		}

		return nil
	}
}

// testAccCheckRegistryRepositoryGone asserts the API no longer has the
// repository named by *name. CheckDestroy cannot, because the destroy happens
// in a step and leaves nothing in the final state for it to look at.
func testAccCheckRegistryRepositoryGone(name *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		config := testAccProvider.Meta().(*Config)
		_, err := config.clientRegistry.UnderlyingClient().GetRepository(context.Background(),
			&registrypb.GetRepositoryRequest{Name: *name})
		if err == nil {
			return fmt.Errorf("repository %s still exists", *name)
		}
		if !isNotFound(err) {
			return fmt.Errorf("unexpected error checking repository %s is gone: %w", *name, err)
		}

		return nil
	}
}

// testAccRegistryDataSources reads the test image through every registry data
// source. The manifest by digest takes its digest from the one by tag, since
// the digest is only known once the image is pushed.
const testAccRegistryDataSources = `
locals {
  location = cbws_registry_repository.acceptance
}

data "cbws_registry_repositories" "all" {
  project    = local.location.project
  depends_on = [cbws_registry_repository.acceptance]
}

data "cbws_registry_image" "app" {
  project       = local.location.project
  region        = local.location.region
  repository_id = local.location.repository_id
  image         = "app"
}

data "cbws_registry_images" "all" {
  project       = local.location.project
  region        = local.location.region
  repository_id = local.location.repository_id
}

data "cbws_registry_manifest" "by_tag" {
  project       = local.location.project
  region        = local.location.region
  repository_id = local.location.repository_id
  image         = "app"
  reference     = "tf-test"
}

data "cbws_registry_manifest" "by_digest" {
  project       = local.location.project
  region        = local.location.region
  repository_id = local.location.repository_id
  image         = "app"
  reference     = data.cbws_registry_manifest.by_tag.digest
}

data "cbws_registry_manifests" "all" {
  project       = local.location.project
  region        = local.location.region
  repository_id = local.location.repository_id
  image         = "app"
}
`

// testAccRegistryRepositoryRemoved is a configuration without the repository,
// so that applying it destroys the repository in state.
const testAccRegistryRepositoryRemoved = `
locals {
  repository = "removed from the configuration"
}
`

func testAccCheckRegistryRepositoryExists(r string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}
		if rs.Primary.ID == "" {
			return fmt.Errorf("no ID is set")
		}

		config := testAccProvider.Meta().(*Config)
		repository, err := config.clientRegistry.UnderlyingClient().GetRepository(context.Background(),
			&registrypb.GetRepositoryRequest{Name: rs.Primary.ID})
		if err != nil {
			return fmt.Errorf("error reading repository %s: %w", rs.Primary.ID, err)
		}
		if repository.GetName() != rs.Primary.ID {
			return fmt.Errorf("expected repository %q, got %q", rs.Primary.ID, repository.GetName())
		}

		return nil
	}
}

// testAccCheckRegistryRepositoryRemote asserts the registry itself holds the
// description and labels, since state written from the configuration would pass
// an attribute check even if the update had sent nothing.
func testAccCheckRegistryRepositoryRemote(r, description, suite string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[r]
		if !ok {
			return fmt.Errorf("not found: %s", r)
		}

		config := testAccProvider.Meta().(*Config)
		repository, err := config.clientRegistry.UnderlyingClient().GetRepository(context.Background(),
			&registrypb.GetRepositoryRequest{Name: rs.Primary.ID})
		if err != nil {
			return fmt.Errorf("error reading repository %s: %w", rs.Primary.ID, err)
		}
		if repository.GetDescription() != description || repository.GetLabels()["suite"] != suite {
			return fmt.Errorf("repository %s holds description %q and labels %v, want %q and suite=%s",
				rs.Primary.ID, repository.GetDescription(), repository.GetLabels(), description, suite)
		}

		return nil
	}
}

func testAccCheckRegistryRepositoryDestroyed(s *terraform.State) error {
	config := testAccProvider.Meta().(*Config)

	for name, rs := range s.RootModule().Resources {
		if rs.Type != "cbws_registry_repository" || rs.Primary.ID == "" {
			continue
		}

		_, err := config.clientRegistry.UnderlyingClient().GetRepository(context.Background(),
			&registrypb.GetRepositoryRequest{Name: rs.Primary.ID})
		if err == nil {
			return fmt.Errorf("%s: repository %s still exists", name, rs.Primary.ID)
		}
		if !isNotFound(err) {
			return fmt.Errorf("%s: unexpected error checking repository %s is gone: %w", name, rs.Primary.ID, err)
		}
	}

	return nil
}

func testAccRegistryRepository(repositoryID, region, description, suite string) string {
	return fmt.Sprintf(`
resource "cbws_registry_repository" "acceptance" {
  repository_id = "%s"
  region        = "%s"
  description   = "%s"

  labels = {
    suite = "%s"
  }
}
`, repositoryID, region, description, suite)
}
