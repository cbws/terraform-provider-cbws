// Package sts wraps the security token service's workload identity pool API,
// which lets a workload outside CBWS exchange a token from an external issuer
// for a CBWS token.
//
// A pool is projects/{project}/workloadIdentityPools/{pool}, and a provider
// hangs off it as .../providers/{provider}. Every name this package sends is
// built by PoolResourceName or ProviderResourceName, so callers pass the parts
// and never a half-assembled name.
//
// Deleting a pool or a provider is a soft delete: the server answers with the
// resource in state STATE_DELETED rather than removing it, and the name stays
// taken until UndeletePool or UndeleteProvider restores it. Every mutation here
// returns the resource rather than an operation, because the API has no
// long-running operation for this service.
package sts

import (
	"context"
	"fmt"
	"io"

	pb "go.cbws.cloud/api/sts/v1alpha1"
	"go.cbws.cloud/sdk/client/grpc"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/cbws/go-pagination"
)

// endpoint is a dns:/// target rather than a bare host, for the reason given on
// the k8s package's endpoint: it keeps any retry policy and per-method deadline
// a _grpc_config TXT record publishes applicable. An override configured on the
// provider replaces this whole target, prefix included.
const endpoint = "dns:///sts.cbws.cloud:443"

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
		client:     pb.NewWorkloadIdentityPoolServiceClient(conn),
	}, nil
}

type Client struct {
	client     pb.WorkloadIdentityPoolServiceClient
	clientConn io.Closer
}

func (c *Client) Close() error {
	return c.clientConn.Close()
}

// Pool and Provider are pointer aliases, so a nil value is the "no such
// resource" signal a caller can test, the way the other wrappers in this
// provider spell it.
type (
	Pool     *pb.WorkloadIdentityPool
	Provider *pb.WorkloadIdentityProvider
)

// PoolParent is the project a pool is listed or created under.
func PoolParent(project string) string {
	return fmt.Sprintf("projects/%s", project)
}

// PoolResourceName is the AIP-122 name of a pool, which is what the Terraform
// resource uses as its ID.
func PoolResourceName(project, pool string) string {
	return fmt.Sprintf("projects/%s/workloadIdentityPools/%s", project, pool)
}

// ProviderResourceName is the AIP-122 name of a provider. The pool is passed as
// its own full resource name, because that is the only thing that carries the
// project a provider inherits.
func ProviderResourceName(poolName, provider string) string {
	return fmt.Sprintf("%s/providers/%s", poolName, provider)
}

func (c *Client) CreatePool(ctx context.Context, project, poolID string, displayName string) (Pool, error) {
	return c.client.CreateWorkloadIdentityPool(ctx, &pb.CreateWorkloadIdentityPoolRequest{
		Parent:                 PoolParent(project),
		WorkloadIdentityPoolId: poolID,
		WorkloadIdentityPool: &pb.WorkloadIdentityPool{
			DisplayName: displayName,
		},
	})
}

func (c *Client) GetPool(ctx context.Context, name string) (Pool, error) {
	return c.client.GetWorkloadIdentityPool(ctx, &pb.GetWorkloadIdentityPoolRequest{Name: name})
}

// UpdatePool changes a pool's display name, the only field the API accepts in
// its update mask.
func (c *Client) UpdatePool(ctx context.Context, name, displayName string) (Pool, error) {
	return c.client.UpdateWorkloadIdentityPool(ctx, &pb.UpdateWorkloadIdentityPoolRequest{
		WorkloadIdentityPool: &pb.WorkloadIdentityPool{
			Name:        name,
			DisplayName: displayName,
		},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
	})
}

// DeletePool soft-deletes a pool. The returned resource carries state
// STATE_DELETED; the pool is not removed and its name stays taken until
// UndeletePool restores it.
func (c *Client) DeletePool(ctx context.Context, name string) (Pool, error) {
	return c.client.DeleteWorkloadIdentityPool(ctx, &pb.DeleteWorkloadIdentityPoolRequest{Name: name})
}

func (c *Client) UndeletePool(ctx context.Context, name string) (Pool, error) {
	return c.client.UndeleteWorkloadIdentityPool(ctx, &pb.UndeleteWorkloadIdentityPoolRequest{Name: name})
}

// PaginatePools lists the pools of a project. showDeleted also returns pools in
// state STATE_DELETED, which is what a caller needs to tell a pool that was
// never created from one it can still undelete.
func (c Client) PaginatePools(project string, showDeleted bool) pagination.Paginator {
	request := &pb.ListWorkloadIdentityPoolsRequest{
		Parent:      PoolParent(project),
		ShowDeleted: showDeleted,
	}

	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}
		if first != nil {
			request.PageSize = int32(*first)
		}
		if after != nil {
			request.PageToken = after.GetCursor()
		}

		response, err := c.client.ListWorkloadIdentityPools(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, pool := range response.GetWorkloadIdentityPools() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Pool(pool),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}

// CreateProviderOption is the optional half of a provider's fields: everything
// that is not required by the server to create one.
type CreateProviderOption interface {
	set(*pb.WorkloadIdentityProvider)
}

type createProviderAllowedAudiences []string

func (o createProviderAllowedAudiences) set(provider *pb.WorkloadIdentityProvider) {
	provider.AllowedAudiences = o
}

// WithCreateProviderAllowedAudiences names the values the `aud` claim of a
// token must hold one of. Left unset, the provider accepts its own resource
// name as the audience, with the project named by either its id or its name.
func WithCreateProviderAllowedAudiences(audiences []string) CreateProviderOption {
	return createProviderAllowedAudiences(audiences)
}

type createProviderAttributeCondition string

func (o createProviderAttributeCondition) set(provider *pb.WorkloadIdentityProvider) {
	provider.AttributeCondition = string(o)
}

// WithCreateProviderAttributeCondition sets the CEL expression a token's claims
// must satisfy to be accepted. Left unset, every token the issuer signed is
// accepted.
func WithCreateProviderAttributeCondition(condition string) CreateProviderOption {
	return createProviderAttributeCondition(condition)
}

type createProviderJWKSJSON string

func (o createProviderJWKSJSON) set(provider *pb.WorkloadIdentityProvider) {
	provider.JwksJson = string(o)
}

// WithCreateProviderJWKSJSON stores the issuer's key set on the provider, so
// tokens are verified against it. Left unset, the keys are discovered from the
// issuer.
func WithCreateProviderJWKSJSON(jwksJSON string) CreateProviderOption {
	return createProviderJWKSJSON(jwksJSON)
}

// CreateProvider creates a provider in a pool, which must be active.
//
// issuerURI and mapping are required by the server, which is why they are
// arguments rather than options.
func (c *Client) CreateProvider(
	ctx context.Context, poolName, providerID, issuerURI string, mapping *pb.AttributeMapping,
	opts ...CreateProviderOption,
) (Provider, error) {
	provider := &pb.WorkloadIdentityProvider{
		IssuerUri:        issuerURI,
		AttributeMapping: mapping,
	}
	for _, opt := range opts {
		opt.set(provider)
	}

	return c.client.CreateWorkloadIdentityProvider(ctx, &pb.CreateWorkloadIdentityProviderRequest{
		Parent:                     poolName,
		WorkloadIdentityProviderId: providerID,
		WorkloadIdentityProvider:   provider,
	})
}

func (c *Client) GetProvider(ctx context.Context, name string) (Provider, error) {
	return c.client.GetWorkloadIdentityProvider(ctx, &pb.GetWorkloadIdentityProviderRequest{Name: name})
}

type UpdateProviderOption interface {
	set(*pb.UpdateWorkloadIdentityProviderRequest)
}

type updateProviderIssuerURI string

func (o updateProviderIssuerURI) set(request *pb.UpdateWorkloadIdentityProviderRequest) {
	request.WorkloadIdentityProvider.IssuerUri = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "issuer_uri")
}

func WithUpdateProviderIssuerURI(issuerURI string) UpdateProviderOption {
	return updateProviderIssuerURI(issuerURI)
}

type updateProviderAllowedAudiences []string

func (o updateProviderAllowedAudiences) set(request *pb.UpdateWorkloadIdentityProviderRequest) {
	request.WorkloadIdentityProvider.AllowedAudiences = o
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "allowed_audiences")
}

// WithUpdateProviderAllowedAudiences replaces the audience set wholesale,
// which is what the server does with it.
func WithUpdateProviderAllowedAudiences(audiences []string) UpdateProviderOption {
	return updateProviderAllowedAudiences(audiences)
}

type updateProviderAttributeMapping struct {
	mapping *pb.AttributeMapping
}

func (o updateProviderAttributeMapping) set(request *pb.UpdateWorkloadIdentityProviderRequest) {
	request.WorkloadIdentityProvider.AttributeMapping = o.mapping
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "attribute_mapping")
}

// WithUpdateProviderAttributeMapping replaces the attribute mapping as a
// whole, which is what the server does with it.
func WithUpdateProviderAttributeMapping(mapping *pb.AttributeMapping) UpdateProviderOption {
	return updateProviderAttributeMapping{mapping: mapping}
}

type updateProviderAttributeCondition string

func (o updateProviderAttributeCondition) set(request *pb.UpdateWorkloadIdentityProviderRequest) {
	request.WorkloadIdentityProvider.AttributeCondition = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "attribute_condition")
}

// WithUpdateProviderAttributeCondition changes the CEL condition. An empty
// string clears it, which is why this is named in the mask rather than skipped
// when empty: without the path the server leaves the stored value alone.
func WithUpdateProviderAttributeCondition(condition string) UpdateProviderOption {
	return updateProviderAttributeCondition(condition)
}

type updateProviderJWKSJSON string

func (o updateProviderJWKSJSON) set(request *pb.UpdateWorkloadIdentityProviderRequest) {
	request.WorkloadIdentityProvider.JwksJson = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "jwks_json")
}

// WithUpdateProviderJWKSJSON changes the stored key set. An empty string
// clears it, so the keys are discovered from the issuer from then on.
func WithUpdateProviderJWKSJSON(jwksJSON string) UpdateProviderOption {
	return updateProviderJWKSJSON(jwksJSON)
}

// UpdateProvider changes the mutable fields of a provider.
//
// At least one option is required, and an option-less call is refused here
// rather than sent: an empty update mask means "every mutable field" under
// AIP-134, and the server implements exactly that, so the call would overwrite
// the issuer, the audiences, the mapping, the condition and the key set with
// whatever an empty request carries.
func (c *Client) UpdateProvider(ctx context.Context, name string, opts ...UpdateProviderOption) (Provider, error) {
	if len(opts) == 0 {
		return nil, fmt.Errorf("UpdateProvider needs at least one field to update, because an empty update mask means every mutable field")
	}

	request := &pb.UpdateWorkloadIdentityProviderRequest{
		WorkloadIdentityProvider: &pb.WorkloadIdentityProvider{Name: name},
		UpdateMask:               &fieldmaskpb.FieldMask{},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.UpdateWorkloadIdentityProvider(ctx, request)
}

// DeleteProvider soft-deletes a provider. The returned resource carries state
// STATE_DELETED; the provider is not removed and its name stays taken until
// UndeleteProvider restores it.
func (c *Client) DeleteProvider(ctx context.Context, name string) (Provider, error) {
	return c.client.DeleteWorkloadIdentityProvider(ctx, &pb.DeleteWorkloadIdentityProviderRequest{Name: name})
}

func (c *Client) UndeleteProvider(ctx context.Context, name string) (Provider, error) {
	return c.client.UndeleteWorkloadIdentityProvider(ctx, &pb.UndeleteWorkloadIdentityProviderRequest{Name: name})
}

// PaginateProviders lists the providers of a pool, named by its full resource
// name. showDeleted also returns providers in state STATE_DELETED.
func (c Client) PaginateProviders(poolName string, showDeleted bool) pagination.Paginator {
	request := &pb.ListWorkloadIdentityProvidersRequest{
		Parent:      poolName,
		ShowDeleted: showDeleted,
	}

	return func(ctx context.Context, first, last *int, before, after pagination.Cursor) (*pagination.Connection, error) {
		connection := &pagination.Connection{
			PageInfo: pagination.PageInfo{},
		}
		if first != nil {
			request.PageSize = int32(*first)
		}
		if after != nil {
			request.PageToken = after.GetCursor()
		}

		response, err := c.client.ListWorkloadIdentityProviders(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, provider := range response.GetWorkloadIdentityProviders() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Provider(provider),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}
