package cbws

import (
	"context"
	"strings"
	"time"

	"github.com/cbws/go-pagination"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	computepb "go.cbws.cloud/api/compute/v1alpha1"
	computesdk "go.cbws.cloud/sdk/cbws/compute/v1alpha1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// platformImagesID is the ID a listing of the platform catalogue takes.
//
// A listing with no parent is served out of whichever project the platform
// publishes its images from, and which project that is is the service's to
// change. Writing that project into the ID would make the ID move when the
// platform moved its catalogue, so the unqualified case gets an unqualified ID.
const platformImagesID = "images"

// dataSourceComputeImages lists the boot images on offer.
//
// The singular data source answers "is this image real"; this one answers "what
// can I boot", which is what a configuration needs before it can pick an image
// at all, and what makes the catalogue readable as an output rather than looked
// up in a browser.
func dataSourceComputeImages() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the boot images on offer, by name. With no `project` this is the " +
			"platform's own catalogue, which is what `cbws_compute_machine.image` normally names; " +
			"with a `project` it is the images that project publishes. Use `cbws_compute_image` " +
			"to resolve a single image by name.",

		ReadContext: withDiag(dataSourceComputeImagesRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			// Optional and left unset by default, rather than defaulted from
			// the provider's `project` the way a managed resource's is. The
			// service serves its own catalogue when no parent is given, and
			// checks the caller's access when one is, so sending the ambient
			// project would turn the common read into an empty list or a
			// refusal.
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "The project whose images to list. Leave it unset for the platform " +
					"catalogue, which is the usual case. Naming a project is checked where the " +
					"catalogue is not: the caller needs `compute.cbws.cloud/Image/list` on that " +
					"project and the compute service has to be enabled on it, so a caller who " +
					"reads the catalogue without trouble can still be refused on a project of " +
					"their own. Not defaulted from the provider's `project`: an image belongs " +
					"to whichever project published it rather than to the project a machine is " +
					"built in.",
			},
			"images": {
				Type:     schema.TypeList,
				Computed: true,
				// The per-attribute descriptions below do not reach the
				// generated page: a computed list of a resource element is an
				// object type over the protocol, and the nested descriptions
				// are dropped with it. Anything a reader must know about an
				// entry has to be said here as well.
				Description: "The images on offer, in the order the service returns them, which " +
					"is by ascending name. Each entry carries `name`, `project` and `image`. " +
					"There is nothing else to carry: the service fills in only the resource " +
					"name and the project, and the image family it could report is left empty " +
					"on every image.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "The image's full resource name, " +
								"`projects/{project}/images/{image}`. This is the value " +
								"`cbws_compute_machine.image` takes.",
						},
						"project": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The project publishing the image.",
						},
						"image": {
							Type:     schema.TypeString,
							Computed: true,
							Description: "The image's short name, for example " +
								"`ubuntu-2404-lts`.",
						},
					},
				},
			},
		},
	}
}

// imagesParent renders the parent a ListImages takes.
func imagesParent(project string) string {
	return "projects/" + project
}

// imagesIn narrows a ListImages to one project.
//
// The SDK's PaginateImages sets no parent, which is the request the platform
// catalogue is served for, so this is only applied when a project was asked for.
type imagesIn struct {
	parent string
}

func (o imagesIn) Apply(r *computepb.ListImagesRequest) {
	r.Parent = o.parent
}

func dataSourceComputeImagesRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project := d.Get("project").(string)
	if strings.Contains(project, "/") {
		return status.Error(codes.InvalidArgument,
			"project should be a single project such as undercloud, not a resource name")
	}

	id := platformImagesID

	var opts []computesdk.PaginateImagesOption
	if project != "" {
		parent := imagesParent(project)
		id = parent + "/images"
		opts = append(opts, imagesIn{parent: parent})
	}

	// Iterate drains the paginator. The service defaults to ten images a page
	// and already serves more than that, so reading only the first page would
	// silently hide most of the catalogue and a configuration picking from the
	// list would never learn why.
	edges, err := pagination.Iterate(ctx, config.clientCompute.PaginateImages(opts...))
	if err != nil {
		return err
	}

	images := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		found, ok := edge.Node.(*computepb.Image)
		if !ok {
			return status.Errorf(codes.Internal,
				"listing images returned a %T where an image was expected", edge.Node)
		}

		// A listed name is parsed rather than trusted, so `project` and `image`
		// are only ever the halves they claim to be. A name the provider cannot
		// read leaves both empty instead of failing the whole listing: the name
		// itself is still true, and refusing the catalogue outright because one
		// entry is odd helps nobody.
		entryProject, entryImage, _ := parseImageName(found.GetName())

		images = append(images, map[string]interface{}{
			"name":    found.GetName(),
			"project": entryProject,
			"image":   entryImage,
		})
	}

	// The collection asked for, not a hash of the answer: the ID has to stay
	// the same across reads of the same catalogue, and the catalogue itself
	// changes without anything in the configuration changing.
	d.SetId(id)

	return d.Set("images", images)
}
