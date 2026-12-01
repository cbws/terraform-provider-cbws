data "cbws_registry_image" "api" {
  project       = "my-project"
  region        = "nl-ein"
  repository_id = "releases"
  image         = "api"
}

output "api_manifests" {
  value = data.cbws_registry_image.api.manifest_count
}
