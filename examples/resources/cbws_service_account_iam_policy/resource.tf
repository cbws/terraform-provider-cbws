resource "cbws_service_account" "deployer" {
  project    = "my-project"
  account_id = "deployer"
}

# The account's whole policy: everyone with any role over the account itself.
# Anything not listed here is removed on the next apply, and destroying this
# removes all of it.
resource "cbws_service_account_iam_policy" "deployer" {
  service_account_id = cbws_service_account.deployer.name

  binding {
    role        = "services/iam.cbws.xyz/roles/service-account-token-generate"
    description = "Who may run as the deployer"
    members     = ["group:platform@example.com"]
  }

  binding {
    role        = "services/iam.cbws.xyz/roles/service-account-policy-admin"
    description = "Who may change who runs as the deployer"
    members     = ["group:security@example.com"]
  }
}
