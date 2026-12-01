# Which of these does the caller hold on the project? Useful for failing early
# with a clear message rather than partway through an apply.
#
# Permissions are written as references here, {service}/{Type}/{action}. That is
# not the same spelling as a permission's resource name,
# services/compute.cbws.cloud/permissions/Machine.create, which is what a role
# lists and what cbws_iam_permission takes.
data "cbws_project_iam_allowed_permissions" "preflight" {
  project = "my-project"

  permissions = [
    "compute.cbws.cloud/Machine/create",
    "compute.cbws.cloud/Machine/delete",
  ]
}

resource "cbws_compute_machine" "example" {
  project    = "my-project"
  machine_id = "web-001"
  type       = "zones/nl-ein-1/types/g2.1"
  image      = "projects/undercloud/images/ubuntu-2404-lts"

  lifecycle {
    precondition {
      condition = contains(
        data.cbws_project_iam_allowed_permissions.preflight.allowed,
        "compute.cbws.cloud/Machine/create",
      )
      error_message = "These credentials cannot create machines in my-project."
    }
  }
}

# Ask only about permissions the service checks against the project itself.
#
# compute.cbws.cloud/Image/use is the counterexample worth knowing: compute
# checks it against the image, and images usually live in another project, so
# asking about it here comes back absent even for a principal who can use the
# image. The answer would be a confident no to a question nobody asked.

# If the permission is also looked up as a resource, the reference attribute
# converts between the two spellings so neither has to be written by hand.
data "cbws_iam_permission" "machine_create" {
  name = "services/compute.cbws.cloud/permissions/Machine.create"
}

data "cbws_project_iam_allowed_permissions" "checked" {
  project     = "my-project"
  permissions = [data.cbws_iam_permission.machine_create.reference]
}

# The answer is about whoever is running Terraform, not about the project, so
# two operators can see different results. Keep it in preconditions and outputs,
# and out of anything that decides what gets created.
