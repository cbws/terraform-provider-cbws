package cbws

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
)

// testProject is the project every fixture below refers to. service-management
// passes the bare project ID to a producer, not the projects/{project} resource
// name, so the metadata carries it in that form.
const testProject = "example-project"

// TestDiagnosticsFromErrorRendersDetails pins the text an operator sees for
// every refusal shape reaching the provider, because that text is the whole
// point of reading the details: a diagnostic nobody can act on is the bug this
// replaces.
//
// The first three cases are the refusals verified in production today; the
// fourth is the cascade report that travels with one of them. The fifth is a
// reason no service emits, standing in for every reason added after this file
// was written, and it is the case that proves a new detail needs no provider
// change to be rendered.
func TestDiagnosticsFromErrorRendersDetails(t *testing.T) {
	cases := map[string]struct {
		err         error
		wantSummary string
		wantDetail  string
	}{
		// compute, from its producer backchannel: ErrorInfo and nothing else.
		"error info only": {
			err: statusError(t, codes.FailedPrecondition,
				"project example-project still has 3 machine(s). Delete them before disabling compute.cbws.cloud.",
				&errdetails.ErrorInfo{
					Domain: "compute.cbws.cloud",
					Reason: "PROJECT_HAS_MACHINES",
					Metadata: map[string]string{
						"project":  testProject,
						"machines": "3",
					},
				},
			),
			wantSummary: "Cannot disable compute.cbws.cloud while project example-project still has machines",
			wantDetail: "project example-project still has 3 machine(s). Delete them before disabling compute.cbws.cloud.\n" +
				"\n" +
				"Reported by compute.cbws.cloud, reason PROJECT_HAS_MACHINES.\n" +
				"\n" +
				"Details:\n" +
				"  machines = 3\n" +
				"  project = example-project\n" +
				"\n" +
				"Delete the machines first, either by destroying the cbws_compute_machine resources that " +
				"manage them, or with `cbws compute machines delete <machine>` for any that Terraform " +
				"does not manage.",
		},

		// service-management, refusing a disable under its own domain, with one
		// violation per dependent.
		"error info with violations": {
			err: statusError(t, codes.FailedPrecondition,
				"vpc.cbws.cloud cannot be disabled while these enabled services depend on it: "+
					"compute.cbws.cloud. Disable them first, or set disable_dependent_services.",
				&errdetails.ErrorInfo{
					Domain: "serviceusage.cbws.xyz",
					Reason: "DEPENDENT_SERVICES_ENABLED",
					Metadata: map[string]string{
						"service": "vpc.cbws.cloud",
						"project": testProject,
					},
				},
				&errdetails.PreconditionFailure{
					Violations: []*errdetails.PreconditionFailure_Violation{
						{
							Type:        "DEPENDENT_SERVICE_ENABLED",
							Subject:     "compute.cbws.cloud",
							Description: "compute.cbws.cloud is enabled on this project and depends on vpc.cbws.cloud. Disable it first.",
						},
					},
				},
			),
			wantSummary: "Cannot disable vpc.cbws.cloud while other enabled services depend on it",
			wantDetail: "vpc.cbws.cloud cannot be disabled while these enabled services depend on it: " +
				"compute.cbws.cloud. Disable them first, or set disable_dependent_services.\n" +
				"\n" +
				"Reported by serviceusage.cbws.xyz, reason DEPENDENT_SERVICES_ENABLED.\n" +
				"\n" +
				"What is in the way:\n" +
				"  - compute.cbws.cloud (DEPENDENT_SERVICE_ENABLED): compute.cbws.cloud is enabled on this " +
				"project and depends on vpc.cbws.cloud. Disable it first.\n" +
				"\n" +
				"Details:\n" +
				"  project = example-project\n" +
				"  service = vpc.cbws.cloud\n" +
				"\n" +
				"Destroy those services first. Terraform destroys in reverse dependency order, so " +
				"referencing this cbws_project_service from the resources that need it, or declaring " +
				"depends_on, is what sequences the destroy on its own. This resource has no " +
				"disable_dependent_services option, so the ordering has to come from the configuration.",
		},

		// IAM, from its producer backchannel: one violation per account, with
		// the email as the subject.
		"error info with violations, from iam": {
			err: statusError(t, codes.FailedPrecondition,
				"project example-project still has 1 service account(s). Delete them before disabling iam.cbws.xyz.",
				&errdetails.ErrorInfo{
					Domain: "iam.cbws.xyz",
					Reason: "PROJECT_HAS_SERVICE_ACCOUNTS",
					Metadata: map[string]string{
						"project":          testProject,
						"service_accounts": "1",
					},
				},
				&errdetails.PreconditionFailure{
					Violations: []*errdetails.PreconditionFailure_Violation{
						{
							Type:        "SERVICE_ACCOUNT_EXISTS",
							Subject:     "tf-test-1@example-project.iam-sa.cbws.xyz",
							Description: "tf-test-1@example-project.iam-sa.cbws.xyz exists in example-project and has to be deleted first.",
						},
					},
				},
			),
			wantSummary: "Cannot disable iam.cbws.xyz while project example-project still has service accounts",
			wantDetail: "project example-project still has 1 service account(s). Delete them before disabling iam.cbws.xyz.\n" +
				"\n" +
				"Reported by iam.cbws.xyz, reason PROJECT_HAS_SERVICE_ACCOUNTS.\n" +
				"\n" +
				"What is in the way:\n" +
				"  - tf-test-1@example-project.iam-sa.cbws.xyz (SERVICE_ACCOUNT_EXISTS): " +
				"tf-test-1@example-project.iam-sa.cbws.xyz exists in example-project and has to be deleted first.\n" +
				"\n" +
				"Details:\n" +
				"  project = example-project\n" +
				"  service_accounts = 1\n" +
				"\n" +
				"Delete the service accounts first, either by destroying the cbws_service_account resources " +
				"that manage them, or with `cbws iam service-accounts delete <email>` for any that " +
				"Terraform does not manage.",
		},

		// A cascading disable that stopped part way: compute's refusal relayed
		// intact, plus service-management's ResourceInfo per service it had
		// already disabled. Those are completed side effects, so they must not
		// read as things standing in the way.
		"resource info from a stopped cascade": {
			err: statusError(t, codes.FailedPrecondition,
				"project example-project still has 3 machine(s). Delete them before disabling "+
					"compute.cbws.cloud. These services were already disabled on example-project "+
					"before this failed, and are deliberately left disabled: vpc.cbws.cloud.",
				&errdetails.ErrorInfo{
					Domain: "compute.cbws.cloud",
					Reason: "PROJECT_HAS_MACHINES",
					Metadata: map[string]string{
						"project":  testProject,
						"machines": "3",
					},
				},
				&errdetails.ResourceInfo{
					ResourceType: "serviceusage.cbws.xyz/Service",
					ResourceName: "projects/example-project/services/vpc.cbws.cloud",
					Description: "vpc.cbws.cloud was disabled before this call failed. It is deliberately not " +
						"re-enabled, so example-project no longer has it.",
				},
			),
			wantSummary: "Cannot disable compute.cbws.cloud while project example-project still has machines",
			wantDetail: "project example-project still has 3 machine(s). Delete them before disabling " +
				"compute.cbws.cloud. These services were already disabled on example-project " +
				"before this failed, and are deliberately left disabled: vpc.cbws.cloud.\n" +
				"\n" +
				"Reported by compute.cbws.cloud, reason PROJECT_HAS_MACHINES.\n" +
				"\n" +
				"Details:\n" +
				"  machines = 3\n" +
				"  project = example-project\n" +
				"\n" +
				"Already changed before this failed, and deliberately left as it is:\n" +
				"  - projects/example-project/services/vpc.cbws.cloud (serviceusage.cbws.xyz/Service): " +
				"vpc.cbws.cloud was disabled before this call failed. It is deliberately not re-enabled, " +
				"so example-project no longer has it.\n" +
				"\n" +
				"Delete the machines first, either by destroying the cbws_compute_machine resources that " +
				"manage them, or with `cbws compute machines delete <machine>` for any that Terraform " +
				"does not manage.",
		},

		// compute, refusing an UpdateMachine of the service account on a machine
		// that is running or whose state it could not read.
		"machine not stopped": {
			err: statusError(t, codes.FailedPrecondition,
				"machine projects/example-project/machines/m must be stopped to change its service account",
				&errdetails.ErrorInfo{
					Domain: "compute.cbws.cloud",
					Reason: "MACHINE_NOT_STOPPED",
					Metadata: map[string]string{
						"machine": "projects/example-project/machines/m",
					},
				},
			),
			wantSummary: "Cannot change machine projects/example-project/machines/m while it is not stopped",
			wantDetail: "machine projects/example-project/machines/m must be stopped to change its service account\n" +
				"\n" +
				"Reported by compute.cbws.cloud, reason MACHINE_NOT_STOPPED.\n" +
				"\n" +
				"Details:\n" +
				"  machine = projects/example-project/machines/m\n" +
				"\n" +
				"Set allow_stopping_for_update = true on the cbws_compute_machine to let Terraform stop " +
				"the machine for the change and start it again afterwards, or stop the machine with " +
				"`cbws compute machines stop <machine>` and apply again.",
		},

		// Invented, and deliberately so: no service emits this reason. It
		// stands for every reason added after this file, and shows that such a
		// refusal is still laid out structurally, losing only the advice that
		// needs someone to know what the reason means.
		"unknown reason still renders its structure": {
			err: statusError(t, codes.FailedPrecondition,
				"project example-project still has 2 private network(s).",
				&errdetails.ErrorInfo{
					Domain: "vpc.cbws.cloud",
					Reason: "PROJECT_HAS_PRIVATE_NETWORKS",
					Metadata: map[string]string{
						"project":          testProject,
						"private_networks": "2",
					},
				},
				&errdetails.PreconditionFailure{
					Violations: []*errdetails.PreconditionFailure_Violation{
						{
							Type:        "PRIVATE_NETWORK_EXISTS",
							Subject:     "projects/example-project/privateNetworks/pn-1",
							Description: "pn-1 has to be deleted first.",
						},
					},
				},
			),
			wantSummary: "project example-project still has 2 private network(s).",
			wantDetail: "Reported by vpc.cbws.cloud, reason PROJECT_HAS_PRIVATE_NETWORKS.\n" +
				"\n" +
				"What is in the way:\n" +
				"  - projects/example-project/privateNetworks/pn-1 (PRIVATE_NETWORK_EXISTS): " +
				"pn-1 has to be deleted first.\n" +
				"\n" +
				"Details:\n" +
				"  private_networks = 2\n" +
				"  project = example-project",
		},

		// The correlator, on the two failures it matters for: one the service
		// masked, where the id is the only route back to what went wrong, and a
		// background failure, where the work failed long after the call.
		"a masked failure carries only the request id": {
			err: statusError(t, codes.Internal,
				"operation failed, please retry the operation, if the error persists contact CBWS support",
				&errdetails.RequestInfo{RequestId: "4bf92f3577b34da6a3ce929d0e0e4736"},
			),
			wantSummary: "operation failed, please retry the operation, if the error persists contact CBWS support",
			wantDetail:  "Quote request id 4bf92f3577b34da6a3ce929d0e0e4736 to CBWS support.",
		},

		"a background failure carries its reason and the request id": {
			err: statusError(t, codes.DeadlineExceeded,
				"the create of machine m was still running when the service stopped",
				&errdetails.ErrorInfo{
					Domain: "compute.cbws.cloud",
					Reason: "MACHINE_ACTION_ABANDONED",
					Metadata: map[string]string{
						"action":     "create",
						"cleaned_up": "false",
						"machine":    "projects/example-project/machines/m",
					},
				},
				&errdetails.RequestInfo{RequestId: "4bf92f3577b34da6a3ce929d0e0e4736"},
			),
			wantSummary: "the create of machine m was still running when the service stopped",
			wantDetail: "Reported by compute.cbws.cloud, reason MACHINE_ACTION_ABANDONED.\n" +
				"\n" +
				"Details:\n" +
				"  action = create\n" +
				"  cleaned_up = false\n" +
				"  machine = projects/example-project/machines/m\n" +
				"\n" +
				"Quote request id 4bf92f3577b34da6a3ce929d0e0e4736 to CBWS support.",
		},

		// A producer that sent violations and no ErrorInfo at all. Nothing
		// emits this today either, and it is here because the generic path must
		// not depend on the ErrorInfo being there.
		"violations without an error info": {
			err: statusError(t, codes.FailedPrecondition,
				"the project is not empty.",
				&errdetails.PreconditionFailure{
					Violations: []*errdetails.PreconditionFailure_Violation{
						{Subject: "thing-1"},
						{Description: "something else is in the way."},
					},
				},
			),
			wantSummary: "the project is not empty.",
			wantDetail: "What is in the way:\n" +
				"  - thing-1\n" +
				"  - something else is in the way.",
		},
	}

	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			diags := diagnosticsFromError(tc.err)

			if len(diags) != 1 {
				t.Fatalf("expected exactly one diagnostic, got %d", len(diags))
			}
			if diags[0].Severity != diag.Error {
				t.Errorf("expected an error diagnostic, got severity %d", diags[0].Severity)
			}
			if got := diags[0].Summary; got != tc.wantSummary {
				t.Errorf("summary:\n got: %q\nwant: %q", got, tc.wantSummary)
			}
			if got := diags[0].Detail; got != tc.wantDetail {
				t.Errorf("detail:\n got: %q\nwant: %q", got, tc.wantDetail)
			}
		})
	}
}

// TestDiagnosticsFromErrorFallsBack pins that everything without details
// renders exactly as it did before details were read at all. Most services have
// not adopted them, and most errors from the ones that have carry none, so this
// is the path nearly every failure still takes.
func TestDiagnosticsFromErrorFallsBack(t *testing.T) {
	statusWithoutDetails := status.Error(codes.PermissionDenied,
		"permission compute.machines.delete denied on projects/example-project")
	notAStatus := fmt.Errorf("the long-running operation did not complete")

	// An OK status carries no error, so a detail cannot be attached to one;
	// this is the shape a service produces when it refuses without adopting
	// details.
	cases := map[string]error{
		"a status with no details": statusWithoutDetails,
		"an error with no status":  notAStatus,
		"a wrapped plain error":    fmt.Errorf("error deleting machine: %w", notAStatus),
	}

	for label, err := range cases {
		t.Run(label, func(t *testing.T) {
			got := diagnosticsFromError(err)

			if want := diag.FromErr(err); !reflect.DeepEqual(got, want) {
				t.Errorf("diagnostics changed for an error with no details:\n got: %#v\nwant: %#v", got, want)
			}
		})
	}

	t.Run("nil", func(t *testing.T) {
		if got := diagnosticsFromError(nil); got != nil {
			t.Errorf("expected no diagnostics for a nil error, got %#v", got)
		}
	})
}

// TestDiagnosticsFromErrorSeesThroughWrapping covers the case a resource
// creates by adding context to an API error. status.FromError resolves the
// status with errors.As, so the details survive; grpc-go then puts the whole
// wrapped string in the message, which is why the summary here is the wrapper's
// text rather than the service's sentence.
func TestDiagnosticsFromErrorSeesThroughWrapping(t *testing.T) {
	err := fmt.Errorf("error disabling service: %w", statusError(t, codes.FailedPrecondition,
		"project example-project still has 3 machine(s).",
		&errdetails.ErrorInfo{
			Domain:   "compute.cbws.cloud",
			Reason:   "PROJECT_HAS_MACHINES",
			Metadata: map[string]string{"project": testProject, "machines": "3"},
		},
	))

	diags := diagnosticsFromError(err)

	if len(diags) != 1 {
		t.Fatalf("expected exactly one diagnostic, got %d", len(diags))
	}

	wantSummary := "Cannot disable compute.cbws.cloud while project example-project still has machines"
	if diags[0].Summary != wantSummary {
		t.Errorf("summary:\n got: %q\nwant: %q", diags[0].Summary, wantSummary)
	}

	wantFirstLine := "error disabling service: rpc error: code = FailedPrecondition desc = " +
		"project example-project still has 3 machine(s)."
	if got := firstSection(diags[0].Detail); got != wantFirstLine {
		t.Errorf("detail did not keep the wrapper's context:\n got: %q\nwant: %q", got, wantFirstLine)
	}
}

// TestWithDiagRendersDetails covers the funnel itself, since a renderer the
// resources do not reach through would be of no use. Every resource registers
// its CRUD functions through withDiag, so one case is enough to pin that the
// wiring is in place.
func TestWithDiagRendersDetails(t *testing.T) {
	err := statusError(t, codes.FailedPrecondition,
		"project example-project still has 3 machine(s).",
		&errdetails.ErrorInfo{
			Domain:   "compute.cbws.cloud",
			Reason:   "PROJECT_HAS_MACHINES",
			Metadata: map[string]string{"project": testProject, "machines": "3"},
		},
	)

	deleteFunc := withDiag(func(_ context.Context, _ *schema.ResourceData, _ interface{}) error {
		return err
	})

	diags := deleteFunc(context.Background(), &schema.ResourceData{}, nil)

	if len(diags) != 1 {
		t.Fatalf("expected exactly one diagnostic, got %d", len(diags))
	}
	if diags[0].Detail == "" {
		t.Fatal("withDiag produced no Detail, so the details were dropped at the funnel")
	}
}

// statusError builds the error a service returns for a deliberate refusal,
// details and all. WithDetails only fails on an OK status, which a refusal is
// never, so a failure here is a broken fixture rather than a case to handle.
func statusError(t *testing.T, code codes.Code, message string, details ...protoadapt.MessageV1) error {
	t.Helper()

	st, err := status.New(code, message).WithDetails(details...)
	if err != nil {
		t.Fatalf("building the fixture status: %v", err)
	}

	return st.Err()
}

// firstSection returns the part of a rendered Detail before the first blank
// line, which is the service's own message wherever an override replaced it in
// the summary.
func firstSection(detail string) string {
	if index := strings.Index(detail, "\n\n"); index >= 0 {
		return detail[:index]
	}

	return detail
}
