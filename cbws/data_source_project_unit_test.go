package cbws

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParseProjectName(t *testing.T) {
	project, err := parseProjectName("projects/marlinc-test")
	if err != nil {
		t.Fatalf("parseProjectName: %v", err)
	}
	if project != "marlinc-test" {
		t.Errorf("got %q, want the short name", project)
	}
}

// The near misses are the point of matching the collection segment literally
// rather than counting segments alone. Two segments is the commonest shape a
// CBWS resource name has, so a zone, an organization or a service would all pass
// a count-only check and come back as a short name that means nothing.
//
// The empty cases matter for a sharper reason: `projects/` is what an unset
// attribute assembles, and the platform answers that with a permission failure
// on a resource nobody owns, which reads as though the caller's grants were at
// fault rather than the request.
func TestParseProjectNameRejectsOtherShapes(t *testing.T) {
	for label, name := range map[string]string{
		"an organization name":     "organizations/192ef6fe-1cf2-11eb-b2a0-63506a2476e4",
		"a zone name":              "zones/nl-ein-1",
		"a service name":           "services/compute.cbws.cloud",
		"the singular of projects": "project/marlinc-test",
		"a child of the project":   "projects/marlinc-test/machines/web",
		"no project":               "projects/",
		"nothing but a separator":  "/",
		"the short name alone":     "marlinc-test",
		"a leading slash":          "/projects/marlinc-test",
		"a trailing slash":         "projects/marlinc-test/",
		"empty":                    "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := parseProjectName(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

func TestParseOrganizationName(t *testing.T) {
	organization, err := parseOrganizationName("organizations/192ef6fe-1cf2-11eb-b2a0-63506a2476e4")
	if err != nil {
		t.Fatalf("parseOrganizationName: %v", err)
	}
	if organization != "192ef6fe-1cf2-11eb-b2a0-63506a2476e4" {
		t.Errorf("got %q, want the organization id", organization)
	}
}

// A project's organization is the one field of the message the data source
// cannot simply hand on: the resource, the provider argument and this attribute
// all carry the bare id. Splitting it is only safe while the service spells the
// name the way it is read here, so a different spelling has to be reported
// rather than indexed into.
func TestParseOrganizationNameRejectsOtherShapes(t *testing.T) {
	for label, name := range map[string]string{
		"a project name":                "projects/marlinc-test",
		"the singular of organizations": "organization/192ef6fe-1cf2-11eb-b2a0-63506a2476e4",
		"a full URI":                    organizationParent("192ef6fe-1cf2-11eb-b2a0-63506a2476e4"),
		"no organization":               "organizations/",
		"the id alone":                  "192ef6fe-1cf2-11eb-b2a0-63506a2476e4",
		"empty":                         "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := parseOrganizationName(name); err == nil {
				t.Fatalf("expected %q to be rejected", name)
			} else if got := status.Code(err); got != codes.InvalidArgument {
				t.Errorf("got %s, want InvalidArgument", got)
			}
		})
	}
}

// The two halves have to compose, because the read assembles a name out of the
// short name and parses it straight back as its only check on what it is about
// to send.
func TestProjectResourceNameRoundTrip(t *testing.T) {
	name := projectResourceName("marlinc-test")
	if name != "projects/marlinc-test" {
		t.Fatalf("got %q, want the assembled resource name", name)
	}

	project, err := parseProjectName(name)
	if err != nil {
		t.Fatalf("parseProjectName: %v", err)
	}
	if project != "marlinc-test" {
		t.Errorf("got %q, want the short name back", project)
	}
}

// A short name carrying a slash, or resolving to nothing, is what the round trip
// is relied on to catch. There is no schema validator on the attribute, and the
// provider-level fallback the attribute can resolve to is never run through one
// in any case.
func TestProjectResourceNameRoundTripRejectsASlash(t *testing.T) {
	for label, project := range map[string]string{
		"a resource name as the short name": "projects/marlinc-test",
		"a child path":                      "marlinc-test/machines/web",
		"empty":                             "",
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := parseProjectName(projectResourceName(project)); err == nil {
				t.Errorf("expected project %q to be rejected", project)
			}
		})
	}
}

// fakeResourceData is the smallest TerraformResourceData getProject can be
// pointed at, which is why that helper takes the interface rather than
// *schema.ResourceData.
//
// GetOk reports an empty string as unset, matching the SDK: that is the case the
// fallback turns on, so a fake that called it set would test nothing.
type fakeResourceData struct {
	values map[string]interface{}
}

func (f fakeResourceData) HasChange(string) bool { return false }

func (f fakeResourceData) GetOkExists(key string) (interface{}, bool) { return f.GetOk(key) }

func (f fakeResourceData) GetOk(key string) (interface{}, bool) {
	value, found := f.values[key]
	if !found {
		return nil, false
	}
	if text, isText := value.(string); isText && text == "" {
		return value, false
	}

	return value, true
}

func (f fakeResourceData) Get(key string) interface{} { return f.values[key] }

func (f fakeResourceData) Set(string, interface{}) error { return nil }

func (f fakeResourceData) SetId(string) {}

func (f fakeResourceData) Id() string { return "" }

// cbws_project's `project` is defaulted from the provider's, which the compute
// image and machine type data sources deliberately refuse to do. The decision
// goes the other way here because the subject is the ambient concept itself: an
// image belongs to whichever project published it, but the project a
// configuration is operating in is precisely what the provider argument names,
// so `data "cbws_project" "current" {}` has to resolve to it.
//
// The fallback lives in getProject rather than in a schema Default, so both
// halves are pinned: that the attribute carries no default of its own, and that
// the read path it goes through really does fall back.
func TestProjectDataSourceDefaultsTheProject(t *testing.T) {
	attribute := dataSourceProject().Schema["project"]
	if attribute == nil {
		t.Fatal("cbws_project does not expose project at all")
	}
	if !attribute.Optional {
		t.Error("project must stay optional, or an empty block cannot be written")
	}
	if attribute.Required {
		t.Error("project must not be required")
	}
	if attribute.Default != nil || attribute.DefaultFunc != nil {
		t.Error("project must carry no schema default: the fallback is getProject's")
	}
	if !strings.Contains(attribute.Description, "Defaults to the provider's") {
		t.Errorf("project does not say it is defaulted:\n%s", attribute.Description)
	}

	config := &Config{Project: "provider-level"}

	t.Run("the attribute wins when it is set", func(t *testing.T) {
		got, err := getProject(fakeResourceData{values: map[string]interface{}{
			"project": "named-in-the-block",
		}}, config)
		if err != nil {
			t.Fatalf("getProject: %v", err)
		}
		if got != "named-in-the-block" {
			t.Errorf("got %q, want the value from the block", got)
		}
	})

	t.Run("the provider's project fills in when it is not", func(t *testing.T) {
		got, err := getProject(fakeResourceData{values: map[string]interface{}{
			"project": "",
		}}, config)
		if err != nil {
			t.Fatalf("getProject: %v", err)
		}
		if got != "provider-level" {
			t.Errorf("got %q, want the provider's project", got)
		}
	})

	t.Run("neither is an error rather than a read of projects/", func(t *testing.T) {
		if _, err := getProject(fakeResourceData{values: map[string]interface{}{
			"project": "",
		}}, &Config{}); err == nil {
			t.Error("expected an error when no project is set anywhere")
		}
	})
}

// The full resource name is not a second way in, and that absence is deliberate.
// The compute data sources pair `name` with ExactlyOneOf, which requires one of
// the pair to be set in the configuration, and an empty block has to stay legal
// here so the provider's project can fill in.
func TestProjectDataSourceTakesOnlyTheShortName(t *testing.T) {
	schemaMap := dataSourceProject().Schema

	for _, attribute := range []string{"name", "display_name", "organization", "unique_id"} {
		found := schemaMap[attribute]
		if found == nil {
			t.Fatalf("%s is not declared", attribute)
		}
		if found.Optional || found.Required {
			t.Errorf("%s must stay computed only: project is the single input", attribute)
		}
	}

	if got := schemaMap["project"].ExactlyOneOf; len(got) != 0 {
		t.Errorf("project must carry no ExactlyOneOf, got %v", got)
	}
}

// Every field the Project message has backs an attribute, and the message has
// exactly four. An attribute for anything else would read back empty on every
// project, and a field left without one would be a value the provider fetched
// and threw away.
func TestProjectDataSourceExposesEveryField(t *testing.T) {
	want := map[string]bool{
		"project":      true,
		"name":         true,
		"display_name": true,
		"organization": true,
		"unique_id":    true,
	}

	for attribute := range dataSourceProject().Schema {
		if !want[attribute] {
			t.Errorf("%s is declared, but Project carries no such field", attribute)
		}
		delete(want, attribute)
	}

	for attribute := range want {
		t.Errorf("%s is missing", attribute)
	}
}

// What the platform answers for a project that cannot be read is the one thing
// about this data source a reader cannot work out from the schema, and the two
// codes mean different things: the permission check runs before the lookup, so
// an unclaimed name and a project the caller may not see are both denied, while
// NotFound is the narrower answer. The page has to say so, or a denial reads as
// a typo.
func TestDataSourceProjectDocumentsBothRefusals(t *testing.T) {
	data := dataSourceProject()

	for _, want := range []string{"plan time", "PermissionDenied", "NotFound"} {
		if !strings.Contains(data.Description, want) {
			t.Errorf("the description does not mention %q:\n%s", want, data.Description)
		}
	}
}
