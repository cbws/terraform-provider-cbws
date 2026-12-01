# Reading a pool this configuration does not manage, so that a provider can be
# attached to it and the plan fails if it is missing.
data "cbws_sts_workload_identity_pool" "ci" {
  project = "my-project"
  pool_id = "ci"
}

output "pool_state" {
  value = data.cbws_sts_workload_identity_pool.ci.state
}
