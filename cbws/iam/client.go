package iam

import (
	"context"
	"fmt"
	"io"
	"strings"

	iampb "go.cbws.cloud/api/iam/v1alpha1"
	"go.cbws.cloud/sdk/client/grpc"
	"go.cbws.cloud/sdk/option"

	"github.com/cbws/go-pagination"
)

const endpoint = "iam.cbws.cloud:443"

func NewClient(ctx context.Context, project string, opts ...option.ClientOption) (*Client, error) {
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
		client:     iampb.NewIAMServiceClient(conn),
		project:    project,
	}, nil
}

type Client struct {
	client     iampb.IAMServiceClient
	clientConn io.Closer
	project    string
}

func (c *Client) Close() error {
	return c.clientConn.Close()
}

type ServiceAccount *iampb.ServiceAccount

type ListServiceAccountOption interface {
	set(r *iampb.ListServiceAccountsRequest)
}

type listServiceAccountsProject string

func (c listServiceAccountsProject) set(request *iampb.ListServiceAccountsRequest) {
	request.Parent = fmt.Sprintf("projects/%s", c)
}

// WithListServiceAccountsProject lists the service accounts of another project
// than the client's own.
func WithListServiceAccountsProject(project string) ListServiceAccountOption {
	return listServiceAccountsProject(project)
}

func (c Client) PaginateServiceAccounts(opts ...ListServiceAccountOption) pagination.Paginator {
	r := &iampb.ListServiceAccountsRequest{
		Parent: fmt.Sprintf("projects/%s", c.project),
	}
	for _, opt := range opts {
		opt.set(r)
	}

	// The API answers with every service account in one response and takes no
	// page size or token, so this is a paginator of exactly one page.
	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}

		response, err := c.client.ListServiceAccounts(ctx, r)
		if err != nil {
			return nil, err
		}
		for _, serviceAccount := range response.Accounts {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: ServiceAccount(serviceAccount),
			})
		}
		return connection, nil
	}
}

type createServiceAccountDisplayName string

func (c createServiceAccountDisplayName) set(request *iampb.CreateServiceAccountRequest) {
	request.ServiceAccount.DisplayName = string(c)
}

func WithCreateServiceAccountDisplayName(displayName string) CreateServiceAccountOption {
	return createServiceAccountDisplayName(displayName)
}

type createServiceAccountProject string

func (c createServiceAccountProject) set(request *iampb.CreateServiceAccountRequest) {
	request.Parent = fmt.Sprintf("projects/%s", c)
}

func WithCreateServiceAccountProject(displayName string) CreateServiceAccountOption {
	return createServiceAccountProject(displayName)
}

type CreateServiceAccountOption interface {
	set(*iampb.CreateServiceAccountRequest)
}

func (c *Client) CreateServiceAccount(ctx context.Context, accountID string, opts ...CreateServiceAccountOption) (ServiceAccount, error) {
	request := &iampb.CreateServiceAccountRequest{
		Parent:         "projects/" + c.project,
		AccountId:      accountID,
		ServiceAccount: &iampb.ServiceAccount{},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.CreateServiceAccount(ctx, request)
}

type getServiceAccountProject string

func (c getServiceAccountProject) set(request *iampb.GetServiceAccountRequest) {
	request.Name = fmt.Sprintf("projects/%s/serviceAccounts/%s", c, strings.Split(request.Name, "/")[3])
}

func WithGetServiceAccountProject(displayName string) GetServiceAccountOption {
	return getServiceAccountProject(displayName)
}

type GetServiceAccountOption interface {
	set(request *iampb.GetServiceAccountRequest)
}

func (c *Client) GetServiceAccount(ctx context.Context, email string, opts ...GetServiceAccountOption) (ServiceAccount, error) {
	request := &iampb.GetServiceAccountRequest{
		Name: fmt.Sprintf("projects/%s/serviceAccounts/%s", c.project, email),
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.GetServiceAccount(ctx, request)
}

type updateServiceAccountDisplayName string

func (c updateServiceAccountDisplayName) set(request *iampb.UpdateServiceAccountRequest) {
	request.ServiceAccount.DisplayName = string(c)
}

func WithUpdateServiceAccountDisplayName(displayName string) UpdateServiceAccountOption {
	return updateServiceAccountDisplayName(displayName)
}

type updateServiceAccountProject string

func (c updateServiceAccountProject) set(request *iampb.UpdateServiceAccountRequest) {
	request.ServiceAccount.Name = fmt.Sprintf("projects/%s/serviceAccounts/%s", c, strings.Split(request.ServiceAccount.Name, "/")[3])
}

func WithUpdateServiceAccountProject(displayName string) UpdateServiceAccountOption {
	return updateServiceAccountProject(displayName)
}

type UpdateServiceAccountOption interface {
	set(request *iampb.UpdateServiceAccountRequest)
}

func (c *Client) UpdateServiceAccount(ctx context.Context, email string, opts ...UpdateServiceAccountOption) (ServiceAccount, error) {
	request := &iampb.UpdateServiceAccountRequest{
		ServiceAccount: &iampb.ServiceAccount{
			Name: fmt.Sprintf("projects/%s/serviceAccounts/%s", c.project, email),
		},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.UpdateServiceAccount(ctx, request)
}

type deleteServiceAccountProject string

func (c deleteServiceAccountProject) set(request *iampb.DeleteServiceAccountRequest) {
	request.Name = fmt.Sprintf("projects/%s/serviceAccounts/%s", c, strings.Split(request.Name, "/")[3])
}

func WithDeleteServiceAccountProject(displayName string) DeleteServiceAccountOption {
	return deleteServiceAccountProject(displayName)
}

type DeleteServiceAccountOption interface {
	set(request *iampb.DeleteServiceAccountRequest)
}

func (c *Client) DeleteServiceAccount(ctx context.Context, email string, opts ...DeleteServiceAccountOption) error {
	request := &iampb.DeleteServiceAccountRequest{
		Name: fmt.Sprintf("projects/%s/serviceAccounts/%s", c.project, email),
	}
	for _, opt := range opts {
		opt.set(request)
	}

	_, err := c.client.DeleteServiceAccount(ctx, request)
	return err
}
