# Read a node by the name kubectl shows, without knowing which pool holds it.
# A node name is the name the node carries inside the cluster, so a cluster
# holds one node by that name however its pools are arranged.
data "cbws_k8s_node" "unready" {
  cluster = "projects/my-project/regions/nl-ein/clusters/some-cluster"
  node_id = "some-cluster-workers-9j5pg-dwbmk"
}

# The pool the node was found in, which is the answer the wildcard read came
# back with rather than something the configuration had to supply.
output "node_pool" {
  value = data.cbws_k8s_node.unready.node_pool_id
}

# Whether the node is accepting workloads, and why not. This is the node's own
# answer rather than an inference from `state`: a node can be STATE_ACTIVE and
# refusing work, which is what a pod that will not schedule usually means.
output "why_the_node_is_not_working" {
  value = one(data.cbws_k8s_node.unready.node_status).message
}
