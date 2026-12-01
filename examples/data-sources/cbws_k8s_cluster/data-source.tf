# Reading a cluster this configuration does not manage, so that a node pool can
# be attached to it and the plan fails if it is missing.
data "cbws_k8s_cluster" "platform" {
  project    = "my-project"
  region     = "nl-ein"
  cluster_id = "some-cluster"
}

resource "cbws_k8s_node_pool" "workers" {
  cluster      = data.cbws_k8s_cluster.platform.name
  node_pool_id = "workers"
  machine_type = "zones/nl-ein-1/types/g4.16"
  node_count   = 3
}

output "api_server" {
  value = data.cbws_k8s_cluster.platform.endpoint
}

# Pointing a Kubernetes client at the cluster takes three things: where the API
# server is, what verifies it, and who is calling.
#
# The trust anchor is joined rather than indexed, because more than one entry is
# how a change of anchor is served: both are presented while clients move
# across, and a client trusting only the first loses the cluster halfway
# through. Leave the argument out entirely for a cluster that serves none, which
# means its certificate chains to a publicly trusted root; an empty value is an
# authority that trusts nothing, which is not the same thing.
#
# The caller is the token the CBWS provider is already using, so the Kubernetes
# provider acts as the identity the rest of this configuration acts as. The
# cluster has to have `access { authentication = "true" }` for it to be
# accepted; without that the cluster has never heard of accounts.
data "cbws_accounts_access_token" "current" {}

provider "kubernetes" {
  host                   = data.cbws_k8s_cluster.platform.endpoint
  cluster_ca_certificate = join("", data.cbws_k8s_cluster.platform.certificate_authority)
  token                  = data.cbws_accounts_access_token.current.access_token
}
