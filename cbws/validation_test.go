package cbws

import (
	"strings"
	"testing"
)

// The permission validators exist because `action` used to be checked with
// validateName(), a project-name pattern that allows hyphens and forbids
// uppercase. That rejected the camelCase actions IAM has served since 2021, so
// the three adoptions of Roles and Permissions as Code could not describe rows
// that already existed. The accepted cases below are therefore not
// hypothetical: every one of them is a production permission.

func TestValidatePermissionAction(t *testing.T) {
	validate := validatePermissionAction()

	t.Run("accepts the actions production already serves", func(t *testing.T) {
		for _, action := range []string{
			// Single lowercase words, which validateName() also allowed.
			"create", "get", "list", "delete", "bind", "check", "use",
			// camelCase, which it did not. These are the four that broke
			// service-management's plan, plus the projects and iam ones.
			"accountUsage",
			"checkPermissions",
			"lookupResourceAccess",
			"generateAccessToken",
			"getIAMPolicy",
			"setIAMPolicy",
			// Digits are permitted anywhere but the first character.
			"createV2",
		} {
			if _, errs := validate(action, "action"); len(errs) != 0 {
				t.Errorf("action %q was rejected: %v", action, errs)
			}
		}
	})

	t.Run("rejects what is not camelCase", func(t *testing.T) {
		for name, action := range map[string]string{
			"an uppercase first letter": "GetIAMPolicy",
			"a hyphen":                  "get-iam-policy",
			"an underscore":             "get_iam_policy",
			"a dot":                     "iam.get",
			"a leading digit":           "2create",
			"whitespace":                "get policy",
			"empty":                     "",
		} {
			if _, errs := validate(action, "action"); len(errs) == 0 {
				t.Errorf("%s: action %q was accepted", name, action)
			}
		}
	})

	t.Run("rejects more than the column holds", func(t *testing.T) {
		// permissions.action is varchar(32) in IAM's schema, so a longer value
		// is refused by the server. Catching it here turns an apply-time error
		// into a plan-time one.
		atLimit := "a" + strings.Repeat("b", PermissionPartMaxLength-1)
		if _, errs := validate(atLimit, "action"); len(errs) != 0 {
			t.Errorf("a %d-character action was rejected: %v", len(atLimit), errs)
		}

		overLimit := atLimit + "c"
		if _, errs := validate(overLimit, "action"); len(errs) == 0 {
			t.Errorf("a %d-character action was accepted; the column holds %d", len(overLimit), PermissionPartMaxLength)
		}
	})

	t.Run("says what the rule actually is", func(t *testing.T) {
		// The old message claimed "must be 6 to 30" while the regex it guarded
		// permitted 1 to 63, which is why a four-character action passed and the
		// error misdescribed the failure.
		_, errs := validate("GetIAMPolicy", "action")
		if len(errs) != 1 {
			t.Fatalf("expected exactly one error, got %d: %v", len(errs), errs)
		}
		if msg := errs[0].Error(); !strings.Contains(msg, "camelCase") {
			t.Errorf("message does not name the rule it enforces: %q", msg)
		}
	})
}

func TestValidatePermissionType(t *testing.T) {
	validate := validatePermissionType()

	t.Run("accepts the types production already serves", func(t *testing.T) {
		for _, entity := range []string{
			"Machine", "Image", "Operation", "Service", "Log", "LogEntry",
			// An all-caps initialism and a digit are both PascalCase here.
			"IAMPolicy", "MachineV2",
		} {
			if _, errs := validate(entity, "type"); len(errs) != 0 {
				t.Errorf("type %q was rejected: %v", entity, errs)
			}
		}
	})

	t.Run("rejects what is not PascalCase", func(t *testing.T) {
		for name, entity := range map[string]string{
			"a lowercase first letter": "machine",
			"a hyphen":                 "Log-Entry",
			"an underscore":            "Log_Entry",
			"a dot":                    "compute.Machine",
			"a leading digit":          "2Machine",
			"whitespace":               "Log Entry",
			"empty":                    "",
		} {
			if _, errs := validate(entity, "type"); len(errs) == 0 {
				t.Errorf("%s: type %q was accepted", name, entity)
			}
		}
	})

	t.Run("rejects more than the column holds", func(t *testing.T) {
		atLimit := "A" + strings.Repeat("b", PermissionPartMaxLength-1)
		if _, errs := validate(atLimit, "type"); len(errs) != 0 {
			t.Errorf("a %d-character type was rejected: %v", len(atLimit), errs)
		}

		overLimit := atLimit + "c"
		if _, errs := validate(overLimit, "type"); len(errs) == 0 {
			t.Errorf("a %d-character type was accepted; the column holds %d", len(overLimit), PermissionPartMaxLength)
		}
	})
}

// TestValidateServiceAgentRole pins the validator to the two shapes service
// management accepts, and in particular to accepting the service-scoped form:
// rejecting it would make the provider the thing blocking that feature.
//
// Ownership is not covered because the validator cannot check it: a
// SchemaValidateFunc sees one attribute and cannot compare the role's service
// with the definition's own `service`. That stays an apply-time error.
func TestValidateServiceAgentRole(t *testing.T) {
	t.Parallel()

	validate := validateServiceAgentRole()

	accepted := map[string]string{
		"a base role":                    "compute.serviceAgent",
		"a single-segment base role":     "serviceAgent",
		"a base role with a hyphen":      "compute-beta.serviceAgent",
		"a base role with an underscore": "compute.service_agent",
		"a scoped role":                  "services/compute.cbws.cloud/roles/serviceAgent",
		"a scoped role, other service":   "services/vpc.cbws.cloud/roles/serviceAgent",
		"a scoped role, dotted role":     "services/vpc.cbws.cloud/roles/vpc.serviceAgent",
	}
	for label, value := range accepted {
		t.Run("accepted/"+label, func(t *testing.T) {
			if _, errs := validate(value, "service_agent_role"); len(errs) != 0 {
				t.Errorf("expected %q to be accepted, got %v", value, errs)
			}
		})
	}

	rejected := map[string]string{
		"the roles/ prefix":             "roles/compute.serviceAgent",
		"a roles/ prefixed base role":   "roles/serviceAgent",
		"a scoped name with no /roles/": "services/compute.cbws.cloud/serviceAgent",
		"a scoped name with no role":    "services/compute.cbws.cloud/roles/",
		"a scoped name with no service": "services//roles/serviceAgent",
		"a service that is not a host":  "services/compute/roles/serviceAgent",
		"a bare name with a slash":      "compute.cbws.cloud/serviceAgent",
		"a leading digit":               "1compute.serviceAgent",
		"an empty segment":              "compute..serviceAgent",
		"a trailing dot":                "compute.serviceAgent.",
		"a space":                       "compute serviceAgent",
	}
	for label, value := range rejected {
		t.Run("rejected/"+label, func(t *testing.T) {
			if _, errs := validate(value, "service_agent_role"); len(errs) == 0 {
				t.Errorf("expected %q to be rejected", value)
			}
		})
	}

	// The roles/ prefix is the mistake most likely to be made, so its message
	// has to name both replacements rather than just say "invalid".
	t.Run("the roles/ message names both shapes", func(t *testing.T) {
		_, errs := validate("roles/compute.serviceAgent", "service_agent_role")
		if len(errs) != 1 {
			t.Fatalf("expected one error, got %v", errs)
		}
		msg := errs[0].Error()
		for _, want := range []string{"roles/ prefix", "compute.serviceAgent", "services/compute.cbws.cloud/roles/serviceAgent"} {
			if !strings.Contains(msg, want) {
				t.Errorf("message should mention %q, got: %s", want, msg)
			}
		}
	})

	// Over the server's maxServiceAgentValueLength.
	t.Run("rejected/too long", func(t *testing.T) {
		long := "a" + strings.Repeat("b", ServiceAgentValueMaxLength)
		if _, errs := validate(long, "service_agent_role"); len(errs) == 0 {
			t.Errorf("expected a value of %d characters to be rejected", len(long))
		}
	})
}

// The two project validators were added after an over-long display name was
// refused by the API at apply time, having passed the plan: the project id was
// checked in shape but not in length, and the display name was not checked at
// all. The limits are what the projects API accepts.

func TestValidateProjectDisplayName(t *testing.T) {
	validate := validateProjectDisplayName()

	t.Run("accepts a value the column holds", func(t *testing.T) {
		for name, value := range map[string]string{
			"empty, since the attribute is optional": "",
			"an ordinary label":                      "Terraform Acceptance Tests",
			"exactly the limit":                      strings.Repeat("a", ProjectDisplayNameMaxLength),
		} {
			if _, errs := validate(value, "display_name"); len(errs) != 0 {
				t.Errorf("%s: %d characters were rejected: %v", name, len([]rune(value)), errs)
			}
		}
	})

	t.Run("rejects more than the column holds", func(t *testing.T) {
		if _, errs := validate(strings.Repeat("a", ProjectDisplayNameMaxLength+1), "display_name"); len(errs) == 0 {
			t.Errorf("%d characters were accepted", ProjectDisplayNameMaxLength+1)
		}
	})

	// Counting bytes would refuse a name that fits, which is why the validator
	// counts runes. Two hundred non-ASCII characters are 400 bytes and well
	// within the limit.
	t.Run("counts characters and not bytes", func(t *testing.T) {
		value := strings.Repeat("é", 200)
		if _, errs := validate(value, "display_name"); len(errs) != 0 {
			t.Errorf("a 200-character name of %d bytes was rejected: %v", len(value), errs)
		}
	})
}

func TestValidateProjectName(t *testing.T) {
	validate := validateProjectName()

	t.Run("accepts a project id the column holds", func(t *testing.T) {
		for _, value := range []string{
			"marlinc-test",
			"calisthenics-family-production",
			// What the acceptance tests generate, which is the longest id this
			// provider creates on its own.
			"tf-test-3603748061307686107",
			strings.Repeat("a", ProjectNameMaxLength),
		} {
			if _, errs := validate(value, "project"); len(errs) != 0 {
				t.Errorf("project id %q was rejected: %v", value, errs)
			}
		}
	})

	// The pattern permits 63-character labels, so before the length check a
	// value the API will not accept passed the plan and failed the apply.
	t.Run("rejects more than the column holds", func(t *testing.T) {
		if _, errs := validate(strings.Repeat("a", ProjectNameMaxLength+1), "project"); len(errs) == 0 {
			t.Errorf("a %d character project id was accepted", ProjectNameMaxLength+1)
		}
	})
}
