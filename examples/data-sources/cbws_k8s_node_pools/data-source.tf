data "cbws_k8s_node_pools" "all" {
  cluster = "projects/my-project/regions/nl-ein/clusters/some-cluster"
}

output "pool_sizes" {
  value = {
    for pool in data.cbws_k8s_node_pools.all.node_pools : pool.node_pool_id => pool.node_count
  }
}
