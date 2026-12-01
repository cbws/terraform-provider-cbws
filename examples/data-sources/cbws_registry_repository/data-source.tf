# Reading a repository this configuration does not manage, so that the plan
# fails if it is missing and its image prefix can be passed on.
data "cbws_registry_repository" "releases" {
  project       = "my-project"
  region        = "nl-ein"
  repository_id = "releases"
}

output "image" {
  value = "${data.cbws_registry_repository.releases.uri}/app:1.0"
}
