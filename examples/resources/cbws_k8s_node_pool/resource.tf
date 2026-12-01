resource "cbws_k8s_cluster" "example" {
  region     = "nl-ein"
  cluster_id = "some-cluster"
}

# Look the machine size up rather than writing its resource name out. The
# reference resolves at plan time, so a size that does not exist in the zone
# fails the plan instead of the apply, and the zone stops being a substring
# somebody has to notice is load-bearing: it has to be a zone of the cluster's
# region, and a type offered in one zone need not exist in another.
data "cbws_compute_machine_type" "general" {
  zone = "nl-ein-1"
  type = "g4.16"
}

data "cbws_compute_machine_type" "large" {
  zone = "nl-ein-1"
  type = "g4.32"
}

# A fixed-size pool.
resource "cbws_k8s_node_pool" "workers" {
  cluster      = cbws_k8s_cluster.example.id
  node_pool_id = "workers"
  machine_type = data.cbws_compute_machine_type.general.name
  node_count   = 3
}

# A pool whose size follows demand. `node_count` is ignored while autoscaling is
# enabled, so it is left out here. A minimum of zero is a real setting rather
# than an omission: it lets the pool cost nothing while it is idle.
resource "cbws_k8s_node_pool" "burst" {
  cluster      = cbws_k8s_cluster.example.id
  node_pool_id = "burst"
  machine_type = data.cbws_compute_machine_type.large.name

  autoscaling {
    enabled        = true
    min_node_count = 0
    max_node_count = 10
  }
}

# A pool held back from the cluster's version. Leaving `version` out is what
# makes a pool follow the cluster and move when it is upgraded, so naming the
# cluster's current number here is not the same thing: it pins the pool to that
# number and it stays there. Nodes may trail the control plane by at most three
# minor versions and may never lead it.
resource "cbws_k8s_node_pool" "pinned" {
  cluster      = cbws_k8s_cluster.example.id
  node_pool_id = "pinned"
  machine_type = data.cbws_compute_machine_type.general.name
  node_count   = 2
  version      = "1.30.11"
}
