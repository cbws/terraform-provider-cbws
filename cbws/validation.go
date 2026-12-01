package cbws

import (
	"fmt"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"net/netip"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	ProjectRegex  = "(?:(?:[-a-z0-9]{1,63}\\.)*(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?):)?(?:[0-9]{1,19}|(?:[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?))"
	NameRegex     = "(?:(?:[-a-z0-9]{1,63}\\.)*(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?):)?(?:[0-9]{1,19}|(?:[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?))"
	HostnameRegex = "(([a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9\\-]*[a-zA-Z0-9])\\.)*([A-Za-z0-9]|[A-Za-z0-9][A-Za-z0-9\\-]*[A-Za-z0-9])"

	// PermissionActionRegex and PermissionTypeRegex describe the two halves of a
	// permission's short name, `{type}.{action}`. Actions are camelCase
	// (`create`, `getIAMPolicy`) and types are PascalCase (`Machine`,
	// `LogEntry`), which is the convention IAM itself has served since 2021.
	PermissionActionRegex = "[a-z][a-zA-Z0-9]*"
	PermissionTypeRegex   = "[A-Z][A-Za-z0-9]*"

	// VpcNameRegex is what the vpc service accepts for a VPC and for a private
	// network: its vpcNameRegex and privateNetworkNameRegex are both this
	// pattern. Note it allows uppercase and a leading digit, unlike the
	// project and RFC 1035 patterns above, and forbids a trailing hyphen.
	VpcNameRegex = "[a-zA-Z0-9-]*[a-zA-Z0-9]"

	RFC1035NameTemplate = "[a-z](?:[-a-z0-9]{%d,%d}[a-z0-9])"

	// ServiceHostnameRegex is the shape of a service's API hostname, the name a
	// service definition is registered under and is known by everywhere else on
	// the platform: at least two dot-separated lowercase labels, no scheme and
	// no port.
	//
	// Deliberately not HostnameRegex, which accepts uppercase and a single
	// label. This one mirrors service-management's own serviceNamePattern, so a
	// name that service would refuse fails at plan time rather than at apply.
	ServiceHostnameRegex = "[a-z0-9]([a-z0-9-]*[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+"

	// ServiceAgentDomainLabelRegex is the shape of the domain label a service's
	// agents are named under, `service-{consumer}@{label}.agent.cbws.cloud`.
	// One lowercase label, or several: the server accepts a dotted value as
	// well, and validating more strictly here would refuse a definition the API
	// would take.
	ServiceAgentDomainLabelRegex = "[a-z0-9]([a-z0-9-]*[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*"

	// RoleNameRegex is the shape of a role's own name, which is the same
	// identifier in both spellings a service agent role may take: the whole of a
	// base role name such as `compute.serviceAgent`, and the last segment of
	// `services/compute.cbws.cloud/roles/serviceAgent`. Dots are allowed because
	// base roles are named after the service that defines them; a slash is not,
	// which is what stops a half-written resource name passing as a bare name.
	//
	// Mirrors the role-name rule the service registry enforces server-side.
	RoleNameRegex = "[a-zA-Z][a-zA-Z0-9_-]*(\\.[a-zA-Z][a-zA-Z0-9_-]*)*"

	// ServiceAgentValueMaxLength caps `service_agent_role` and
	// `service_agent_domain_label`, matching maxServiceAgentValueLength in
	// service-management.
	ServiceAgentValueMaxLength = 128

	// ServiceNameMaxLength is the width of `services.name` in
	// service-management's schema, which is varchar(64).
	ServiceNameMaxLength = 64

	// PermissionPartMaxLength is the width of both `permissions.type` and
	// `permissions.action` in IAM's schema, which are `varchar(32)`. A longer
	// value is rejected by the server, so catching it at plan time is cheaper.
	PermissionPartMaxLength = 32

	// ProjectNameMaxLength and ProjectDisplayNameMaxLength are the limits the
	// projects API accepts for a project id and its display name. A longer
	// value is refused, so checking here fails the plan rather than the apply.
	ProjectNameMaxLength        = 32
	ProjectDisplayNameMaxLength = 255

	// FolderDisplayNameMaxLength mirrors the projects API's limit: 1 to 30
	// letters, digits, spaces, hyphens and underscores, starting and ending with
	// a letter or digit.
	FolderDisplayNameMaxLength = 30
)

// folderDisplayNameRegex mirrors the projects API's displayName pattern
// exactly, so a name this provider accepts is never refused by the server for
// its shape.
var folderDisplayNameRegex = regexp.MustCompile(`^[\p{L}\p{N}]([\p{L}\p{N} _-]{0,28}[\p{L}\p{N}])?$`)

func validateFolderDisplayName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !folderDisplayNameRegex.MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q must be 1 to %d letters, digits, spaces, hyphens and underscores, starting and ending with a letter or digit, got %q",
				k, FolderDisplayNameMaxLength, value))
		}

		return
	}
}

// folderParentRegex is what a folder's parent may be: an organization or
// another folder, each named by UUID.
var folderParentRegex = regexp.MustCompile(`^(?:organizations|folders)/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validateFolderParent() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !folderParentRegex.MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q must be organizations/{uuid} or folders/{uuid}, got %q", k, value))
		}

		return
	}
}

func validateRegexp(re string) schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)
		if !regexp.MustCompile(re).MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) doesn't match regexp %q", k, value, re))
		}

		return
	}
}

func validateProjectName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + ProjectRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q project name must be 6 to 30 with lowercase letters, digits, hyphens and start with a letter. Trailing hyphens are prohibited", value))
		}

		// The pattern above allows 63-character labels, which the API does not
		// accept. Counted in characters rather than bytes: the pattern already
		// confines this one to ASCII, but the two length checks here should not
		// disagree about what a character is.
		if n := utf8.RuneCountInString(value); n > ProjectNameMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q project name must be at most %d characters, got %d", value, ProjectNameMaxLength, n))
		}

		return
	}
}

// validateProjectDisplayName caps a project's human-readable label at what the
// API accepts. Unlike the project id this one is free text, so the count has to
// be in characters: len() would refuse a name that fits for no reason other
// than not being ASCII.
func validateProjectDisplayName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if n := utf8.RuneCountInString(value); n > ProjectDisplayNameMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q display name must be at most %d characters, got %d", k, ProjectDisplayNameMaxLength, n))
		}

		return
	}
}

func validateName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + NameRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q name must be 6 to 30 with lowercase letters, digits, hyphens and start with a letter. Trailing hyphens are prohibited", value))
		}
		return
	}
}

// validatePermissionAction validates the `action` half of a permission's short
// name. It is deliberately not validateName(): that is a project-name pattern
// which allows hyphens and forbids uppercase, so it rejected every camelCase
// action IAM already serves, `getIAMPolicy` and `generateAccessToken` among
// them.
func validatePermissionAction() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + PermissionActionRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q action must be camelCase: start with a lowercase letter, then letters and digits only, for example \"create\" or \"getIAMPolicy\"", value))

			return
		}

		if len(value) > PermissionPartMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q action must be at most %d characters, got %d", value, PermissionPartMaxLength, len(value)))
		}

		return
	}
}

// validatePermissionType validates the `type` half of a permission's short
// name, the resource type the action acts on.
func validatePermissionType() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + PermissionTypeRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q type must be PascalCase: start with an uppercase letter, then letters and digits only, for example \"Machine\" or \"LogEntry\"", value))

			return
		}

		if len(value) > PermissionPartMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q type must be at most %d characters, got %d", value, PermissionPartMaxLength, len(value)))
		}

		return
	}
}

func validateHostname() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + HostnameRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q name must be a valid hostname", value))
		}
		return
	}
}

func validateRFC1035Name(min, max int) schema.SchemaValidateFunc {
	if min < 2 || max < min {
		return func(i interface{}, k string) (s []string, errors []error) {
			if min < 2 {
				errors = append(errors, fmt.Errorf("min must be at least 2. Got: %d", min))
			}
			if max < min {
				errors = append(errors, fmt.Errorf("max must greater than min. Got [%d, %d]", min, max))
			}
			return
		}
	}

	return validateRegexp(fmt.Sprintf("^"+RFC1035NameTemplate+"$", min-2, max-2))
}

// validatePermissionReference validates a permission written the way IAM's
// permission checks spell one, `{service}/{Type}/{action}`, for example
// `compute.cbws.cloud/Machine/create`.
//
// Note that this is *not* a permission's resource name. The same permission is
// `services/compute.cbws.cloud/permissions/Machine.create` when addressed as a
// resource, which is what GetPermission takes and what a role lists. The two
// spellings coexist, and sending the wrong one to TestPermissions is an
// InvalidArgument naming every offending entry at once. Catching it at plan
// time is cheaper, and the `reference` attribute of the `cbws_iam_permission`
// data source produces this form from the other one.
//
// The rule mirrors the server's own validPermissionReference: three non-empty
// slash-separated parts and no wildcards, which a caller has to expand itself.
func validatePermissionReference() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		parts := strings.Split(value, "/")
		if len(parts) != 3 {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a permission reference, {service}/{Type}/{action}, for example compute.cbws.cloud/Machine/create. A permission's resource name, services/{service}/permissions/{Type}.{action}, is a different spelling and is not accepted here",
				k, value))

			return
		}

		for _, part := range parts {
			if part == "" || strings.Contains(part, "*") {
				errors = append(errors, fmt.Errorf(
					"%q (%q) must be a permission reference with three non-empty parts and no wildcards, for example compute.cbws.cloud/Machine/create",
					k, value))

				return
			}
		}

		return
	}
}

// validateServiceHostname validates a service's API hostname, which is the
// identity of a service definition.
func validateServiceHostname() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + ServiceHostnameRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be an API hostname: at least two dot-separated lowercase labels, no scheme and no port, for example compute.cbws.cloud",
				k, value))

			return
		}

		if len(value) > ServiceNameMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be at most %d characters, got %d", k, value, ServiceNameMaxLength, len(value)))
		}

		return
	}
}

// validateServiceAgentDomainLabel validates the domain label a service's agent
// accounts are named under.
func validateServiceAgentDomainLabel() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + ServiceAgentDomainLabelRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a lowercase domain label, for example compute", k, value))
		}

		return
	}
}

// validateVpcName validates the short name of a VPC or a private network.
//
// Deliberately not validateRFC1035Name: the vpc service applies
// "^[a-zA-Z0-9-]*[a-zA-Z0-9]$" to both (vpcNameRegex and
// privateNetworkNameRegex, which are the same pattern), so uppercase and a
// leading digit are accepted where RFC 1035 would reject them, and a name may
// not end in a hyphen. Matching the server exactly keeps the provider from
// refusing names the API would take.
//
// The service enforces no length bound at all, so neither does this.
func validateVpcName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + VpcNameRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be letters, digits and hyphens, and may not be empty or end in a hyphen", k, value))
		}

		return
	}
}

// validateServiceAgentRole validates the `service_agent_role` of a service
// definition, which may take either of two shapes.
//
// A bare name such as `compute.serviceAgent` names a base role, which the
// server renders as `roles/{name}`. A `services/{service}/roles/{role}` name
// names a role owned by a service, and is passed to the policy binding as
// written.
//
// Deliberately shape-only. The server also refuses a service-scoped role that
// belongs to a *different* service than the one being registered, which is a
// real and likely mistake, but a SchemaValidateFunc sees one attribute and
// cannot compare it with `service`. Catching that at plan time needs a
// CustomizeDiff; until then it is an apply-time InvalidArgument and the
// Description says so.
//
// Deliberately permissive about which shape, too. The scoped form is only
// accepted by a service registry new enough to understand it, and rejecting it
// here would make the provider the thing blocking the feature, for no gain: a
// scoped value simply fails at apply against an older server, which is what it
// did before this validator existed.
//
// Mirrors the service-agent-role rule the service registry enforces
// server-side.
func validateServiceAgentRole() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		// Called out first and on its own because writing it is the obvious
		// mistake: the field has never held the prefix, and the server would
		// render the result as roles/roles/{name}.
		if strings.HasPrefix(value, "roles/") {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must not carry the roles/ prefix: write \"compute.serviceAgent\" for a base role, "+
					"or \"services/compute.cbws.cloud/roles/serviceAgent\" for a role owned by a service", k, value))

			return
		}

		if len(value) > ServiceAgentValueMaxLength {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be at most %d characters, got %d", k, value, ServiceAgentValueMaxLength, len(value)))

			return
		}

		if !strings.HasPrefix(value, "services/") {
			if !regexp.MustCompile("^" + RoleNameRegex + "$").MatchString(value) {
				errors = append(errors, fmt.Errorf(
					"%q (%q) must be a base role name, for example \"compute.serviceAgent\", or a role "+
						"resource name, for example \"services/compute.cbws.cloud/roles/serviceAgent\"", k, value))
			}

			return
		}

		owner, role, found := strings.Cut(value, "/roles/")
		if !found {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be in the format services/compute.cbws.cloud/roles/serviceAgent", k, value))

			return
		}

		service := strings.TrimPrefix(owner, "services/")
		if !regexp.MustCompile("^" + ServiceHostnameRegex + "$").MatchString(service) {
			errors = append(errors, fmt.Errorf(
				"%q (%q): the service must be a hostname, for example "+
					"\"services/compute.cbws.cloud/roles/serviceAgent\"", k, value))

			return
		}

		if !regexp.MustCompile("^" + RoleNameRegex + "$").MatchString(role) {
			errors = append(errors, fmt.Errorf(
				"%q (%q): the role must be a role name, for example "+
					"\"services/compute.cbws.cloud/roles/serviceAgent\"", k, value))
		}

		return
	}
}

// validateZone validates the `zone` of a private network.
//
// Deliberately shape-only. The set of real zones is whatever the platform knows
// about, which today is `nl-ein-1`, `nl-ein-2` and `nl-ein-3`, and that set
// grows without this provider being rebuilt. A list
// baked in here would refuse a zone the platform had just gained, which is the
// failure mode validateVpcName's comment warns about: a validator stricter than
// the server makes the provider the thing standing in the way.
//
// An unknown zone is refused by the vpc service at apply time with a
// FailedPrecondition naming the zone, which is a clear enough message to defer
// to.
func validateZone() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^[a-z0-9]+(?:-[a-z0-9]+)*$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a zone slug: lowercase letters, digits and hyphens, "+
					"for example \"nl-ein-1\"", k, value))
		}

		return
	}
}

// validateRegion validates a region slug such as `nl-ein`.
//
// Deliberately the same rule as validateZone rather than a stricter one. A
// region and a zone are spelled the same way, the set of regions is not
// something the provider knows, and a pattern that guessed at it would refuse a
// region the platform adds later.
func validateRegion() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^[a-z0-9]+(?:-[a-z0-9]+)*$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a region slug: lowercase letters, digits and hyphens, "+
					"for example \"nl-ein\"", k, value))
		}

		return
	}
}

// validateClusterName validates a cluster's full resource name, which is how a
// node pool names the cluster it belongs to. The project and the region are
// carried by that name rather than repeated on the pool, so a malformed one
// would leave a pool with no parent to be created under.
func validateClusterName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if _, _, _, ok := parseClusterName(value); !ok {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a cluster resource name, "+
					"projects/{project}/regions/{region}/clusters/{cluster}", k, value))
		}

		return
	}
}

// validatePrivateNetworkResourceName validates a private network's full
// resource name, which is how a port names the network it attaches to. The
// network may belong to another project than the port, so its project and VPC
// travel in the name rather than falling back to the port's own.
func validatePrivateNetworkResourceName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if _, _, _, ok := parsePrivateNetworkName(value); !ok {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a private network resource name, "+
					"projects/{project}/vpcs/{vpc}/privateNetworks/{private_network}", k, value))
		}

		return
	}
}

// validateMachineTypeName validates a machine type resource name,
// `zones/{zone}/types/{type}`.
//
// A node pool names its machine type this way rather than by a bare size,
// because the zone is part of a machine type's identity: a type offered in one
// zone need not exist in another. Catching a bare `g4.16` here turns an
// apply-time refusal into a plan-time one.
func validateMachineTypeName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		parts := strings.Split(value, "/")
		if len(parts) != 4 || parts[0] != "zones" || parts[2] != "types" ||
			parts[1] == "" || parts[3] == "" {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a machine type resource name, zones/{zone}/types/{type}, "+
					"for example zones/nl-ein-1/types/g4.16", k, value))
		}

		return
	}
}

// validateCIDR validates a subnet's `prefix`.
//
// It enforces exactly what the vpc service enforces and no more: the value must
// parse as a CIDR, and it must leave room for a gateway. A /32 or a /128 is one
// host with nowhere for a router to sit, and the service refuses it for that
// reason, so refusing it here turns an apply-time error into a plan-time one
// without narrowing what the API accepts. A /31 is allowed, as it is
// server-side.
//
// It deliberately does not require the value to be already masked. The service
// masks what it is given, so `10.0.0.37/24` is a legal way to write
// `10.0.0.0/24`; suppressEquivalentCIDR is what keeps that from reading as
// perpetual drift.
func validateCIDR() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			errors = append(errors, fmt.Errorf(
				"%q (%q) must be a CIDR prefix, for example \"10.0.0.0/24\" or \"2001:db8::/64\"", k, value))

			return
		}

		if !prefixHasGateway(prefix) {
			errors = append(errors, fmt.Errorf(
				"%q (%q) is a single host and leaves no room for a gateway; use a shorter prefix length",
				k, value))
		}

		return
	}
}

// prefixHasGateway reports whether a prefix has room for the gateway the vpc
// service derives, which is the first usable address in it.
//
// Mirrors the gateway the vpc service derives when it provisions the subnet.
func prefixHasGateway(prefix netip.Prefix) bool {
	masked := prefix.Masked()
	gateway := masked.Addr().Next()

	return gateway.IsValid() && masked.Contains(gateway)
}

// validateResourceNameSegment refuses at plan time a value that is one segment
// of a resource name and does not look like one.
//
// It checks the shape the provider relies on rather than the shape the service
// accepts: these are assembled into a resource name, so anything carrying a
// slash builds a name addressing something else entirely, and an empty one
// builds a name with a hole in it. What is a legal name beyond that is the
// service's to say, and it says so on the call.
func validateResourceNameSegment(v interface{}, k string) (ws []string, errs []error) {
	value, _ := v.(string)

	switch {
	case value == "":
		errs = append(errs, fmt.Errorf("%q cannot be empty", k))
	case strings.ContainsRune(value, '/'):
		errs = append(errs, fmt.Errorf(
			"%q (%q) is one segment of a resource name and cannot contain %q; pass the short "+
				"name rather than the full resource name", k, value, "/"))
	}

	return
}
