# Read a project's policy to inspect it, or to assert on it.
data "cbws_project_iam_policy" "current" {
  project = "my-project"
}

output "who_owns_the_project" {
  value = one([
    for binding in data.cbws_project_iam_policy.current.binding :
    binding.members if binding.role == "roles/owner"
  ])
}

# Do not do this. It looks like a way to keep the existing bindings while adding
# one, and it is a read-modify-write whose window is the whole gap between plan
# and apply: anything that changes the policy in between is silently discarded.
#
#   resource "cbws_project_iam_policy" "wrong" {
#     project = "my-project"
#     dynamic "binding" {
#       for_each = data.cbws_project_iam_policy.current.binding
#       ...
#     }
#   }
#
# Use cbws_project_iam_member or cbws_project_iam_binding, which merge inside a
# single apply and are protected by the policy etag, or declare every binding
# you intend to keep.
