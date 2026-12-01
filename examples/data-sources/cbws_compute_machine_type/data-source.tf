# A machine type written as a literal is checked by nothing until apply, hides
# the fact that the zone segment decides where the machine runs, and says
# nothing about how big the machine is. Reading it answers all three.
data "cbws_compute_machine_type" "workers" {
  zone = "nl-ein-1"
  type = "g4.16"
}

resource "cbws_compute_machine" "worker" {
  machine_id = "worker-01"
  type       = data.cbws_compute_machine_type.workers.name
  image      = "projects/undercloud/images/ubuntu-2404-lts"

  # stock_status is reported but never acted on by the provider: it changes
  # outside any apply, so a data source that refused an out-of-stock type would
  # break a configuration that is only reading state, and a plan that branched
  # on it would not be reproducible. A configuration that wants the check can
  # make it itself, where it is visible.
  lifecycle {
    precondition {
      condition     = data.cbws_compute_machine_type.workers.stock_status != "STOCK_STATUS_OUT_OF_STOCK"
      error_message = "${data.cbws_compute_machine_type.workers.name} is out of stock"
    }
  }
}

output "worker_size" {
  value = format(
    "%d vCPU, %d MB RAM, %d GB disk",
    data.cbws_compute_machine_type.workers.cpu,
    data.cbws_compute_machine_type.workers.memory_mb,
    data.cbws_compute_machine_type.workers.ephemeral_disk_gb,
  )
}

# The full resource name works too, and then the zone and the type come back
# split out of it.
data "cbws_compute_machine_type" "by_name" {
  name = "zones/nl-ein-1/types/g2.1"
}
