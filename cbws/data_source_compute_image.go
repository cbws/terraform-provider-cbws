package cbws

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// dataSourceComputeImage looks up one boot image by name, or by the project and
// short name that make up its name.
//
// It exists so that a boot image stops being a literal string.
// cbws_compute_machine.image takes a full resource name, nothing checks it until
// apply, and the project segment is not the project the machine is built in: the
// platform's images live in a project of their own. Reading the image resolves
// the reference at plan time and puts the project segment somewhere a reader can
// see it.
func dataSourceComputeImage() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a boot image offered by the compute service, so that a " +
			"configuration naming one fails at plan time if it does not exist rather than at " +
			"apply. Give either the full `name`, `projects/{project}/images/{image}`, or the " +
			"`project` and `image` separately. An image family, " +
			"`projects/{project}/families/{family}`, is not a name this resolves: the compute " +
			"API has no lookup that reads one, and `cbws_compute_machine` refuses it too, so " +
			"pick a concrete image.",

		ReadContext: withDiag(dataSourceComputeImageRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ExactlyOneOf: []string{"name", "image"},
				Description: "The image's full resource name, `projects/{project}/images/{image}`, " +
					"for example `projects/undercloud/images/ubuntu-2404-lts`. This is the value " +
					"`cbws_compute_machine.image` takes. Give this or `project` and `image`, not " +
					"both.",
			},
			// Deliberately not defaulted from the provider's `project`, which
			// every managed resource in this provider does through getProject.
			// An image's project is part of its identity rather than the
			// ambient project a resource is created in: the platform's images
			// belong to a project of their own, so falling back to the caller's
			// project would resolve a name nobody meant and report the image as
			// missing.
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				RequiredWith: []string{"image"},
				Description: "The project holding the image, for example `undercloud`, which is " +
					"where the platform's own images live. Taken from `name` when that is given. " +
					"Not defaulted from the provider's `project`, because an image belongs to " +
					"whichever project published it rather than to the project a machine is built " +
					"in.",
			},
			"image": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				RequiredWith: []string{"project"},
				Description: "The image's short name, for example `ubuntu-2404-lts`. Taken from " +
					"`name` when that is given.",
			},
		},
	}
}

// imageName renders an image's resource name from the project and the short
// name.
func imageName(project, image string) string {
	return fmt.Sprintf("projects/%s/images/%s", project, image)
}

// parseImageName splits an image's resource name into the project publishing it
// and its short name.
//
// The literal segments are matched rather than counted alone, so a name of some
// other resource with four segments is refused instead of being taken apart into
// two meaningless halves. Compute's own handler checks the same two segments but
// accepts an empty one; an empty project or short name is rejected here, because
// it can only have come from an attribute that was left blank and the Get it
// would produce could never resolve.
//
// `images` is the only collection accepted. The doc comment on Machine.image
// offers `projects/{project}/families/{family}` as an alternative spelling, but
// nothing serves it: GetImage and ListImages are both keyed on an image, there
// is no RPC that reads a family, and compute's own machine create matches the
// image form alone and refuses anything else. Accepting it here would resolve a
// name that the resource it feeds would then reject.
func parseImageName(name string) (project, image string, err error) {
	split := strings.Split(name, "/")

	if len(split) != 4 || split[0] != "projects" || split[2] != "images" || split[1] == "" || split[3] == "" {
		return "", "", status.Error(codes.InvalidArgument,
			"name should be in format of projects/{project}/images/{image}")
	}

	return split[1], split[3], nil
}

func dataSourceComputeImageRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	name := d.Get("name").(string)
	if name == "" {
		name = imageName(d.Get("project").(string), d.Get("image").(string))
	}

	// Parsing what was given, or what was just assembled, is also what rejects
	// a project or a short name carrying a slash: either one changes the
	// segment count.
	project, image, err := parseImageName(name)
	if err != nil {
		return err
	}

	// The answer is discarded, which is not an oversight: the call is made for
	// its existence check. Image carries `name`, `parent` and `family`.
	// `parent` is exactly `projects/{project}`, which the name already says,
	// and `family` is never filled in by compute, so an attribute for it would
	// read back empty on every image and be worse than no attribute at all.
	//
	// No ReadMask either. Compute reads the mask on neither image RPC, so
	// sending one would be a request field nothing on the other side looks at.
	if _, err := config.clientCompute.UnderlyingClient().GetImage(ctx, &computepb.GetImageRequest{
		Name: name,
	}); err != nil {
		// The opposite of what a managed resource does with the same code. A
		// resource reads NotFound as drift and clears its ID; a data source has
		// no state to reconcile, and every reference to it is a reference to
		// something that does not exist, so it has to fail the plan.
		if isNotFound(err) {
			return fmt.Errorf("image %s could not be found: %w", name, err)
		}

		return err
	}

	d.SetId(name)

	// `project` and `image` come out of the name rather than off the message,
	// so the three attributes and the ID can never disagree with each other.
	if err := d.Set("name", name); err != nil {
		return err
	}
	if err := d.Set("project", project); err != nil {
		return err
	}

	return d.Set("image", image)
}
