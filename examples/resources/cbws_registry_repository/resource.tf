# The registry has to be enabled on the project before a repository can be
# created in it, and Terraform has no way to infer that ordering on its own.
resource "cbws_project_service" "registry" {
  project = "my-project"
  service = "registry.cbws.cloud"
}

resource "cbws_registry_repository" "releases" {
  project       = cbws_project_service.registry.project
  region        = "nl-ein"
  repository_id = "releases"
  description   = "Release images of the platform services"

  labels = {
    team = "platform"
  }

  depends_on = [cbws_project_service.registry]
}

# Where to push, for example nl-ein.registry.cbws.cloud/my-project/releases/app:1.0.
output "push_to" {
  value = "${cbws_registry_repository.releases.uri}/app:1.0"
}
