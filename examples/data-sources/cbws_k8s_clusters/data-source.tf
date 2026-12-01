# Every cluster of a project, across every region.
data "cbws_k8s_clusters" "all" {
  project = "my-project"
}

# One region only.
data "cbws_k8s_clusters" "nl_ein" {
  project = "my-project"
  region  = "nl-ein"
}

output "cluster_names" {
  value = [for cluster in data.cbws_k8s_clusters.all.clusters : cluster.name]
}
