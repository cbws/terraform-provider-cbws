# An image written as a literal is checked by nothing until apply, and its
# project segment is not the project the machine is built in: the platform's
# images live in a project of their own. Reading the image resolves the name at
# plan time and puts that project somewhere a reader can see it.
data "cbws_compute_image" "ubuntu" {
  project = "undercloud"
  image   = "ubuntu-2404-lts"
}

data "cbws_compute_machine_type" "workers" {
  zone = "nl-ein-1"
  type = "g4.16"
}

resource "cbws_compute_machine" "worker" {
  machine_id = "worker-01"
  type       = data.cbws_compute_machine_type.workers.name
  image      = data.cbws_compute_image.ubuntu.name
}

# The full resource name works too, and then the project and the short name come
# back split out of it.
data "cbws_compute_image" "by_name" {
  name = "projects/undercloud/images/debian-13"
}

output "debian_project" {
  value = data.cbws_compute_image.by_name.project
}
