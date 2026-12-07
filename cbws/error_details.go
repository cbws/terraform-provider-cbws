package cbws

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"
)

// Reasons the CBWS services attach to a deliberate refusal, as the Reason field
// of a google.rpc.ErrorInfo detail. A reason is part of the producing service's
// API and is stable, unlike the prose message, so it is what the overrides below
// branch on.
//
// Only reasons that earn bespoke wording need to appear here. Everything else,
// including every reason added after this file was written, is rendered by
// renderDetail without a line of provider code.
const (
	// reasonDependentServicesEnabled comes from service-management, domain
	// serviceusage.cbws.xyz, when other enabled services in the project still
	// depend on the one being disabled. It travels with a PreconditionFailure
	// whose violations name them, and its metadata carries "service" and
	// "project".
	reasonDependentServicesEnabled = "DEPENDENT_SERVICES_ENABLED"
	// reasonProjectHasMachines comes from compute, domain compute.cbws.cloud,
	// when the project still holds machines. Its metadata carries "project" and
	// "machines".
	reasonProjectHasMachines = "PROJECT_HAS_MACHINES"
	// reasonMachineNotStopped comes from compute, domain compute.cbws.cloud,
	// when a change it makes only to a stopped machine is asked of one that is
	// not stopped, or whose state it could not read. Its metadata carries
	// "machine".
	reasonMachineNotStopped = "MACHINE_NOT_STOPPED"
	// reasonProjectHasServiceAccounts comes from IAM, domain iam.cbws.xyz, when
	// the project still holds service accounts. It travels with one violation
	// per account and its metadata carries "project" and "service_accounts".
	reasonProjectHasServiceAccounts = "PROJECT_HAS_SERVICE_ACCOUNTS"
	// reasonRepositoryNotEmpty comes from the registry, domain
	// registry.cbws.cloud, when a repository being deleted still holds images.
	// It travels with a PreconditionFailure and its metadata carries
	// "repository" and "images".
	reasonRepositoryNotEmpty = "REPOSITORY_NOT_EMPTY"
	// reasonRepositoryAlreadyExists comes from the registry when a repository
	// id is already in use in the region, which includes a repository that
	// held images before anything created it. Its metadata carries
	// "repository".
	reasonRepositoryAlreadyExists = "REPOSITORY_ALREADY_EXISTS"
)

// metadataKeyRepository is the ErrorInfo metadata key the registry names a
// repository by, as its resource name.
const metadataKeyRepository = "repository"

// metadataKeyMachine is the ErrorInfo metadata key compute names a machine by,
// as its resource name.
const metadataKeyMachine = "machine"

// metadataKeyService is the ErrorInfo metadata key a service uses to name the
// service a refusal is about, where that is not the service raising it. A
// cascading disable is the case that needs it: service-management refuses under
// its own domain, serviceusage.cbws.xyz, which names no service anyone can
// enable.
const metadataKeyService = "service"

// metadataKeyProject is the ErrorInfo metadata key carrying the project a
// refusal is about.
const metadataKeyProject = "project"

// statusDetails is the structured half of a refusal, collected off a
// google.rpc.Status.
//
// Deliberately the four detail types CBWS services attach today rather than
// every type in google.rpc.error_details: a type nothing produces cannot be
// rendered against a real example, and adding one later is a small change.
type statusDetails struct {
	// info is the first ErrorInfo on the status. First rather than last, so a
	// relayed refusal keeps the producer's reason: service-management passes a
	// producer's status on with its details intact and may append its own, and
	// the producer's is the one a reader should branch on.
	info *errdetails.ErrorInfo
	// violations are the things that have to change before the call can
	// succeed, flattened across every PreconditionFailure on the status.
	violations []*errdetails.PreconditionFailure_Violation
	// resources are changes that already happened. A cascading disable does not
	// roll back, so these name services it switched off before it failed. They
	// are completed side effects, not blockers, and are worded as such.
	resources []*errdetails.ResourceInfo
	// requestID is the correlator the service can find this failure by in its
	// own logs. It is the trace id, carried in RequestInfo.request_id because
	// that message has no trace field, and it is attached by the service rather
	// than derived from anything the practitioner can see.
	requestID string
}

// empty reports whether the status carried nothing this provider can render, in
// which case the caller falls back to the rendering it has always had.
func (d statusDetails) empty() bool {
	return d.info == nil && len(d.violations) == 0 && len(d.resources) == 0 && d.requestID == ""
}

// readStatusDetails collects the details off a status.
//
// The detail types are the contract, and reading them takes nothing but the
// generated protobuf messages. Deliberately not via the toolbox's
// platformerrors helpers: that package is server-side and carries the IAM
// client, service control and the OTEL exporters, none of which belong in a
// provider binary a practitioner runs.
func readStatusDetails(st *status.Status) statusDetails {
	var details statusDetails

	for _, detail := range st.Details() {
		switch d := detail.(type) {
		case *errdetails.ErrorInfo:
			if details.info == nil {
				details.info = d
			}
		case *errdetails.PreconditionFailure:
			details.violations = append(details.violations, d.GetViolations()...)
		case *errdetails.ResourceInfo:
			details.resources = append(details.resources, d)
		case *errdetails.RequestInfo:
			// First wins, matching ErrorInfo: AIP-193 allows one of each, and a
			// relayed status keeps the producer's.
			if details.requestID == "" {
				details.requestID = d.GetRequestId()
			}
		}
	}

	return details
}

// diagnosticsFromError renders err as the diagnostic Terraform shows.
//
// Terraform core only ever renders what a provider puts into a diag.Diagnostic.
// The plugin protocol is its own gRPC contract between the CLI and this binary,
// not a pass-through of the CBWS API's status, and by the time an error gets
// here grpc-go's String method has flattened the status to "rpc error: code = X
// desc = Y", built from the code and the message alone. So anything structured
// the API attached is lost unless it is read here.
//
// Three layers, in order:
//
//  1. Generic rendering, which lays out whatever ErrorInfo, PreconditionFailure
//     and ResourceInfo details are present without knowing what the reason
//     means. This is what makes a detail added by any service, for any reason,
//     show up without touching the provider again.
//  2. A per-reason override on top, for the handful of refusals where bespoke
//     wording and a concrete next step genuinely help. Advice is the one thing
//     a generic renderer cannot give, because it has to know the reason.
//  3. diag.FromErr, unchanged, whenever there are no details at all. Every
//     service that has not adopted error details yet renders exactly as before.
func diagnosticsFromError(err error) diag.Diagnostics {
	if err == nil {
		return nil
	}

	// FromError resolves the status through errors.As, so a status wrapped with
	// %w is still found, and an error carrying none at all comes back not ok.
	st, ok := status.FromError(err)
	if !ok || st == nil {
		return diag.FromErr(err)
	}

	details := readStatusDetails(st)
	if details.empty() {
		return diag.FromErr(err)
	}

	summary, advice := describeReason(details.info)
	if summary == "" {
		// No override for this reason, which is the common case and the one
		// worth getting right: the service's own sentence is the summary, and
		// the structure below it is rendered all the same.
		summary = singleLine(st.Message())
	}

	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  summary,
		Detail:   renderDetail(st, details, advice),
	}}
}

// renderDetail lays the details out as the body of the diagnostic.
//
// Everything here is driven by what the status carries, not by what the reason
// means, so a reason this version has never heard of still produces a correct,
// structured body. advice is the only part that needs the reason, and is empty
// for anything without an override.
func renderDetail(st *status.Status, details statusDetails, advice string) string {
	var sections []string

	// An override replaced the service's own sentence in the summary, so keep
	// it here. It is what a human reads when nothing understands the detail,
	// and it is what appears in the service's logs.
	message := singleLine(st.Message())
	if advice != "" && message != "" {
		sections = append(sections, message)
	}

	if attribution := renderAttribution(details.info); attribution != "" {
		sections = append(sections, attribution)
	}

	if section := renderViolations(details.violations); section != "" {
		sections = append(sections, section)
	}

	if section := renderMetadata(details.info); section != "" {
		sections = append(sections, section)
	}

	if section := renderResources(details.resources); section != "" {
		sections = append(sections, section)
	}

	if section := renderRequestID(details.requestID); section != "" {
		sections = append(sections, section)
	}

	if advice != "" {
		sections = append(sections, advice)
	}

	return strings.Join(sections, "\n\n")
}

// renderRequestID gives the practitioner the one string worth quoting.
//
// It goes last of the structured sections, after what happened and before any
// advice, because it is what to do when the rest did not explain enough. It
// matters most on a failure the service masked, where the sentence says to
// contact support and the id is the only way back to what actually went wrong,
// and on a failed long-running operation, where the work failed minutes after
// the call and nothing else identifies it.
func renderRequestID(requestID string) string {
	if requestID == "" {
		return ""
	}

	return fmt.Sprintf("Quote request id %s to CBWS support.", requestID)
}

// renderAttribution names who refused and why, in the two stable fields every
// adopting service fills in. Both are optional, so a producer that sent one
// without the other still gets a line that reads.
func renderAttribution(info *errdetails.ErrorInfo) string {
	domain, reason := info.GetDomain(), info.GetReason()

	switch {
	case domain != "" && reason != "":
		return fmt.Sprintf("Reported by %s, reason %s.", domain, reason)
	case domain != "":
		return fmt.Sprintf("Reported by %s.", domain)
	case reason != "":
		return fmt.Sprintf("Reason %s.", reason)
	default:
		return ""
	}
}

// renderViolations enumerates what is in the way, one per line, which is the
// whole point of a PreconditionFailure: a reader should not have to split a
// sentence to find out what to change.
func renderViolations(violations []*errdetails.PreconditionFailure_Violation) string {
	lines := make([]string, 0, len(violations))

	for _, violation := range violations {
		line := bullet(violation.GetSubject(), violation.GetType(), violation.GetDescription())
		if line == "" {
			continue
		}

		lines = append(lines, line)
	}

	if len(lines) == 0 {
		return ""
	}

	return "What is in the way:\n" + strings.Join(lines, "\n")
}

// renderMetadata lays the ErrorInfo metadata out as key/value pairs. Sorted,
// because it arrives as a map and an error message that reorders itself between
// two runs of the same plan is its own small confusion.
func renderMetadata(info *errdetails.ErrorInfo) string {
	metadata := info.GetMetadata()
	if len(metadata) == 0 {
		return ""
	}

	keys := make([]string, 0, len(metadata))
	for key := range metadata {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, fmt.Sprintf("  %s = %s", key, metadata[key]))
	}

	return "Details:\n" + strings.Join(lines, "\n")
}

// renderResources reports the ResourceInfo details, which name changes that
// already succeeded rather than things standing in the way. A cascading disable
// deliberately does not roll back, so these say the project moved under the
// practitioner before the call failed. Rendering them as blockers would tell
// them to undo work that is already done.
func renderResources(resources []*errdetails.ResourceInfo) string {
	lines := make([]string, 0, len(resources))

	for _, resource := range resources {
		line := bullet(resource.GetResourceName(), resource.GetResourceType(), resource.GetDescription())
		if line == "" {
			continue
		}

		lines = append(lines, line)
	}

	if len(lines) == 0 {
		return ""
	}

	return "Already changed before this failed, and deliberately left as it is:\n" +
		strings.Join(lines, "\n")
}

// bullet renders one listed item as "  - subject (kind): description", leaving
// out whichever parts a producer did not fill in rather than printing empty
// parentheses or a dangling colon.
func bullet(subject, kind, description string) string {
	if subject == "" {
		// Nothing identifies the item, so the description has to carry it.
		subject = description
		description = ""
	}

	if subject == "" {
		return ""
	}

	line := "  - " + subject

	if kind != "" {
		line += " (" + kind + ")"
	}

	if description != "" {
		line += ": " + description
	}

	return line
}

// describeReason returns bespoke wording for the reasons where it earns its
// keep, as a summary line and a next step. An empty summary means there is no
// override and the generic rendering stands on its own.
//
// Adding a case here is optional polish, never a prerequisite: a reason with no
// case still renders its structure, its metadata and its violations. What a
// case adds is advice, and advice is the one thing that cannot be derived from
// a detail whose meaning the provider does not know.
func describeReason(info *errdetails.ErrorInfo) (summary, advice string) {
	// GetReason on a nil ErrorInfo is the empty string, which matches no case,
	// so a refusal carrying only violations falls through to the generic
	// rendering rather than needing a nil check of its own.
	switch info.GetReason() {
	case reasonDependentServicesEnabled:
		return fmt.Sprintf("Cannot disable %s while other enabled services depend on it", subjectService(info)),
			"Destroy those services first. Terraform destroys in reverse dependency order, so " +
				"referencing this cbws_project_service from the resources that need it, or declaring " +
				"depends_on, is what sequences the destroy on its own. This resource has no " +
				"disable_dependent_services option, so the ordering has to come from the configuration."

	case reasonProjectHasMachines:
		return fmt.Sprintf("Cannot disable %s while %s still has machines", subjectService(info), subjectProject(info)),
			"Delete the machines first, either by destroying the cbws_compute_machine resources that " +
				"manage them, or with `cbws compute machines delete <machine>` for any that Terraform " +
				"does not manage."

	case reasonMachineNotStopped:
		return fmt.Sprintf("Cannot change %s while it is not stopped", subjectMachine(info)),
			"Set allow_stopping_for_update = true on the cbws_compute_machine to let Terraform stop " +
				"the machine for the change and start it again afterwards, or stop the machine with " +
				"`cbws compute machines stop <machine>` and apply again."

	case reasonProjectHasServiceAccounts:
		return fmt.Sprintf("Cannot disable %s while %s still has service accounts", subjectService(info), subjectProject(info)),
			"Delete the service accounts first, either by destroying the cbws_service_account resources " +
				"that manage them, or with `cbws iam service-accounts delete <email>` for any that " +
				"Terraform does not manage."

	case reasonRepositoryNotEmpty:
		return fmt.Sprintf("Cannot delete %s while it holds images", subjectRepository(info)),
			"Delete the images through the Docker registry API first, for example with " +
				"`crane delete` or `regctl image delete` for each tag, then destroy the repository " +
				"again. The registry does not delete images on a repository's behalf."

	case reasonRepositoryAlreadyExists:
		return fmt.Sprintf("Cannot create %s, which already exists", subjectRepository(info)),
			"A repository that holds images exists even if nothing created it. Bring it under " +
				"Terraform with `terraform import` and its resource name, or choose another repository_id."

	default:
		return "", ""
	}
}

// subjectService names the service a refusal is about.
//
// Domain is the attribution: it is the API host of whatever raised the detail,
// and where a service refuses about itself, as compute does, it is the service
// in question. Where the control plane refuses on a service's behalf its domain
// is its own API host, serviceusage.cbws.xyz, which names no service anyone can
// enable, so the metadata's "service" key is preferred where a producer sent it.
func subjectService(info *errdetails.ErrorInfo) string {
	if service := info.GetMetadata()[metadataKeyService]; service != "" {
		return service
	}

	if domain := info.GetDomain(); domain != "" {
		return domain
	}

	return "this service"
}

// subjectProject names the project a refusal is about, as a sentence fragment,
// so a producer that omitted the metadata still leaves wording that reads.
func subjectProject(info *errdetails.ErrorInfo) string {
	if project := info.GetMetadata()[metadataKeyProject]; project != "" {
		return "project " + project
	}

	return "the project"
}

// subjectRepository names the repository a registry refusal is about, as a
// sentence fragment.
func subjectRepository(info *errdetails.ErrorInfo) string {
	if repository := info.GetMetadata()[metadataKeyRepository]; repository != "" {
		return "repository " + repository
	}

	return "the repository"
}

// subjectMachine names the machine a compute refusal is about, as a sentence
// fragment.
func subjectMachine(info *errdetails.ErrorInfo) string {
	if machine := info.GetMetadata()[metadataKeyMachine]; machine != "" {
		return "machine " + machine
	}

	return "the machine"
}

// singleLine folds a message onto one line, because Summary is rendered as the
// diagnostic's heading and a newline in it breaks the CLI's box drawing. The
// message is prose from the service and is not expected to contain one; this is
// cheap insurance rather than a known case.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
