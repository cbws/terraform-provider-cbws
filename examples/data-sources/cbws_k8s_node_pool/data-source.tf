data "cbws_k8s_node_pool" "workers" {
  cluster      = "projects/my-project/regions/nl-ein/clusters/some-cluster"
  node_pool_id = "workers"
}

output "worker_machine_type" {
  value = data.cbws_k8s_node_pool.workers.machine_type
}
