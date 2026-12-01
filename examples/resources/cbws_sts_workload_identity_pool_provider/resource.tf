resource "cbws_sts_workload_identity_pool" "ci" {
  project      = "my-project"
  pool_id      = "ci"
  display_name = "CI pipelines"
}

# The JWKS has to be supplied up front: the provider does not discover it from
# the issuer, so it has to be kept current by hand when the issuer rotates its
# signing keys.
resource "cbws_sts_workload_identity_pool_provider" "gitlab" {
  pool        = cbws_sts_workload_identity_pool.ci.id
  provider_id = "gitlab"

  issuer_uri = "https://gitlab.com"
  jwks_json  = file("${path.module}/gitlab-jwks.json")

  attribute_mapping {
    subject      = "assertion.sub"
    display_name = "assertion.user_login"
    attributes = {
      project_path = "assertion.project_path"
      ref          = "assertion.ref"
    }
  }

  # Only accept tokens minted for a protected branch or tag pipeline on one
  # project.
  attribute_condition = "assertion.project_path == 'my-group/my-project' && assertion.ref_protected == 'true'"
}
