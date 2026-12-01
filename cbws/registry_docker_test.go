package cbws

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	ociname "github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/validate"
	registrypb "go.cbws.cloud/api/registry/v1alpha1"
)

// The acceptance tests reach the Docker registry API at
// {region}.registry.cbws.cloud the way a Docker client does after
// `docker login -u oauth2accesstoken`: the CBWS access token is the password,
// and the registry's token service trades it for a registry token.

// registryDockerUser is the user name a CBWS access token logs in to the
// Docker registry API with.
const registryDockerUser = "oauth2accesstoken"

// registryDeleteAction is the Docker token action that deleting a manifest
// needs.
const registryDeleteAction = "delete"

// maxManifestDeleteRounds bounds how often deleteImageManifests reads an
// image's manifests again.
const maxManifestDeleteRounds = 20

// registryDockerAuth logs in as the principal the provider authenticates as.
func registryDockerAuth(config *Config) (authn.Authenticator, error) {
	token, err := config.tokenSource.Token()
	if err != nil {
		return nil, fmt.Errorf("error getting an access token for the Docker registry API: %w", err)
	}

	return &authn.Basic{Username: registryDockerUser, Password: token.AccessToken}, nil
}

// pushTestImage pushes a small random image to image, a reference such as
// nl-ein.registry.cbws.cloud/p/tf-test-1/app:tf-test, and returns its digest.
func pushTestImage(ctx context.Context, config *Config, image string) (string, error) {
	ref, err := ociname.ParseReference(image)
	if err != nil {
		return "", err
	}
	auth, err := registryDockerAuth(config)
	if err != nil {
		return "", err
	}

	img, err := random.Image(256, 2)
	if err != nil {
		return "", err
	}
	digest, err := img.Digest()
	if err != nil {
		return "", err
	}

	if err := remote.Write(ref, img, remote.WithAuth(auth), remote.WithContext(ctx)); err != nil {
		return "", fmt.Errorf("error pushing %s: %w", image, err)
	}

	return digest.String(), nil
}

// verifyTestImage reads an image back through the Docker registry API and
// proves it is intact. It pulls image@digest and validates it, which hashes the
// manifest, the config and every layer again and compares them with their
// digests, sizes and diff IDs. It then checks that the tag still resolves to
// that digest.
func verifyTestImage(ctx context.Context, config *Config, image, tag, digest string) error {
	auth, err := registryDockerAuth(config)
	if err != nil {
		return err
	}
	opts := []remote.Option{remote.WithAuth(auth), remote.WithContext(ctx)}

	byDigest, err := ociname.NewDigest(image + "@" + digest)
	if err != nil {
		return err
	}
	pulled, err := remote.Image(byDigest, opts...)
	if err != nil {
		return fmt.Errorf("error pulling %s: %w", byDigest, err)
	}
	if err := validate.Image(pulled); err != nil {
		return fmt.Errorf("%s does not match what was pushed: %w", byDigest, err)
	}

	byTag, err := ociname.NewTag(image + ":" + tag)
	if err != nil {
		return err
	}
	described, err := remote.Head(byTag, opts...)
	if err != nil {
		return fmt.Errorf("error resolving %s: %w", byTag, err)
	}
	if described.Digest.String() != digest {
		return fmt.Errorf("%s resolves to %s, want the pushed %s", byTag, described.Digest, digest)
	}

	return nil
}

// deleteTestManifest deletes one manifest, image@digest, through the Docker
// registry API.
func deleteTestManifest(ctx context.Context, config *Config, image, digest string) error {
	ref, err := ociname.NewDigest(image + "@" + digest)
	if err != nil {
		return err
	}
	auth, err := registryDockerAuth(config)
	if err != nil {
		return err
	}

	// go-containerregistry asks for push,pull on a delete, and a registry
	// token for push,pull does not let Harbor delete anything. So the delete
	// gets a transport of its own, logged in for the delete action, which
	// remote.Delete uses as it is.
	tr, err := transport.NewWithContext(ctx, ref.Context().Registry, auth, http.DefaultTransport,
		[]string{ref.Context().Scope(registryDeleteAction)})
	if err != nil {
		return fmt.Errorf("error logging in to delete %s: %w", ref, err)
	}

	if err := remote.Delete(ref, remote.WithTransport(tr), remote.WithContext(ctx)); err != nil {
		return fmt.Errorf("error deleting %s: %w", ref, err)
	}

	return nil
}

// deleteRepositoryImages deletes every manifest of every image in a
// repository through the Docker registry API, so that the repository itself
// can then be deleted.
func deleteRepositoryImages(ctx context.Context, config *Config, repository *registrypb.Repository) error {
	client := config.clientRegistry.UnderlyingClient()

	imagesToken := ""
	for {
		images, err := client.ListImages(ctx, &registrypb.ListImagesRequest{
			Parent:    repository.GetName(),
			PageToken: imagesToken,
		})
		if err != nil {
			return fmt.Errorf("error listing the images in %s: %w", repository.GetName(), err)
		}

		for _, image := range images.GetImages() {
			short := image.GetName()[strings.LastIndex(image.GetName(), "/")+1:]
			if err := deleteImageManifests(ctx, config, image.GetName(), repository.GetUri()+"/"+short); err != nil {
				return err
			}
		}

		if images.GetNextPageToken() == "" || images.GetNextPageToken() == imagesToken {
			return nil
		}
		imagesToken = images.GetNextPageToken()
	}
}

func deleteImageManifests(ctx context.Context, config *Config, imageName, image string) error {
	client := config.clientRegistry.UnderlyingClient()

	// Each delete removes a manifest from the listing, so the first page is
	// read again until it comes back empty. The bound stops a manifest the
	// listing keeps returning from holding the sweep forever.
	for round := 0; ; round++ {
		if round == maxManifestDeleteRounds {
			return fmt.Errorf("manifests of %s are still listed after %d rounds of deletes", imageName, round)
		}

		manifests, err := client.ListManifests(ctx, &registrypb.ListManifestsRequest{Parent: imageName})
		if err != nil {
			if isNotFound(err) {
				return nil
			}

			return fmt.Errorf("error listing the manifests of %s: %w", imageName, err)
		}
		if len(manifests.GetManifests()) == 0 {
			return nil
		}

		for _, manifest := range manifests.GetManifests() {
			if err := deleteTestManifest(ctx, config, image, manifest.GetDigest()); err != nil {
				return err
			}
		}
	}
}
