package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sCluster reads one cluster, so that a configuration can attach a
// node pool to a cluster it does not manage, or feed a cluster's endpoint to
// something downstream.
//
// Unlike a resource's Read, a cluster that does not exist is an error here
// rather than drift: a data source that cannot find its subject has nothing to
// return, and failing the plan is the point of looking it up.
func dataSourceK8sCluster() *schema.Resource {
	return &schema.Resource{
		Description: "Looks up a Kubernetes cluster, so that a configuration can refer to one it " +
			"does not manage and fail at plan time if it is missing.",

		ReadContext: withDiag(dataSourceK8sClusterRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The short name of the cluster, for example `some-cluster`.",
			},
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateRegion(),
				Description: "The region the cluster lives in, for example `nl-ein`. Defaults to " +
					"the provider's `region`.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The project the cluster belongs to. Defaults to the provider's " +
					"`project`.",
			},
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
			"version": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The Kubernetes version of the control plane.",
			},
			"state": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The lifecycle state of the cluster.",
			},
			"etag": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The cluster's value when it was read.",
			},
			"certificate_authority": certificateAuthoritySchema(),
			"control_plane":         controlPlaneSchema(true),
			"control_plane_logging": controlPlaneLoggingSchema(true),
			"access":                accessSchema(true),
		},
	}
}

func dataSourceK8sClusterRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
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

	cluster, err := config.clientK8s.GetCluster(ctx, name)
	if err != nil {
		return fmt.Errorf("error when reading cluster %s: %w", name, err)
	}

	d.SetId(cluster.Name)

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
	_ = d.Set("project", project)
	_ = d.Set("region", region)

	return nil
}
