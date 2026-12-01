data "cbws_registry_manifests" "api" {
  project       = "my-project"
  region        = "nl-ein"
  repository_id = "releases"
  image         = "api"
}

# The tags of every manifest pushed to the image, the newest push first.
output "api_tags" {
  value = [for m in data.cbws_registry_manifests.api.manifests : m.tags[*].name]
}
