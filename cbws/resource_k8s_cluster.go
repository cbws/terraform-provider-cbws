package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// resourceK8sCluster returns a *schema.Resource for a regional Kubernetes
// cluster.
//
// The version and the control plane settings are the mutable parts; everything
// else in the message is IMMUTABLE and therefore ForceNew here. Node pools are a
// resource of their own rather than a field of the cluster, so a cluster cannot
// gain or lose one by being updated, and a pool can be provisioning while the
// cluster around it serves.
func resourceK8sCluster() *schema.Resource {
	return &schema.Resource{
		Description: "A regional Kubernetes cluster, whose control plane serves once the cluster " +
			"reaches `STATE_ACTIVE`. Worker nodes belong to `cbws_k8s_node_pool` resources " +
			"attached to the cluster rather than to the cluster itself.\n\n" +
			"**A cluster cannot be created or destroyed from here,** because the API does not " +
			"offer either. Import an existing cluster with `terraform import`, or an `import` " +
			"block, and manage its version, control plane settings, logging and access from " +
			"here; its node pools can be created and destroyed normally. Destroying the " +
			"resource only removes the cluster from the state and leaves it running, and an " +
			"apply that would create one, including a change that forces replacement, fails.\n\n" +
			"An update waits for any change already rolling out to the cluster or to one of " +
			"its node pools, because changes to one cluster are carried out one at a time. Its " +
			"timeout has to cover that wait as well as its own rollout, and defaults to three " +
			"hours. An update whose timeout " +
			"runs out is still carried out.",

		CreateContext: withDiag(resourceK8sClusterCreate),
		ReadContext:   withDiag(resourceK8sClusterRead),
		UpdateContext: withDiag(resourceK8sClusterUpdate),
		DeleteContext: withDiag(resourceK8sClusterDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceK8sClusterImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
			// An upgrade rolls the control plane and keeps serving throughout,
			// so it is slow rather than urgent. It also queues behind any node
			// pool change rolling out to the cluster.
			Update: schema.DefaultTimeout(180 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(2, 63),
				Description: "The short name of the cluster, unique within its region. Changing " +
					"this forces a new cluster to be created.",
			},
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ForceNew:     true,
				ValidateFunc: validateRegion(),
				Description: "The region the cluster lives in, for example `nl-ein`. Defaults to " +
					"the provider's `region`. Changing this forces a new cluster to be created.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the cluster lives in. Defaults to the provider's " +
					"`project`. Changing this forces a new cluster to be created.",
			},
			// Not ForceNew: an upgrade is an update. The service accepts a
			// change that moves forward by at most one minor version and never
			// a downgrade, so reaching a further version is a sequence of
			// applies rather than one.
			"version": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The Kubernetes version of the control plane, as `major.minor.patch`. " +
					"Left unset, the platform chooses one and reports it here. Kubernetes cannot " +
					"be downgraded and upgrades one minor version at a time, so a change that " +
					"skips a minor version is refused: reach it with one apply per minor version.",
			},
			"control_plane":         controlPlaneSchema(false),
			"control_plane_logging": controlPlaneLoggingSchema(false),
			"access":                accessSchema(false),
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the cluster, " +
					"`projects/{project}/regions/{region}/clusters/{cluster_id}`.",
			},
			"parent": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the cluster's parent.",
			},
			"endpoint": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The HTTPS endpoint of the cluster's Kubernetes API server.",
			},
			"certificate_authority": certificateAuthoritySchema(),
			"state": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The lifecycle state of the cluster: `STATE_PROVISIONING`, " +
					"`STATE_ACTIVE`, `STATE_RECONCILING`, `STATE_DELETING` or `STATE_FAILED`. " +
					"A cluster is usable from `STATE_ACTIVE` onwards; `STATE_FAILED` means a " +
					"change will not complete on its own and the cluster has to be repaired or " +
					"destroyed.",
			},
			"etag": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The cluster's value when it was last read, sent back on update so " +
					"that a write is refused if the cluster changed in the meantime.",
			},
		},
	}
}

// resourceK8sClusterCreate refuses, because the API offers no way to create a
// cluster. It still has to exist: a resource that can be imported and updated
// is one Terraform may also plan to create.
func resourceK8sClusterCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	region, err := getRegion(d, config)
	if err != nil {
		return err
	}

	name := k8s.ClusterResourceName(project, region, d.Get("cluster_id").(string))

	return fmt.Errorf("cannot create cluster %s: clusters cannot be created through the CBWS API. "+
		"If the cluster exists, import it with `terraform import <address> %s` or an import block; "+
		"if this apply replaces a cluster, revert the change that forces the replacement", name, name)
}

func resourceK8sClusterRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	// Parsed before the config is touched so a malformed ID is an error rather
	// than something that reaches the API half-built.
	if _, _, _, ok := parseClusterName(d.Id()); !ok {
		return fmt.Errorf("invalid cluster ID %q, expected "+
			"projects/{project}/regions/{region}/clusters/{cluster_id}", d.Id())
	}

	config := meta.(*Config)

	cluster, err := config.clientK8s.GetCluster(ctx, d.Id())
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing cluster %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error when reading cluster %s: %w", d.Id(), err)
	}

	_ = d.Set("name", cluster.Name)
	_ = d.Set("parent", cluster.Parent)
	_ = d.Set("endpoint", cluster.Endpoint)
	_ = d.Set("version", cluster.Version)
	_ = d.Set("state", cluster.State.String())
	_ = d.Set("etag", cluster.Etag)
	_ = d.Set("control_plane", flattenControlPlane(cluster.ControlPlane))
	_ = d.Set("control_plane_logging", flattenControlPlaneLogging(cluster.ControlPlaneLogging))
	_ = d.Set("access", flattenAccess(cluster.Access))
	_ = d.Set("certificate_authority", flattenCertificateAuthority(cluster.CertificateAuthority))

	// Derive the configured attributes from the resource name so that an
	// import populates them. Without this the next plan sees an empty
	// `project`, `region` and `cluster_id` against a configuration that sets
	// them, and proposes a replacement.
	if project, region, clusterID, ok := parseClusterName(cluster.Name); ok {
		_ = d.Set("project", project)
		_ = d.Set("region", region)
		_ = d.Set("cluster_id", clusterID)
	}

	return nil
}

func resourceK8sClusterUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	opts := []k8s.UpdateClusterOption{}
	if d.HasChange("version") {
		opts = append(opts, k8s.WithUpdateClusterVersion(d.Get("version").(string)))
	}

	if changed := changedAutoscalerSettings(d); len(changed) > 0 {
		autoscaler, _, err := expandControlPlane(d.Get("control_plane"))
		if err != nil {
			return err
		}
		// A configuration that emptied the whole block still has settings to
		// name, and the message they are named against carries nothing.
		if autoscaler == nil {
			autoscaler = &k8spb.Cluster_ControlPlane_ClusterAutoscaler{}
		}

		opts = append(opts, k8s.WithUpdateClusterAutoscaler(autoscaler, changed...))
	}

	// The whole set travels whenever any of it moved, because the API replaces
	// the set rather than adding to it. An emptied set is a request to collect
	// nothing, which is why this is driven by HasChange rather than by the set
	// having anything in it.
	if d.HasChange("control_plane_logging") {
		opts = append(opts, k8s.WithUpdateClusterLogging(
			expandControlPlaneLogging(d.Get("control_plane_logging"))...))
	}

	if changed := changedAccessSettings(d); len(changed) > 0 {
		authentication, roleBindings, iamAuthorization, err := expandAccess(d.Get("access"))
		if err != nil {
			return err
		}

		opts = append(opts, k8s.WithUpdateClusterAccess(
			authentication, roleBindings, iamAuthorization, changed...))
	}

	// Nothing mutable moved, so there is nothing to send. An update mask with
	// no paths means every mutable field, which would ask the service to
	// overwrite them with what this request happens to carry.
	if len(opts) == 0 {
		return resourceK8sClusterRead(ctx, d, meta)
	}

	// The configuration behind a cluster is edited by operators as well, so the
	// etag read during refresh is what stops an apply from silently overwriting
	// a change it never saw.
	if etag, ok := d.GetOk("etag"); ok {
		opts = append(opts, k8s.WithUpdateClusterEtag(etag.(string)))
	}

	// The Kubernetes service adopts this header's value as the id of the
	// operation it records, and a repeat carrying the same value answers with
	// that operation instead of proposing the change a second time.
	ctx = withIdempotencyKey(ctx)

	operation, err := config.clientK8s.UpdateCluster(ctx, d.Id(), opts...)
	if err != nil {
		return fmt.Errorf("error updating cluster %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientK8s.Longrunning(), operation,
		d.Timeout(schema.TimeoutUpdate), fmt.Sprintf("update of cluster %s", d.Id())); err != nil {
		return err
	}

	if err := resourceK8sClusterRead(ctx, d, meta); err != nil {
		return err
	}

	return errorIfClusterFailed(d)
}

// resourceK8sClusterDelete forgets the cluster and leaves it running, because
// the API offers no way to delete one. Refusing instead would make every destroy
// of a configuration holding a cluster fail, node pools included, while the
// cluster stays the same either way.
func resourceK8sClusterDelete(_ context.Context, d *schema.ResourceData, _ interface{}) error {
	log.Printf("[WARN] Removing cluster %s from the state only: clusters cannot be deleted through the CBWS API, so it keeps running", d.Id())
	d.SetId("")

	return nil
}

func resourceK8sClusterImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, _, ok := parseClusterName(name); !ok {
		return nil, fmt.Errorf("invalid cluster ID %q, expected "+
			"projects/{project}/regions/{region}/clusters/{cluster_id}", name)
	}

	if err := resourceK8sClusterRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID for a cluster that does not exist, which is drift on a
	// refresh and a failed import here.
	if d.Id() == "" {
		return nil, fmt.Errorf("cluster %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// changedAutoscalerSettings reports which autoscaler settings this apply moves.
//
// The update mask is built from what changed rather than from what the block
// holds, because naming a setting is what writes it. A mask carrying every
// setting would rewrite the ones nobody touched, and it would write today's
// value for a setting that was deliberately left to the platform, pinning it
// against a default that moves with the Kubernetes version. A setting whose
// value went away is named with nothing behind it, which is how the default is
// asked for back.
func changedAutoscalerSettings(d *schema.ResourceData) []k8s.AutoscalerSetting {
	if !d.HasChange("control_plane") {
		return nil
	}

	changed := make([]k8s.AutoscalerSetting, 0, len(autoscalerSettings))
	for _, setting := range autoscalerSettings {
		if d.HasChange("control_plane.0.cluster_autoscaler.0." + string(setting.setting)) {
			changed = append(changed, setting.setting)
		}
	}

	return changed
}

// errorIfClusterFailed turns a cluster that ended a create or an update in
// STATE_FAILED into an error.
//
// The operation completing says the platform stopped working on the cluster,
// not that the cluster works. A failed change does not complete on its own, so
// reporting the apply as converged would leave a configuration claiming a
// cluster that cannot serve. Read does not do this: a failed cluster still has
// to be readable, or it could not be destroyed.
func errorIfClusterFailed(d *schema.ResourceData) error {
	if d.Id() == "" {
		return nil
	}

	if d.Get("state").(string) == k8spb.Cluster_STATE_FAILED.String() {
		return fmt.Errorf("cluster %s is in %s: the change did not complete and will not complete "+
			"on its own, so the cluster has to be repaired or destroyed",
			d.Id(), k8spb.Cluster_STATE_FAILED.String())
	}

	return nil
}

// parseClusterName splits a cluster resource name into its project, region and
// short name, reporting whether it had the
// projects/{project}/regions/{region}/clusters/{cluster_id} shape.
func parseClusterName(name string) (project, region, clusterID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "regions" || parts[4] != "clusters" {
		return "", "", "", false
	}
	// Not redundant with the count: a trailing slash leaves an empty final
	// segment, and an empty project or region would build a parent that matches
	// nothing.
	if parts[1] == "" || parts[3] == "" || parts[5] == "" {
		return "", "", "", false
	}

	return parts[1], parts[3], parts[5], true
}
