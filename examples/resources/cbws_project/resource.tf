resource "cbws_project" "example" {
  project      = "my-project"
  display_name = "My project"
}

# Services must be enabled before their resources can be created in a project.
resource "cbws_project_service" "compute" {
  project = cbws_project.example.project
  service = "compute.cbws.cloud"
}
