# Authoritative for one role: this is the complete list of who holds
# services/compute.cbws.cloud/roles/image-user on the project. Anyone else
# holding it loses it on the next apply, and the description is overwritten too.
#
# Use this when the role is meant to have one owner in the configuration. Use
# cbws_project_iam_member instead when several places grant the same role.
#
# A role is written as `roles/{role}` when the platform defines it, and as
# `services/{service}/roles/{role}` when a service offers it.
resource "cbws_project_iam_binding" "image_users" {
  project     = "my-project"
  role        = "services/compute.cbws.cloud/roles/image-user"
  description = "The teams allowed to build machines from shared images"

  members = [
    "group:platform@example.com",
    "user:someone@example.com",
  ]
}

# Other roles on the same project are untouched, so this can sit alongside a
# member grant for a different role.
resource "cbws_project_iam_member" "tech_support" {
  project = "my-project"
  role    = "roles/tech-support"
  member  = "group:tech@example.com"
}
