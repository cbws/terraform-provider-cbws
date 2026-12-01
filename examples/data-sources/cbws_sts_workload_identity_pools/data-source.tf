# Every pool of a project, excluding the ones that have been deleted.
data "cbws_sts_workload_identity_pools" "all" {
  project = "my-project"
}

output "pool_names" {
  value = [for pool in data.cbws_sts_workload_identity_pools.all.pools : pool.name]
}
