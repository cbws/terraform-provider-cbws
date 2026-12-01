provider "cbws" {
  # Both can come from the environment instead: CBWS_ORG and CBWS_PROJECT.
  organization = "908e6132-1eb9-11ea-939b-9c81b2f6bed2"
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

  iam_endpoint           = "iam.cbws.dev:443"
  service_usage_endpoint = "dns:///serviceusage.cbws.dev:443"
}
