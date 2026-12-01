package cbws

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParseImageName(t *testing.T) {
	project, image, err := parseImageName("projects/undercloud/images/ubuntu-2404-lts")
	if err != nil {
		t.Fatalf("parseImageName: %v", err)
	}
	if project != "undercloud" || image != "ubuntu-2404-lts" {
		t.Errorf("got (%q, %q), want the project and the image", project, image)
	}
}

// The near misses are the point of the literal segment checks. Compute's own
// handler counts the segments and matches the same two literals but accepts an
// empty one, so `projects//images/x` reaches it and resolves to nothing; the
// empty cases below are refused here instead, because an empty segment can only
// have come from an attribute left blank.
//
// A machine name is in the list because it shares the `projects/{project}`
// prefix and the segment count: taking one would put a name in state that no
// later GetImage can resolve.
//
// An image family is there for a sharper reason. The doc comment on
// Machine.image offers it as an alternative spelling, so it is the near miss a
// reader is most likely to try, and nothing serves it: no RPC reads a family and
// compute's machine create matches the image form alone. Accepting it would
// resolve a name the resource it feeds would then reject.
func TestParseImageNameRejectsOtherShapes(t *testing.T) {
	for label, name := range map[string]string{
		"a machine name":         "projects/my-project/machines/web",
		"an image family":        "projects/undercloud/families/ubuntu-2204-lts",
		"a machine type name":    "zones/nl-ein-1/types/g4.16",
		"the singular of images": "projects/undercloud/image/ubuntu-2404-lts",
		"a plural of projects":   "project/undercloud/images/ubuntu-2404-lts",
		"the parent alone":       "projects/undercloud",
		"no project":             "projects//images/ubuntu-2404-lts",
		"no image":               "projects/undercloud/images/",
		"nothing but separators": "///",
		"too few segments":       "projects/undercloud/images",
		"too many segments":      "projects/undercloud/images/ubuntu-2404-lts/extra",
		"the short name alone":   "ubuntu-2404-lts",
		"a leading slash":        "/projects/undercloud/images/ubuntu-2404-lts",
		"a trailing slash":       "projects/undercloud/images/ubuntu-2404-lts/",
		"empty":                  "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, err := parseImageName(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

// The two halves have to compose, because the data source assembles a name out
// of `project` and `image` and then parses it straight back to fill them in.
func TestImageNameRoundTrip(t *testing.T) {
	name := imageName("undercloud", "windows-server-2022-standard-desktop")
	if name != "projects/undercloud/images/windows-server-2022-standard-desktop" {
		t.Fatalf("got %q, want the assembled resource name", name)
	}

	project, image, err := parseImageName(name)
	if err != nil {
		t.Fatalf("parseImageName: %v", err)
	}
	if project != "undercloud" || image != "windows-server-2022-standard-desktop" {
		t.Errorf("got (%q, %q), want the project and the image back", project, image)
	}
}

// A project or an image carrying a slash is what the round trip is relied on to
// catch: there is no separate validator on either attribute, because the
// provider does not know which projects publish images.
func TestImageNameRoundTripRejectsASlash(t *testing.T) {
	for label, parts := range map[string][2]string{
		"a parent as the project":      {"projects/undercloud", "ubuntu-2404-lts"},
		"a resource name as the image": {"undercloud", "images/ubuntu-2404-lts"},
		"an empty project":             {"", "ubuntu-2404-lts"},
		"an empty image":               {"undercloud", ""},
	} {
		t.Run(label, func(t *testing.T) {
			if _, _, err := parseImageName(imageName(parts[0], parts[1])); err == nil {
				t.Errorf("expected project %q and image %q to be rejected", parts[0], parts[1])
			}
		})
	}
}

func TestImagesParent(t *testing.T) {
	if got := imagesParent("undercloud"); got != "projects/undercloud" {
		t.Errorf("got %q, want projects/undercloud", got)
	}
}

// `project` must not acquire a default, on either data source. The platform's
// images live in a project of their own, so a fallback to the provider's
// `project` would silently ask about the wrong catalogue: the singular would
// report a real image as missing, and the plural would return an empty list or
// a refusal. Neither failure names the substitution as the cause, which is why
// the absence is asserted rather than left to review.
func TestImageDataSourcesDoNotDefaultTheProject(t *testing.T) {
	for dataSource, attribute := range map[string]*schema.Schema{
		"cbws_compute_image":  dataSourceComputeImage().Schema["project"],
		"cbws_compute_images": dataSourceComputeImages().Schema["project"],
	} {
		t.Run(dataSource, func(t *testing.T) {
			if attribute == nil {
				t.Fatalf("%s does not expose project at all", dataSource)
			}
			if !attribute.Optional {
				t.Errorf("%s project must stay optional", dataSource)
			}
			if attribute.Default != nil || attribute.DefaultFunc != nil {
				t.Errorf("%s project must carry no default", dataSource)
			}
			if !strings.Contains(attribute.Description, "Not defaulted from the provider's") {
				t.Errorf("%s project does not say it is not defaulted:\n%s",
					dataSource, attribute.Description)
			}
		})
	}
}

// Image carries name, parent and family, and compute fills in only the first
// two: ConvertImage never touches Family. An attribute that reads back empty on
// every image is worse than no attribute, so neither data source may grow one
// until the service populates it.
func TestImageDataSourcesExposeNoFamily(t *testing.T) {
	elem, ok := dataSourceComputeImages().Schema["images"].Elem.(*schema.Resource)
	if !ok {
		t.Fatal("images should hold a resource element")
	}

	for dataSource, attributes := range map[string]map[string]*schema.Schema{
		"cbws_compute_image":  dataSourceComputeImage().Schema,
		"cbws_compute_images": elem.Schema,
	} {
		t.Run(dataSource, func(t *testing.T) {
			if _, found := attributes["family"]; found {
				t.Error("family is declared, but the service never populates it")
			}
			if _, found := attributes["parent"]; found {
				t.Error("parent is declared, but it is exactly what project already says")
			}
		})
	}
}

// The failure mode this guards is the whole reason the data source exists: a
// reference that resolves to nothing has to stop the plan, so the page must not
// leave a reader expecting an apply-time error.
func TestDataSourceComputeImageDocumentsPlanTimeFailure(t *testing.T) {
	data := dataSourceComputeImage()

	for _, want := range []string{"plan time", "projects/{project}/images/{image}"} {
		if !strings.Contains(data.Description, want) {
			t.Errorf("the description does not mention %q:\n%s", want, data.Description)
		}
	}
}
