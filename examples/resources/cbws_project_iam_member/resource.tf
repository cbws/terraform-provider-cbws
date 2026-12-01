# The tier to reach for by default. It says one thing, "this principal holds
# this role", and says nothing about anybody else, so several of these can
# manage the same role from different modules without fighting.
#
# A role is written as `roles/{role}` when the platform defines it, and as
# `services/{service}/roles/{role}` when a service offers it.
resource "cbws_project_iam_member" "platform_team" {
  project = "my-project"
  role    = "roles/owner"
  member  = "group:platform@example.com"
}

# A service account created elsewhere in the configuration is referenced by the
# email the platform derived for it.
resource "cbws_service_account" "deployer" {
  project    = "my-project"
  account_id = "deployer"
}

resource "cbws_project_iam_member" "deployer" {
  project = "my-project"
  role    = "services/compute.cbws.cloud/roles/image-user"
  member  = "serviceAccount:${cbws_service_account.deployer.email}"
}

# Destroying this removes only this member from the role. If it was the last
# member, the binding goes with it, because the API rejects a binding that
# nobody holds.
