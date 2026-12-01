// Package k8s wraps the Kubernetes API, which manages clusters, the node pools
// inside them and the nodes a pool brings up.
//
// The resources are regional and nest: a cluster is
// projects/{project}/regions/{region}/clusters/{cluster}, a node pool hangs off
// it as .../nodePools/{node_pool}, and a node off that as .../nodes/{node}.
// Every name this package sends is built by ClusterResourceName,
// NodePoolResourceName or NodeResourceName, so callers pass the parts and never
// a half-assembled name.
//
// Nodes are read-only. A node is what a pool's size and the autoscaler between
// them produce, so there is nothing for a caller to create and nothing to
// write, and this package offers only the two reads.
//
// Every mutation answers with a google.longrunning.Operation rather than the
// resource, so callers hand the operation to waitForOperation with the
// Operations client Longrunning returns.
package k8s

import (
	"context"
	"fmt"
	"io"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	pb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"go.cbws.cloud/sdk/client/grpc"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/cbws/go-pagination"
)

// endpoint is a dns:/// target rather than a bare host. The resolver behind a
// bare host cannot read the gRPC service config a service publishes in DNS, so
// writing it this way keeps any retry policy and per-method deadline the
// service serves applicable. An override configured on the provider replaces
// this whole target, prefix included.
const endpoint = "dns:///k8s.cbws.cloud:443"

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
		clientConn:  conn,
		client:      pb.NewKubernetesServiceClient(conn),
		longrunning: longrunningpb.NewOperationsClient(conn),
	}, nil
}

type Client struct {
	client      pb.KubernetesServiceClient
	longrunning longrunningpb.OperationsClient
	clientConn  io.Closer
}

func (c *Client) Close() error {
	return c.clientConn.Close()
}

// Longrunning is the Operations client for the same connection, which is what
// the operation returned by every mutation here is polled on.
func (c *Client) Longrunning() longrunningpb.OperationsClient {
	return c.longrunning
}

// Cluster and NodePool are pointer aliases, so a nil value is the "no such
// resource" signal a caller can test, the way the other wrappers in this
// provider spell it.
type (
	Cluster  *pb.Cluster
	NodePool *pb.NodePool
	Node     *pb.Node
)

// ClusterResourceName is the AIP-122 name of a cluster, which is what the
// Terraform resource uses as its ID.
func ClusterResourceName(project, region, cluster string) string {
	return fmt.Sprintf("projects/%s/regions/%s/clusters/%s", project, region, cluster)
}

// ClusterParent is the region a cluster lives in, which is what ListClusters
// takes.
//
// A region of "-" lists every region, and so does naming the project alone;
// RegionsWildcard spells the first of those.
func ClusterParent(project, region string) string {
	return fmt.Sprintf("projects/%s/regions/%s", project, region)
}

// RegionsWildcard is the region that means "every region" in a list parent.
const RegionsWildcard = "-"

// NodePoolResourceName is the AIP-122 name of a node pool. The cluster is
// passed as its own full resource name, because that is the only thing that
// carries both the project and the region a pool inherits.
func NodePoolResourceName(clusterName, nodePool string) string {
	return fmt.Sprintf("%s/nodePools/%s", clusterName, nodePool)
}

// NodePoolsWildcard is the node pool that means "every pool in the cluster",
// and it is accepted wherever a node names or hangs off a pool.
//
// It is what asks which node in a cluster is unready without having to work out
// which pool holds it first. GetNode takes it as well as ListNodes, so a node a
// cluster-wide listing turned up can be read straight back without carrying its
// pool across, and the node comes back under the pool that really holds it
// rather than under the wildcard.
const NodePoolsWildcard = "-"

// NodeResourceName is the AIP-122 name of a node. The pool is passed as its own
// full resource name, which may be one built with NodePoolsWildcard.
//
// The last segment is the name the node carries inside the cluster, so it is
// the name kubectl already shows and can be passed straight back here.
func NodeResourceName(nodePoolName, node string) string {
	return fmt.Sprintf("%s/nodes/%s", nodePoolName, node)
}

// AutoscalerSetting names one setting of the component that adds and removes a
// cluster's nodes.
//
// A setting is named individually or not at all. The API refuses a mask path
// naming control_plane or a component beneath it, so a client that read a
// cluster and wrote the whole message back cannot change a setting it never
// meant to.
type AutoscalerSetting string

const (
	SettingScaleDownUnneededTime         AutoscalerSetting = "scale_down_unneeded_time"
	SettingScaleDownDelayAfterAdd        AutoscalerSetting = "scale_down_delay_after_add"
	SettingScaleDownUtilizationThreshold AutoscalerSetting = "scale_down_utilization_threshold"
	SettingExpander                      AutoscalerSetting = "expander"
	SettingMaxGracefulTermination        AutoscalerSetting = "max_graceful_termination"
	SettingScaleDownDelayAfterDelete     AutoscalerSetting = "scale_down_delay_after_delete"
	SettingScaleDownDelayAfterFailure    AutoscalerSetting = "scale_down_delay_after_failure"
	SettingScaleDownUnreadyTime          AutoscalerSetting = "scale_down_unready_time"
	SettingSkipNodesWithLocalStorage     AutoscalerSetting = "skip_nodes_with_local_storage"
	SettingSkipNodesWithSystemPods       AutoscalerSetting = "skip_nodes_with_system_pods"
	SettingIgnoreDaemonSetsUtilization   AutoscalerSetting = "ignore_daemonsets_utilization"
	SettingMaxNodeProvisionTime          AutoscalerSetting = "max_node_provision_time"
	SettingNewPodScaleUpDelay            AutoscalerSetting = "new_pod_scale_up_delay"
)

// autoscalerPathPrefix is where these settings sit within a cluster, so that a
// caller names one in an update the same way it read it.
const autoscalerPathPrefix = "control_plane.cluster_autoscaler."

// Path is the update mask path naming this setting.
func (s AutoscalerSetting) Path() string {
	return autoscalerPathPrefix + string(s)
}

// access carries the three settings an update writes. A nil field is one the
// caller is not writing, which leaves it as it stands.
type access struct {
	authentication   *bool
	roleBindings     *bool
	iamAuthorization *bool
}

func (o access) message() *pb.Cluster_Access {
	return &pb.Cluster_Access{
		Authentication:   o.authentication,
		RoleBindings:     o.roleBindings,
		IamAuthorization: o.iamAuthorization,
	}
}

// AccessSetting names one of the cluster's access settings.
//
// They are named individually for the same reason the autoscaler's settings
// are: the API refuses `access` as a mask path in its own right, so a client
// that read a cluster and wrote the whole message back cannot change a setting
// it never meant to.
type AccessSetting string

const (
	SettingAuthentication   AccessSetting = "authentication"
	SettingRoleBindings     AccessSetting = "role_bindings"
	SettingIamAuthorization AccessSetting = "iam_authorization"
)

// accessPathPrefix is where these settings sit within a cluster, so that a
// caller names one in an update the same way it read it.
const accessPathPrefix = "access."

// Path is the update mask path naming this setting.
func (s AccessSetting) Path() string {
	return accessPathPrefix + string(s)
}

func (c *Client) GetCluster(ctx context.Context, name string) (Cluster, error) {
	return c.client.GetCluster(ctx, &pb.GetClusterRequest{Name: name})
}

type UpdateClusterOption interface {
	set(*pb.UpdateClusterRequest)
}

type updateClusterVersion string

func (o updateClusterVersion) set(request *pb.UpdateClusterRequest) {
	request.Cluster.Version = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "version")
}

// WithUpdateClusterVersion upgrades the control plane. Kubernetes cannot be
// downgraded and moves one minor version at a time, so reaching a further
// version is a sequence of calls rather than one.
func WithUpdateClusterVersion(version string) UpdateClusterOption {
	return updateClusterVersion(version)
}

type updateClusterAutoscaler struct {
	settings *pb.Cluster_ControlPlane_ClusterAutoscaler
	named    []AutoscalerSetting
}

func (o updateClusterAutoscaler) set(request *pb.UpdateClusterRequest) {
	request.Cluster.ControlPlane = &pb.Cluster_ControlPlane{ClusterAutoscaler: o.settings}
	for _, setting := range o.named {
		request.UpdateMask.Paths = append(request.UpdateMask.Paths, setting.Path())
	}
}

// WithUpdateClusterAutoscaler writes the settings named in named, taking their
// values from settings.
//
// The two arguments do different jobs and both are needed. named is what the
// update mask carries and decides which settings are written at all; settings
// carries the values, and a value it holds for something named nowhere is
// dropped by the service rather than written. A setting that is named while
// settings leaves its field unset is returned to the platform's default for the
// cluster's Kubernetes version, which is not the same as writing the value that
// default happens to have today.
//
// Naming nothing adds no mask path, which UpdateCluster refuses rather than
// sends.
func WithUpdateClusterAutoscaler(
	settings *pb.Cluster_ControlPlane_ClusterAutoscaler, named ...AutoscalerSetting,
) UpdateClusterOption {
	return updateClusterAutoscaler{settings: settings, named: named}
}

type updateClusterLogging []pb.Cluster_ControlPlaneLogging_Component

func (o updateClusterLogging) set(request *pb.UpdateClusterRequest) {
	request.Cluster.ControlPlaneLogging = &pb.Cluster_ControlPlaneLogging{Components: o}
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, loggingPath)
}

// loggingPath names the set of collected components. The service accepts the
// message and this field as the same path, because the message carries one
// field and so naming either selects the same set; the field is spelled here so
// that what is written reads the same way the autoscaler's settings do.
const loggingPath = "control_plane_logging.components"

// WithUpdateClusterLogging replaces the set of components whose logs are
// collected.
//
// It replaces rather than adds, so a caller turning one more component on sends
// the whole set it wants, and naming nothing collects nothing rather than
// leaving the set alone. A caller that means to leave it alone passes this
// option not at all.
//
// Changing this passes nothing to the programs that run the cluster, so unlike
// every setting under control_plane it does not replace the control plane.
func WithUpdateClusterLogging(components ...pb.Cluster_ControlPlaneLogging_Component) UpdateClusterOption {
	return updateClusterLogging(components)
}

type updateClusterAccess struct {
	settings access
	named    []AccessSetting
}

func (o updateClusterAccess) set(request *pb.UpdateClusterRequest) {
	request.Cluster.Access = o.settings.message()
	for _, setting := range o.named {
		request.UpdateMask.Paths = append(request.UpdateMask.Paths, setting.Path())
	}
}

// WithUpdateClusterAccess writes the access settings named in named, taking
// their values from the three pointers.
//
// named and the values do different jobs, the way they do for the autoscaler:
// named is what the update mask carries and decides which settings are written
// at all, and a value held for something named nowhere is dropped by the
// service rather than written. A setting that is named while its pointer is nil
// is returned to its own default, which here is fixed rather than tied to a
// Kubernetes version: off for authentication and iam_authorization, on for
// role_bindings.
//
// Naming nothing adds no mask path, which UpdateCluster refuses rather than
// sends.
func WithUpdateClusterAccess(
	authentication, roleBindings, iamAuthorization *bool, named ...AccessSetting,
) UpdateClusterOption {
	return updateClusterAccess{
		settings: access{
			authentication:   authentication,
			roleBindings:     roleBindings,
			iamAuthorization: iamAuthorization,
		},
		named: named,
	}
}

type updateClusterEtag string

func (o updateClusterEtag) set(request *pb.UpdateClusterRequest) {
	request.Cluster.Etag = string(o)
}

// WithUpdateClusterEtag makes the update conditional on the cluster not having
// changed since it was read. It names no mask path, because the etag is a
// precondition on the write rather than a field being written.
func WithUpdateClusterEtag(etag string) UpdateClusterOption {
	return updateClusterEtag(etag)
}

// UpdateCluster changes the mutable fields of a cluster, which are its version
// and the control plane settings it names.
//
// At least one option is required, and an option-less call is refused here
// rather than sent: an empty update mask means "every mutable field" under
// AIP-134, so the call would be asking to overwrite them with whatever an empty
// request carries.
func (c *Client) UpdateCluster(ctx context.Context, name string, opts ...UpdateClusterOption) (*longrunningpb.Operation, error) {
	if len(opts) == 0 {
		return nil, status.Error(codes.InvalidArgument,
			"UpdateCluster needs at least one field to update, because an empty update mask means every mutable field")
	}

	request := &pb.UpdateClusterRequest{
		Cluster:    &pb.Cluster{Name: name},
		UpdateMask: &fieldmaskpb.FieldMask{},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	// An etag alone is a precondition with nothing to write, which is the same
	// empty mask the guard above refuses.
	if len(request.UpdateMask.Paths) == 0 {
		return nil, status.Error(codes.InvalidArgument,
			"UpdateCluster needs at least one field to update, because an empty update mask means every mutable field")
	}

	return c.client.UpdateCluster(ctx, request)
}

// PaginateClusters lists the clusters under a region, or under every region
// when region is RegionsWildcard.
func (c Client) PaginateClusters(project, region string) pagination.Paginator {
	request := &pb.ListClustersRequest{
		Parent: ClusterParent(project, region),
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

		response, err := c.client.ListClusters(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, cluster := range response.GetClusters() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Cluster(cluster),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}

type CreateNodePoolOption interface {
	set(*pb.CreateNodePoolRequest)
}

type createNodePoolNodeCount int32

func (o createNodePoolNodeCount) set(request *pb.CreateNodePoolRequest) {
	request.NodePool.NodeCount = int32(o)
}

// WithCreateNodePoolNodeCount fixes how many nodes the pool starts with. It is
// ignored while autoscaling is enabled, which sets the count from demand.
func WithCreateNodePoolNodeCount(nodeCount int32) CreateNodePoolOption {
	return createNodePoolNodeCount(nodeCount)
}

// autoscaling carries the three settings as plain values. Not the protobuf
// message itself: that one holds a mutex, so an option type aliasing it could
// not be passed by value.
type autoscaling struct {
	enabled      bool
	minNodeCount int32
	maxNodeCount int32
}

func (o autoscaling) message() *pb.NodePool_Autoscaling {
	return &pb.NodePool_Autoscaling{
		Enabled:      o.enabled,
		MinNodeCount: o.minNodeCount,
		MaxNodeCount: o.maxNodeCount,
	}
}

type createNodePoolAutoscaling autoscaling

func (o createNodePoolAutoscaling) set(request *pb.CreateNodePoolRequest) {
	request.NodePool.Autoscaling = autoscaling(o).message()
}

// WithCreateNodePoolAutoscaling lets the pool grow and shrink with demand. A
// minimum of zero is a real value, not an unset one: it lets an idle pool cost
// nothing.
func WithCreateNodePoolAutoscaling(enabled bool, minNodeCount, maxNodeCount int32) CreateNodePoolOption {
	return createNodePoolAutoscaling(autoscaling{
		enabled:      enabled,
		minNodeCount: minNodeCount,
		maxNodeCount: maxNodeCount,
	})
}

type createNodePoolVersion string

func (o createNodePoolVersion) set(request *pb.CreateNodePoolRequest) {
	request.NodePool.Version = string(o)
}

// WithCreateNodePoolVersion pins the pool's nodes to a Kubernetes version.
// Leaving it off is not the same as naming the cluster's version: a pool that
// declares none follows the cluster and moves when the cluster is upgraded,
// while a pool pinned to the number the cluster happens to be at stays put.
func WithCreateNodePoolVersion(version string) CreateNodePoolOption {
	return createNodePoolVersion(version)
}

// CreateNodePool creates a node pool in a cluster and returns the operation
// that builds it.
//
// clusterName is the cluster's full resource name, and machineType a machine
// type resource name such as zones/nl-ein-1/types/g4.16. Both are required by
// the service, which is why they are arguments rather than options; the zone in
// the machine type has to belong to the cluster's region.
func (c *Client) CreateNodePool(ctx context.Context, clusterName, nodePoolID, machineType string, opts ...CreateNodePoolOption) (*longrunningpb.Operation, error) {
	request := &pb.CreateNodePoolRequest{
		Parent:     clusterName,
		NodePoolId: nodePoolID,
		NodePool:   &pb.NodePool{MachineType: machineType},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	return c.client.CreateNodePool(ctx, request)
}

func (c *Client) GetNodePool(ctx context.Context, name string) (NodePool, error) {
	return c.client.GetNodePool(ctx, &pb.GetNodePoolRequest{Name: name})
}

type UpdateNodePoolOption interface {
	set(*pb.UpdateNodePoolRequest)
}

type updateNodePoolMachineType string

func (o updateNodePoolMachineType) set(request *pb.UpdateNodePoolRequest) {
	request.NodePool.MachineType = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "machine_type")
}

// WithUpdateNodePoolMachineType resizes the pool's nodes. Every node in the
// pool is replaced to do it, which takes as long as draining them takes.
func WithUpdateNodePoolMachineType(machineType string) UpdateNodePoolOption {
	return updateNodePoolMachineType(machineType)
}

type updateNodePoolNodeCount int32

func (o updateNodePoolNodeCount) set(request *pb.UpdateNodePoolRequest) {
	request.NodePool.NodeCount = int32(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "node_count")
}

func WithUpdateNodePoolNodeCount(nodeCount int32) UpdateNodePoolOption {
	return updateNodePoolNodeCount(nodeCount)
}

type updateNodePoolAutoscaling autoscaling

func (o updateNodePoolAutoscaling) set(request *pb.UpdateNodePoolRequest) {
	request.NodePool.Autoscaling = autoscaling(o).message()
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "autoscaling")
}

// WithUpdateNodePoolAutoscaling replaces the autoscaling settings wholesale.
// Disabling it is spelled as enabled=false rather than as leaving the option
// off, which would leave the current settings alone.
func WithUpdateNodePoolAutoscaling(enabled bool, minNodeCount, maxNodeCount int32) UpdateNodePoolOption {
	return updateNodePoolAutoscaling(autoscaling{
		enabled:      enabled,
		minNodeCount: minNodeCount,
		maxNodeCount: maxNodeCount,
	})
}

type updateNodePoolVersion string

func (o updateNodePoolVersion) set(request *pb.UpdateNodePoolRequest) {
	request.NodePool.Version = string(o)
	request.UpdateMask.Paths = append(request.UpdateMask.Paths, "version")
}

// WithUpdateNodePoolVersion pins the pool's nodes to a Kubernetes version.
//
// The empty string is not accepted by the service, so this cannot be used to
// return a pinned pool to following the cluster. A pool's nodes may trail the
// control plane but never lead it, and by at most three minor versions.
func WithUpdateNodePoolVersion(version string) UpdateNodePoolOption {
	return updateNodePoolVersion(version)
}

type updateNodePoolEtag string

func (o updateNodePoolEtag) set(request *pb.UpdateNodePoolRequest) {
	request.NodePool.Etag = string(o)
}

// WithUpdateNodePoolEtag makes the update conditional on the pool not having
// changed since it was read, and names no mask path for the same reason
// WithUpdateClusterEtag does not.
func WithUpdateNodePoolEtag(etag string) UpdateNodePoolOption {
	return updateNodePoolEtag(etag)
}

// UpdateNodePool changes the mutable fields of a node pool, which are its
// machine type, node count, autoscaling settings and Kubernetes version.
//
// At least one field has to be named, for the reason given on UpdateCluster.
func (c *Client) UpdateNodePool(ctx context.Context, name string, opts ...UpdateNodePoolOption) (*longrunningpb.Operation, error) {
	if len(opts) == 0 {
		return nil, status.Error(codes.InvalidArgument,
			"UpdateNodePool needs at least one field to update, because an empty update mask means every mutable field")
	}

	request := &pb.UpdateNodePoolRequest{
		NodePool:   &pb.NodePool{Name: name},
		UpdateMask: &fieldmaskpb.FieldMask{},
	}
	for _, opt := range opts {
		opt.set(request)
	}

	if len(request.UpdateMask.Paths) == 0 {
		return nil, status.Error(codes.InvalidArgument,
			"UpdateNodePool needs at least one field to update, because an empty update mask means every mutable field")
	}

	return c.client.UpdateNodePool(ctx, request)
}

func (c *Client) DeleteNodePool(ctx context.Context, name string) (*longrunningpb.Operation, error) {
	return c.client.DeleteNodePool(ctx, &pb.DeleteNodePoolRequest{Name: name})
}

// PaginateNodePools lists the node pools of one cluster, named by its full
// resource name.
func (c Client) PaginateNodePools(clusterName string) pagination.Paginator {
	request := &pb.ListNodePoolsRequest{
		Parent: clusterName,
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

		response, err := c.client.ListNodePools(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, nodePool := range response.GetNodePools() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: NodePool(nodePool),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}

// GetNode reads one node, including what it reports about itself.
//
// No read mask is sent, and that is what asks for node_status: the service
// answers with every part of a node when a request names no path, and leaves
// node_status out of a request that names other paths instead. The status is
// most of the reason to read a node, since it holds whether the node is
// accepting workloads and what is wrong when it is not.
//
// The pool inside name may be NodePoolsWildcard, which finds the node in
// whichever pool holds it. A node name is the name the node carries inside the
// cluster, so a cluster holds one node by that name however its pools are
// arranged.
func (c *Client) GetNode(ctx context.Context, name string) (Node, error) {
	return c.client.GetNode(ctx, &pb.GetNodeRequest{Name: name})
}

// PaginateNodes lists the nodes of one node pool, named by its full resource
// name, or of every pool in the cluster when that name was built with
// NodePoolsWildcard.
//
// It sends no read mask, for the reason given on GetNode.
func (c Client) PaginateNodes(nodePoolName string) pagination.Paginator {
	request := &pb.ListNodesRequest{
		Parent: nodePoolName,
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

		response, err := c.client.ListNodes(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, node := range response.GetNodes() {
			connection.Edges = append(connection.Edges, pagination.Edge{
				Node: Node(node),
			})
		}
		connection.PageInfo.EndCursor = pagination.StringCursor(response.GetNextPageToken())
		connection.PageInfo.HasNextPage = response.GetNextPageToken() != ""

		return connection, nil
	}
}
