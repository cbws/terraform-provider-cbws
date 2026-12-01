# The project a configuration is operating in, without naming it a second time.
# With no arguments the data source reads the provider's own `project`, which is
# the difference between this and the compute data sources: an image belongs to
# whichever project published it, but the ambient project is exactly what the
# provider argument names.
data "cbws_project" "current" {}

output "organization" {
  # Only reachable by reading the project. A configuration that hardcodes
  # "projects/{project}" has no way to ask which organization owns it.
  value = data.cbws_project.current.organization
}

# A project another root module built, or one that predates Terraform, named
# explicitly. Nothing here manages it: the read fails the plan if the project is
# not there, or if this caller may not see it, rather than proposing to create
# one.
data "cbws_project" "shared" {
  project = "shared-services"
}

# Enabling a service on a project the configuration does not own is the common
# reason to look one up: the resource needs the short name, and taking it from
# the data source is what ties the two together.
resource "cbws_project_service" "compute" {
  project = data.cbws_project.shared.project
  service = "compute.cbws.cloud"
}

output "shared_unique_id" {
  value = data.cbws_project.shared.unique_id
}
