# Reading a provider this configuration does not manage, so that its trust
# rules can be referred to elsewhere.
data "cbws_sts_workload_identity_pool_provider" "gitlab" {
  pool        = "projects/my-project/workloadIdentityPools/ci"
  provider_id = "gitlab"
}

output "issuer" {
  value = data.cbws_sts_workload_identity_pool_provider.gitlab.issuer_uri
}
