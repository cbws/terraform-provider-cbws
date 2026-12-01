# The token the provider is already authenticating with, so another provider
# reaches CBWS as the identity this configuration is running as.
data "cbws_accounts_access_token" "current" {}

data "cbws_k8s_cluster" "platform" {
  project    = "my-project"
  region     = "nl-ein"
  cluster_id = "some-cluster"
}

provider "kubernetes" {
  host                   = data.cbws_k8s_cluster.platform.endpoint
  cluster_ca_certificate = join("", data.cbws_k8s_cluster.platform.certificate_authority)
  token                  = data.cbws_accounts_access_token.current.access_token
}

# Request the token with particular scopes rather than the provider's.
#
# This needs credentials the token can be reissued from: the provider
# configured with `credentials`, or a service account key found by the default
# lookup. A literal `access_token`, a CLI login and the metadata service all
# hand over tokens rather than the key behind them, and are refused, because
# reissuing from the same key is what keeps the scoped token the same principal
# the provider authenticates as.
data "cbws_accounts_access_token" "identified" {
  scopes = ["openid", "groups"]
}

# When the token stops being accepted, or empty for a credential that reports no
# expiry. Worth having in front of you when a run is rejected and the reason is
# not obvious; it is not a guard, because a saved plan carries the token as it
# was read and no assertion here is re-evaluated at apply time.
output "token_expires_at" {
  value = data.cbws_accounts_access_token.current.expires_at
}
