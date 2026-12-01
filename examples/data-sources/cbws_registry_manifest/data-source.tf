# Pinning a deployment to the image a tag points at now. The workload runs
# `uri`, which carries the digest, so when `v1.4` is pushed again the next plan
# shows the new digest instead of the change reaching the workload unreviewed.
data "cbws_registry_manifest" "api" {
  project       = "my-project"
  region        = "nl-ein"
  repository_id = "releases"
  image         = "api"
  reference     = "v1.4"
}

output "api_image" {
  # For example nl-ein.registry.cbws.cloud/my-project/releases/api@sha256:39e9...4819
  value = data.cbws_registry_manifest.api.uri
}
