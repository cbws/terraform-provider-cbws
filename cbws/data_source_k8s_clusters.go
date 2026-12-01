package cbws

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/go-pagination"
	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// dataSourceK8sClusters lists the clusters of a project, optionally narrowed to
// one region.
//
// The whole listing is drained rather than one page taken: a data source that
// silently stopped at the default page size would read as "these are all the
// clusters" and be wrong for exactly the projects that have enough of them to
// matter.
func dataSourceK8sClusters() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the Kubernetes clusters of a project, across every region or within " +
			"one.",

		ReadContext: withDiag(dataSourceK8sClustersRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				Description: "The project whose clusters are listed. Defaults to the provider's " +
					"`project`.",
			},
			// Unset means every region, which is what the API does with a
			// region of `-`. Spelling that wildcard is the provider's job
			// rather than the practitioner's.
			"region": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateRegion(),
				Description: "The region to list, for example `nl-ein`. Left unset, every region " +
					"is listed.",
			},
			"clusters": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The clusters found, in the order the platform returned them.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The full resource name of the cluster.",
						},
						"cluster_id": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The short name of the cluster.",
						},
						"region": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "The region the cluster lives in.",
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
						"certificate_authority": certificateAuthoritySchema(),
						"control_plane":         controlPlaneSchema(true),
						"control_plane_logging": controlPlaneLoggingSchema(true),
						"access":                accessSchema(true),
					},
				},
			},
		},
	}
}

func dataSourceK8sClustersRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	region := k8s.RegionsWildcard
	if configured, ok := d.GetOk("region"); ok {
		region = configured.(string)
	}

	edges, err := pagination.Iterate(ctx, config.clientK8s.PaginateClusters(project, region))
	if err != nil {
		return fmt.Errorf("error when listing the clusters of projects/%s: %w", project, err)
	}

	clusters := make([]interface{}, 0, len(edges))
	for _, edge := range edges {
		cluster := edge.Node.(k8s.Cluster)

		// A cluster whose name does not parse still belongs in the list. Its
		// derived attributes are the only thing that goes empty, and dropping
		// the row would be a silent truncation of the listing.
		_, clusterRegion, clusterID, _ := parseClusterName(cluster.Name)

		clusters = append(clusters, map[string]interface{}{
			"name":                  cluster.Name,
			"cluster_id":            clusterID,
			"region":                clusterRegion,
			"endpoint":              cluster.Endpoint,
			"version":               cluster.Version,
			"state":                 cluster.State.String(),
			"control_plane":         flattenControlPlane(cluster.ControlPlane),
			"control_plane_logging": flattenControlPlaneLogging(cluster.ControlPlaneLogging),
			"access":                flattenAccess(cluster.Access),
			"certificate_authority": flattenCertificateAuthority(cluster.CertificateAuthority),
		})
	}

	// The ID is the parent that was listed, so that repeating the same lookup
	// produces the same ID and the plan stays stable.
	d.SetId(k8s.ClusterParent(project, region))

	_ = d.Set("project", project)
	_ = d.Set("clusters", clusters)

	return nil
}
