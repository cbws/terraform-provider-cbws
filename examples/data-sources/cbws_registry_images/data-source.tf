data "cbws_registry_images" "releases" {
  project       = "my-project"
  region        = "nl-ein"
  repository_id = "releases"
}

output "images" {
  value = data.cbws_registry_images.releases.images[*].uri
}
