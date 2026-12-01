resource "cbws_sts_workload_identity_pool" "ci" {
  project      = "my-project"
  pool_id      = "ci"
  display_name = "CI pipelines"
}
