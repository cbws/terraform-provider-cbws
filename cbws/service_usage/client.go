package service_usage

import (
	"context"
	"fmt"
	"io"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	pb_service_usage "go.cbws.cloud/api/service_management/service_usage/v1alpha1"
	"go.cbws.cloud/sdk/client/grpc"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc/status"

	"github.com/cbws/go-pagination"
)

const endpoint = "serviceusage.cbws.cloud:443"

func NewClient(ctx context.Context, opts ...option.ClientOption) (*Client, error) {
	o := []option.ClientOption{
		option.WithEndpoint(endpoint),
		option.WithUserAgent("terraform-provider-cbws"),
	}
	o = append(o, opts...)

	conn, err := grpc.New(ctx, o...)
	if err != nil {
		return nil, err
	}

	return &Client{
		clientConn: conn,
		client:     pb_service_usage.NewServiceUsageServiceClient(conn),
	}, nil
}

type Client struct {
	client     pb_service_usage.ServiceUsageServiceClient
	clientConn io.Closer
}

func (c *Client) Close() error {
	return c.clientConn.Close()
}

type Service *pb_service_usage.Service

type ServiceState pb_service_usage.ServiceState

func (s ServiceState) Disabled() bool {
	return pb_service_usage.ServiceState(s) == pb_service_usage.ServiceState_SERVICE_STATE_DISABLED
}

// Enabled reports whether the service is explicitly enabled.
//
// This is deliberately not !Disabled(). The enum is UNSPECIFIED = 0,
// DISABLED = 1, ENABLED = 2, so the zero value is neither enabled nor disabled,
// and a negative check treats it as enabled. Anywhere the answer decides whether
// a resource exists, the safe reading of the zero value is "not enabled", which
// makes Terraform plan a create rather than silently adopt a service whose state
// the API never set.
func (s ServiceState) Enabled() bool {
	return pb_service_usage.ServiceState(s) == pb_service_usage.ServiceState_SERVICE_STATE_ENABLED
}

func (c Client) PaginateServices(project string) pagination.Paginator {
	r := &pb_service_usage.ListServicesRequest{
		Parent: fmt.Sprintf("projects/%s", project),
	}

	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}

		response, err := c.client.ListServices(ctx, r)
		if err != nil {
			return nil, err
		}

		for _, service := range response.Services {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Service(service),
			})
		}
		connection.PageInfo.HasNextPage = false

		return connection, nil
	}
}

// EnableService enables a service on a project, and does not return until the
// service is enabled.
//
// That last part is the service's doing, not this method's. Both this RPC and
// DisableService are declared as returning a google.longrunning.Operation, but
// service-management performs the work inline before answering and reports
// Done: true. So there is nothing to poll here, and nothing could be polled even
// if there were: the operation it returns is named "operations/blabla" for every
// call and is never stored, so no GetOperation could resolve it.
//
// What replaced the discarded return value is therefore a check rather than a
// wait. See checkSynchronousOperation for what it protects against.
func (c *Client) EnableService(ctx context.Context, project, service string) error {
	op, err := c.client.EnableService(ctx, &pb_service_usage.EnableServiceRequest{
		Name: fmt.Sprintf("projects/%s/services/%s", project, service),
	})
	if err != nil {
		return err
	}

	return checkSynchronousOperation(op, "enable", service, project)
}

// DisableService disables a service on a project. See EnableService: the same
// synchronous-operation reasoning applies.
func (c *Client) DisableService(ctx context.Context, project, service string) error {
	op, err := c.client.DisableService(ctx, &pb_service_usage.DisableServiceRequest{
		Name: fmt.Sprintf("projects/%s/services/%s", project, service),
	})
	if err != nil {
		return err
	}

	return checkSynchronousOperation(op, "disable", service, project)
}

// checkSynchronousOperation turns an operation this package cannot wait for into
// an error when it is not, in fact, finished.
//
// Both callers previously assigned the operation to _ and returned only the
// transport error, which meant a `cbws_project_service` apply reported success as
// soon as the call was *accepted*. While the service is synchronous that is
// accidentally correct. If it ever becomes asynchronous, the resource would go on
// reporting success early, and a config that enables a service and then creates
// something needing it would race the enablement — surfacing as an intermittent
// PermissionDenied on the dependent resource, which reads as a flake rather than
// as an ordering bug.
//
// So a not-done operation is an error here. It is the wrong answer to return to
// Terraform in the sense that the service probably will finish, but it is a loud
// wrong answer rather than a quiet one, and the fix at that point is a real wait
// against a real operation name.
func checkSynchronousOperation(op *longrunningpb.Operation, verb, service, project string) error {
	if op == nil {
		// Defensive: a nil operation with a nil error would otherwise read as
		// success. grpc-go does not do this, but a fake in a test can.
		return fmt.Errorf("could not %s service %s on project %s: no operation returned",
			verb, service, project)
	}

	if !op.GetDone() {
		return fmt.Errorf("could not confirm that service %s was %sd on project %s: "+
			"the operation is still running, and the service usage API returns no "+
			"operation that can be waited for", service, verb, project)
	}

	// A Done operation still carries the outcome, and until now a failed one was
	// indistinguishable from a successful one.
	if e := op.GetError(); e != nil {
		return status.ErrorProto(e)
	}

	return nil
}
