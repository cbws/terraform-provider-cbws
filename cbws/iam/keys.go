package iam

import (
	"context"
	"fmt"
	"strings"

	iampb "go.cbws.cloud/api/iam/v1alpha1"

	"github.com/cbws/go-pagination"
)

type ServiceAccountKey *iampb.ServiceAccountKey

type ListServiceAccountKeyOption interface {
	set(r *iampb.ListServiceAccountKeysRequest)
}

func (c Client) PaginateServiceAccountKeys(email string, opts ...ListServiceAccountKeyOption) pagination.Paginator {
	r := &iampb.ListServiceAccountKeysRequest{
		Parent: fmt.Sprintf("projects/%s/serviceAccounts/%s", c.project, email),
	}
	for _, opt := range opts {
		opt.set(r)
	}

	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}

		response, err := c.client.ListServiceAccountKeys(ctx, r)
		if err != nil {
			return nil, err
		}
		for _, serviceAccountKey := range response.Keys {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: ServiceAccountKey(serviceAccountKey),
			})
		}

		return connection, nil
	}
}

type createServiceAccountKeyProject string

func (c createServiceAccountKeyProject) set(request *iampb.CreateServiceAccountKeyRequest) {
	request.Parent = fmt.Sprintf("projects/%s/serviceAccounts/%s", c, strings.Split(request.Parent, "/")[3])
}

func WithCreateServiceAccountKeyProject(displayName string) CreateServiceAccountKeyOption {
	return createServiceAccountKeyProject(displayName)
}

type CreateServiceAccountKeyOption interface {
	set(*iampb.CreateServiceAccountKeyRequest)
}

func (c *Client) CreateServiceAccountKey(ctx context.Context, email string, opts ...CreateServiceAccountKeyOption) (ServiceAccountKey, error) {
	request := &iampb.CreateServiceAccountKeyRequest{
		Parent: fmt.Sprintf("projects/%s/serviceAccounts/%s", c.project, email),
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.CreateServiceAccountKey(ctx, request)
}

type getServiceAccountKeyProject string

func (c getServiceAccountKeyProject) set(request *iampb.GetServiceAccountKeyRequest) {
	request.Name = fmt.Sprintf("projects/%s/serviceAccounts/%s/keys/%s", c, strings.Split(request.Name, "/")[3], strings.Split(request.Name, "/")[5])
}

func WithGetServiceAccountKeyProject(displayName string) GetServiceAccountKeyOption {
	return getServiceAccountKeyProject(displayName)
}

type GetServiceAccountKeyOption interface {
	set(request *iampb.GetServiceAccountKeyRequest)
}

func (c *Client) GetServiceAccountKey(ctx context.Context, email, uniqueId string, opts ...GetServiceAccountKeyOption) (ServiceAccountKey, error) {
	request := &iampb.GetServiceAccountKeyRequest{
		Name: fmt.Sprintf("projects/%s/serviceAccounts/%s/keys/%s", c.project, email, uniqueId),
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.GetServiceAccountKey(ctx, request)
}

type deleteServiceAccountKeyProject string

func (c deleteServiceAccountKeyProject) set(request *iampb.DeleteServiceAccountKeyRequest) {
	request.Name = fmt.Sprintf("projects/%s/serviceAccounts/%s/keys/%s", c, strings.Split(request.Name, "/")[3], strings.Split(request.Name, "/")[5])
}

func WithDeleteServiceAccountKeyProject(displayName string) DeleteServiceAccountKeyOption {
	return deleteServiceAccountKeyProject(displayName)
}

type DeleteServiceAccountKeyOption interface {
	set(request *iampb.DeleteServiceAccountKeyRequest)
}

func (c *Client) DeleteServiceAccountKey(ctx context.Context, email, uniqueId string, opts ...DeleteServiceAccountKeyOption) error {
	request := &iampb.DeleteServiceAccountKeyRequest{
		Name: fmt.Sprintf("projects/%s/serviceAccounts/%s/keys/%s", c.project, email, uniqueId),
	}
	for _, opt := range opts {
		opt.set(request)
	}

	_, err := c.client.DeleteServiceAccountKey(ctx, request)
	return err
}
