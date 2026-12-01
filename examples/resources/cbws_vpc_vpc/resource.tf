# The VPC service has to be enabled on the project before a VPC can be created
# in it, and Terraform has no way to infer that ordering on its own.
resource "cbws_project_service" "vpc" {
  project = "my-project"
  service = "vpc.cbws.cloud"
}

resource "cbws_vpc_vpc" "example" {
  project = cbws_project_service.vpc.project
  vpc_id  = "default"

  # Without this the first apply races the enablement and fails with
  # CODE_SERVICE_NOT_ACTIVATED.
  depends_on = [cbws_project_service.vpc]
}
