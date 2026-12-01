resource "cbws_project" "example" {
  project = "my-project"
}

# Enable each service the configuration needs. Resources belonging to a service
# should depend on its enablement, so Terraform orders them correctly.
resource "cbws_project_service" "compute" {
  project = cbws_project.example.project
  service = "compute.cbws.cloud"
}

resource "cbws_project_service" "iam" {
  project = cbws_project.example.project
  service = "iam.cbws.cloud"
}
