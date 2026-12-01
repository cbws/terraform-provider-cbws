# Every provider of a pool, excluding the ones that have been deleted.
data "cbws_sts_workload_identity_pool_providers" "all" {
  pool = "projects/my-project/workloadIdentityPools/ci"
}

output "provider_ids" {
  value = [for provider in data.cbws_sts_workload_identity_pool_providers.all.providers : provider.provider_id]
}
