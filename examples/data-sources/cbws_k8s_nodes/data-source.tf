# Every node in the cluster, whichever pool holds it. Leaving `node_pool_id` out
# is how a configuration asks which node is unready without working out which
# pool holds it first; naming a pool narrows the listing to that pool.
data "cbws_k8s_nodes" "all" {
  cluster = "projects/my-project/regions/nl-ein/clusters/some-cluster"
}

# The nodes that have stopped accepting workloads, with the cluster's own
# account of why. A node that reported nothing carries an empty `node_status`,
# so the list is filtered on that before the status is read.
output "unready_nodes" {
  value = {
    for node in data.cbws_k8s_nodes.all.nodes :
    node.name => one(node.node_status).message
    if length(node.node_status) > 0 && !one(node.node_status).ready
  }
}
