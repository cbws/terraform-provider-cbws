# The whole platform catalogue, so a configuration can pick an image instead of
# hardcoding one. No project argument: with none given the service answers with
# its own catalogue, which is where the images a machine normally boots live.
data "cbws_compute_images" "available" {}

# What is on offer, as a list the operator can read from the plan.
output "images" {
  value = [for image in data.cbws_compute_images.available.images : image.image]
}

# Picking by naming convention rather than by full resource name. The service
# returns the catalogue ordered by name, so the last match of a versioned family
# is its newest member.
locals {
  ubuntu_lts = [
    for image in data.cbws_compute_images.available.images :
    image.name
    if startswith(image.image, "ubuntu-") && endswith(image.image, "-lts")
  ]
}

resource "cbws_compute_machine" "worker" {
  machine_id = "worker-01"
  type       = "zones/nl-ein-1/types/g4.16"
  image      = local.ubuntu_lts[length(local.ubuntu_lts) - 1]

  # Picking out of a list that the platform controls is worth stating an
  # expectation about, because an empty list fails with an index error that says
  # nothing about why.
  lifecycle {
    precondition {
      condition     = length(local.ubuntu_lts) > 0
      error_message = "the platform catalogue offers no Ubuntu LTS image"
    }
  }
}

# A project publishing its own images is listed by naming it. That needs list
# access to the project, which the unqualified read above does not.
data "cbws_compute_images" "mine" {
  project = "my-project"
}
