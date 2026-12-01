package cbws

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
)

// certificateAuthoritySchema is the trust anchor a client verifies the
// cluster's API server against, shared by the cluster resource and both cluster
// data sources.
//
// The API models it as a message holding one repeated field. It is flattened to
// the certificates themselves here, because the whole point of reading it is to
// hand it to something that takes PEM, and a caller reaching through a
// single-element block for a single-field message gains nothing for the extra
// index.
func certificateAuthoritySchema() *schema.Schema {
	return &schema.Schema{
		Type:     schema.TypeList,
		Computed: true,
		Elem:     &schema.Schema{Type: schema.TypeString},
		Description: "The PEM certificates the cluster's API server certificate is verified " +
			"against, which is what a `kubernetes` provider block's `cluster_ca_certificate` " +
			"takes.\n\n" +
			"Empty when the API server presents a certificate chaining to a publicly trusted " +
			"root, which a client then verifies the way it verifies any other HTTPS endpoint. " +
			"Empty is never a reason to skip verification.\n\n" +
			"More than one entry is what a change of trust anchor looks like: both are served " +
			"while clients move across, so a client trusts every entry rather than the first " +
			"one it reads. It is a certificate and not a credential, so it identifies the " +
			"cluster and grants nothing.",
	}
}

// flattenCertificateAuthority renders the trust anchor as the list of strings
// the schema stores.
//
// A cluster without one yields an empty list rather than a null, so that a
// configuration indexing into it fails on the length rather than on the type.
func flattenCertificateAuthority(authority *k8spb.Cluster_CertificateAuthority) []interface{} {
	pems := authority.GetPem()
	certificates := make([]interface{}, 0, len(pems))
	for _, pem := range pems {
		certificates = append(certificates, string(pem))
	}

	return certificates
}
