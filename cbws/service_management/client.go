// Package service_management wraps the service registration API, the
// producer-facing half of Service Management.
//
// Deliberately not the same thing as cbws/service_usage, which wraps the
// consumer-facing half. That one answers "may this project use this service"
// and its resources are projects/{project}/services/{service}; this one answers
// "does this service exist, who produces it, and what does enabling it entail",
// and its resources are services/{service}. Both are served by
// service-management, from two deployments behind one hostname.
package service_management

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	pb "go.cbws.cloud/api/service_management/service_management/v1alpha1"
	"go.cbws.cloud/sdk/client/grpc"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/cbws/go-pagination"
)

const endpoint = "servicemanagement.cbws.cloud:443"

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
		client:     pb.NewServiceManagementServiceClient(conn),
	}, nil
}

type Client struct {
	client     pb.ServiceManagementServiceClient
	clientConn io.Closer
}

func (c *Client) Close() error {
	return c.clientConn.Close()
}

// Service is a service definition. A pointer alias, so a nil Service is the
// "no such service" signal a caller can test, the way the other wrappers in
// this provider spell it.
type Service *pb.Service

// ResourceName is the AIP-122 name of a service definition, which is what its
// IAM policy hangs off and what the Terraform resource uses as its ID.
//
// Every name this package sends is built here, so callers pass the bare API
// hostname, for example compute.cbws.cloud, and never a half-assembled name.
func ResourceName(serviceName string) string {
	return "services/" + serviceName
}

// ServiceNameFromResource is the inverse, and reports InvalidArgument for
// anything that is not a service definition's name. The full
// //servicemanagement.cbws.xyz/services/{service} form is accepted too, because
// that is how IAM spells the same resource and how a policy refers to it.
//
// A global policy name is not accepted here, and that is the point of it being
// a sub-resource rather than a flag: a truncated or mistyped name fails instead
// of quietly widening a definition-policy write into a platform-wide one.
func ServiceNameFromResource(name string) (string, error) {
	trimmed := strings.TrimPrefix(name, "//servicemanagement.cbws.xyz/")

	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] != "services" || parts[1] == "" {
		return "", status.Error(codes.InvalidArgument,
			"name should be in format of services/{service}, for example services/compute.cbws.cloud")
	}

	return parts[1], nil
}

// globalPolicySuffix names a service's *global* policy rather than the
// definition itself. The two are different policies with very different reach,
// and the proxy tells them apart by exactly this suffix.
const globalPolicySuffix = "/globalPolicy"

// GlobalPolicyResourceName is the resource a service's global policy is read
// and written under, services/{service}/globalPolicy.
//
// Deliberately not the name IAM stores it under, which is //{service}/global.
// That translation is Service Management's, and it is the reason this is a
// proxy rather than a passthrough: the caller names a service it produces, and
// the proxy decides which IAM resource that means.
func GlobalPolicyResourceName(serviceName string) string {
	return ResourceName(serviceName) + globalPolicySuffix
}

// ServiceNameFromGlobalPolicyResource is the inverse, and accepts only the
// global policy form. A plain definition name is rejected rather than treated
// as the global policy of that service.
func ServiceNameFromGlobalPolicyResource(name string) (string, error) {
	trimmed, found := strings.CutSuffix(name, globalPolicySuffix)
	if !found {
		return "", status.Error(codes.InvalidArgument,
			"name should be in format of services/{service}/globalPolicy, for example services/compute.cbws.cloud/globalPolicy")
	}

	serviceName, err := ServiceNameFromResource(trimmed)
	if err != nil {
		return "", status.Error(codes.InvalidArgument,
			"name should be in format of services/{service}/globalPolicy, for example services/compute.cbws.cloud/globalPolicy")
	}

	return serviceName, nil
}

// launchStagePrefix is what every LaunchStage enum name starts with. The
// provider spells a stage without it, as GA rather than LAUNCH_STAGE_GA, since
// the attribute name already says what kind of value it holds.
const launchStagePrefix = "LAUNCH_STAGE_"

// LaunchStageNames lists the stages a definition can be given, in enum order
// and without the prefix. UNSPECIFIED is left out, because the server refuses
// it as a value to set.
func LaunchStageNames() []string {
	stages := make([]int32, 0, len(pb.LaunchStage_name))
	for number := range pb.LaunchStage_name {
		if number != int32(pb.LaunchStage_LAUNCH_STAGE_UNSPECIFIED) {
			stages = append(stages, number)
		}
	}
	slices.Sort(stages)

	names := make([]string, 0, len(stages))
	for _, number := range stages {
		names = append(names, strings.TrimPrefix(pb.LaunchStage_name[number], launchStagePrefix))
	}

	return names
}

// ParseLaunchStage turns a stage as LaunchStageNames spells it into the enum,
// and reports InvalidArgument for anything else, UNSPECIFIED included.
func ParseLaunchStage(name string) (pb.LaunchStage, error) {
	number, ok := pb.LaunchStage_value[launchStagePrefix+name]
	if !ok || number == int32(pb.LaunchStage_LAUNCH_STAGE_UNSPECIFIED) {
		return pb.LaunchStage_LAUNCH_STAGE_UNSPECIFIED, status.Errorf(codes.InvalidArgument,
			"launch stage should be one of %s, got %q", strings.Join(LaunchStageNames(), ", "), name)
	}

	return pb.LaunchStage(number), nil
}

// LaunchStageName is the inverse of ParseLaunchStage. UNSPECIFIED, and a number
// this build of the protobufs does not know, both come back as an empty string:
// neither is a stage the provider could send back, so neither is given a name.
func LaunchStageName(stage pb.LaunchStage) string {
	if stage == pb.LaunchStage_LAUNCH_STAGE_UNSPECIFIED {
		return ""
	}

	name, ok := pb.LaunchStage_name[int32(stage)]
	if !ok {
		return ""
	}

	return strings.TrimPrefix(name, launchStagePrefix)
}

type CreateServiceOption interface {
	set(*pb.CreateServiceRequest)
}

type createServiceDescription string

func (o createServiceDescription) set(request *pb.CreateServiceRequest) {
	request.Service.Description = string(o)
}

// WithCreateServiceDescription sets the one sentence of customer-facing prose
// on a definition. Unlike the title, which a consumer sees when listing
// services, this leaves Service Management entirely: resource accounting reads
// the column and renders it into the usage document a customer sees.
func WithCreateServiceDescription(description string) CreateServiceOption {
	return createServiceDescription(description)
}

type createServiceLaunchStage pb.LaunchStage

func (o createServiceLaunchStage) set(request *pb.CreateServiceRequest) {
	request.Service.LaunchStage = pb.LaunchStage(o)
}

// WithCreateServiceLaunchStage sets how far the service is from general
// availability. Without it the server stores INTERNAL. The stage is a label for
// consumers and documentation only: who may enable the service is decided by
// the service's IAM policy, not by its stage.
func WithCreateServiceLaunchStage(stage pb.LaunchStage) CreateServiceOption {
	return createServiceLaunchStage(stage)
}

type createServiceAgent struct {
	role  string
	label string
}

func (o createServiceAgent) set(request *pb.CreateServiceRequest) {
	request.Service.ServiceAgentRole = o.role
	request.Service.ServiceAgentDomainLabel = o.label
}

// WithCreateServiceAgent configures the service's agent. One option for both
// fields rather than two, because they are one setting in two columns and the
// server rejects half a pair: an agent is created only when both are present,
// so a definition carrying one of them looks configured and behaves as if it is
// not.
func WithCreateServiceAgent(role, domainLabel string) CreateServiceOption {
	return createServiceAgent{role: role, label: domainLabel}
}

type createServiceDependencies []string

func (o createServiceDependencies) set(request *pb.CreateServiceRequest) {
	for _, dependency := range o {
		request.Service.Dependencies = append(request.Service.Dependencies, ResourceName(dependency))
	}
}

// WithCreateServiceDependencies names the services that must be enabled before
// this one, by their API hostnames.
func WithCreateServiceDependencies(services []string) CreateServiceOption {
	return createServiceDependencies(services)
}

// CreateService registers a service definition.
//
// serviceName is the API hostname and producerProject the bare project ID.
// Those two and the title are required by the server, which is why they are
// arguments rather than options.
func (c *Client) CreateService(ctx context.Context, serviceName, title, producerProject string, opts ...CreateServiceOption) (Service, error) {
	request := &pb.CreateServiceRequest{
		Service: &pb.Service{
			ServiceName:     serviceName,
			Title:           title,
			ProducerProject: fmt.Sprintf("projects/%s", producerProject),
		},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.CreateService(ctx, request)
}

func (c *Client) GetService(ctx context.Context, serviceName string) (Service, error) {
	return c.client.GetService(ctx, &pb.GetServiceRequest{
		Name: ResourceName(serviceName),
	})
}

type UpdateServiceOption interface {
	set(*pb.UpdateServiceRequest)
}

type updateServiceTitle string

func (o updateServiceTitle) set(request *pb.UpdateServiceRequest) {
	request.Service.Title = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "title")
}

func WithUpdateServiceTitle(title string) UpdateServiceOption {
	return updateServiceTitle(title)
}

type updateServiceDescription string

func (o updateServiceDescription) set(request *pb.UpdateServiceRequest) {
	request.Service.Description = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "description")
}

// WithUpdateServiceDescription changes the customer-facing prose. An empty
// string clears it, which is why this is named in the mask rather than skipped
// when empty: without the path the server leaves the stored value alone, so a
// description could be set and never unset.
func WithUpdateServiceDescription(description string) UpdateServiceOption {
	return updateServiceDescription(description)
}

type updateServiceLaunchStage pb.LaunchStage

func (o updateServiceLaunchStage) set(request *pb.UpdateServiceRequest) {
	request.Service.LaunchStage = pb.LaunchStage(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "launch_stage")
}

// WithUpdateServiceLaunchStage moves the service to another launch stage. The
// server refuses UNSPECIFIED here with InvalidArgument, since a stage can be
// changed but never removed.
func WithUpdateServiceLaunchStage(stage pb.LaunchStage) UpdateServiceOption {
	return updateServiceLaunchStage(stage)
}

type updateServiceAgentRole string

func (o updateServiceAgentRole) set(request *pb.UpdateServiceRequest) {
	request.Service.ServiceAgentRole = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "service_agent_role")
}

// WithUpdateServiceAgentRole changes the role the agent is granted on a
// consumer project. There is no matching option for the domain label, which is
// immutable: the label is part of the identity of every agent account already
// created, so changing it would leave existing bindings pointing at accounts
// that do not exist and token vending for them would fail.
//
// An empty role clears the agent role. The server refuses that on a definition
// with no domain label, since an agent role without a label is half a setting.
func WithUpdateServiceAgentRole(role string) UpdateServiceOption {
	return updateServiceAgentRole(role)
}

type updateServiceDependencies []string

func (o updateServiceDependencies) set(request *pb.UpdateServiceRequest) {
	for _, dependency := range o {
		request.Service.Dependencies = append(request.Service.Dependencies, ResourceName(dependency))
	}
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "dependencies")
}

// WithUpdateServiceDependencies replaces the dependency set wholesale, which is
// what the server does with it. An empty slice is therefore meaningful: it
// removes every dependency, and is not the same as leaving the option off,
// which leaves the current set alone.
func WithUpdateServiceDependencies(services []string) UpdateServiceOption {
	return updateServiceDependencies(services)
}

// UpdateService changes the mutable fields of a definition.
//
// At least one option is required, and an option-less call is refused here
// rather than sent. An empty update mask means "every mutable field" under
// AIP-134, and the server implements exactly that, so the call would overwrite
// the title, the description, the agent role and the dependency set with
// whatever an empty request carries. The description is the
// one of those whose loss is visible to a customer rather than only to the
// producer, which is what makes this guard worth keeping rather than relaxing.
func (c *Client) UpdateService(ctx context.Context, serviceName string, opts ...UpdateServiceOption) (Service, error) {
	if len(opts) == 0 {
		return nil, status.Error(codes.InvalidArgument,
			"UpdateService needs at least one field to update, because an empty update mask means every mutable field")
	}

	request := &pb.UpdateServiceRequest{
		Service: &pb.Service{
			Name: ResourceName(serviceName),
		},
		UpdateMask: &fieldmaskpb.FieldMask{},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.UpdateService(ctx, request)
}

// DeleteService removes a definition.
//
// The server refuses while any project still has the service enabled, or while
// another service depends on it, with FailedPrecondition. That is a guard
// rather than a race: deleting a bound service would disable it everywhere at
// once, silently.
func (c *Client) DeleteService(ctx context.Context, serviceName string) error {
	_, err := c.client.DeleteService(ctx, &pb.DeleteServiceRequest{
		Name: ResourceName(serviceName),
	})

	return err
}

// PaginateServices lists the definitions one project produces.
//
// The producer project is required rather than optional, even though the
// request field is not: an unscoped list authorizes against nothing, so the
// server refuses one. Every caller here has a project to hand.
func (c Client) PaginateServices(producerProject string) pagination.Paginator {
	request := &pb.ListServicesRequest{
		Parent: fmt.Sprintf("projects/%s", producerProject),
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

		response, err := c.client.ListServices(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, service := range response.GetServices() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Service(service),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}

// ServiceConfig is a service config version: an immutable, versioned snapshot
// of a service's metrics, metric rules, quota limits, monitored resources and
// billing destinations. A pointer alias, the same as Service, so a nil
// ServiceConfig is the "no such version" signal a caller can test.
type ServiceConfig *pb.ServiceConfig

// ServiceConfigName is the AIP-122 name of a service config version,
// services/{service}/configs/{config}.
func ServiceConfigName(serviceName, configID string) string {
	return fmt.Sprintf("%s/configs/%s", ResourceName(serviceName), configID)
}

// LatestServiceConfigName is ServiceConfigName with the literal `latest`
// segment GetServiceConfig accepts in place of a config id, resolving to the
// newest version for a service without a separate ListServiceConfigs round
// trip.
func LatestServiceConfigName(serviceName string) string {
	return ServiceConfigName(serviceName, "latest")
}

// CreateServiceConfig submits a new config version for serviceName. There is
// no UpdateServiceConfig or DeleteServiceConfig RPC: submission is
// whole-document and the new version's metrics, metric rules, quota limits,
// monitored resources and billing destinations replace the previous
// version's entirely, becoming the service's live config immediately. A
// caller that wants to change one field of a config submits a full
// ServiceConfig with every field set, the same as a plain field on the
// struct it is building.
func (c *Client) CreateServiceConfig(ctx context.Context, serviceName string, config *pb.ServiceConfig) (ServiceConfig, error) {
	return c.client.CreateServiceConfig(ctx, &pb.CreateServiceConfigRequest{
		Parent:        ResourceName(serviceName),
		ServiceConfig: config,
	})
}

// GetServiceConfig returns one config version by its full resource name,
// services/{service}/configs/{config}. Unlike LatestServiceConfigName's
// callers, a Terraform resource reads back the specific version it created
// or imported, not whatever is newest - a version that is no longer the
// service's active one is still a valid, existing version, and resolving
// "latest" here would make Read report drift for a config a producer meant
// to keep exactly as submitted.
func (c *Client) GetServiceConfig(ctx context.Context, name string) (ServiceConfig, error) {
	return c.client.GetServiceConfig(ctx, &pb.GetServiceConfigRequest{
		Name: name,
	})
}
