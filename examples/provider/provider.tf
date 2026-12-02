provider "cbws" {
  # Both can come from the environment instead: CBWS_ORG and CBWS_PROJECT.
  organization = "3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10"
  project      = "my-project"
}

# Running as a service account from a GitLab CI job or a Kubernetes workload,
# without a key. The file is an external account configuration that names a
# workload identity pool provider and the account to impersonate; the
# workload identity guide shows how to create both.
provider "cbws" {
  alias = "ci"

  credentials = "${path.root}/.cbws/external-account.json"
}

# Targeting an environment other than production. Each value is a gRPC target,
# so the scheme matters: without one, the passthrough resolver is used and any
# service config published in DNS is ignored, while a dns:/// target applies it.
provider "cbws" {
  alias = "staging"

  iam_endpoint           = "iam.staging.example.com:443"
  service_usage_endpoint = "dns:///serviceusage.staging.example.com:443"
}
