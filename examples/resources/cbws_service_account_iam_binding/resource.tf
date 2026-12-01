resource "cbws_service_account" "deployer" {
  project    = "my-project"
  account_id = "deployer"
}

# Authoritative for one role on the account: this is the complete list of who
# may impersonate it. Anyone else holding the role loses it on the next apply.
resource "cbws_service_account_iam_binding" "impersonators" {
  service_account_id = cbws_service_account.deployer.name
  role               = "services/iam.cbws.xyz/roles/service-account-token-generate"
  description        = "Who may run as the deployer"

  members = [
    "group:platform@example.com",
    "user:someone@example.com",
  ]
}
