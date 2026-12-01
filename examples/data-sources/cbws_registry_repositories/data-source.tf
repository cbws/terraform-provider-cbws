# Every repository of the project, in every region.
data "cbws_registry_repositories" "all" {
  project = "my-project"
}

output "repositories" {
  value = { for r in data.cbws_registry_repositories.all.repositories : r.name => r.uri }
}
