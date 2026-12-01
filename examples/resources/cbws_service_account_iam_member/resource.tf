resource "cbws_service_account" "deployer" {
  project    = "my-project"
  account_id = "deployer"
}

# This grants a person rights over the account: the account is the resource
# here, not the identity. Generating an access token for it is impersonation,
# which is how someone runs as the automation to reproduce what it sees.
resource "cbws_service_account_iam_member" "impersonators" {
  service_account_id = cbws_service_account.deployer.name
  role               = "services/iam.cbws.xyz/roles/service-account-token-generate"
  member             = "group:platform@example.com"
}

# The other direction, granting the account a role on something, is a resource
# of whatever that something is. Here the account appears as a member string
# rather than as the target.
resource "cbws_project_iam_member" "deployer_can_use_images" {
  project = "my-project"
  role    = "services/compute.cbws.cloud/roles/image-user"
  member  = "serviceAccount:${cbws_service_account.deployer.email}"
}
