# The whole catalogue of one zone, smallest first, so a configuration can pick
# a size instead of hardcoding one.
data "cbws_compute_machine_types" "available" {
  zone = "nl-ein-1"
}

# What is on offer, as a table the operator can read from the plan.
output "sizes" {
  value = {
    for machine_type in data.cbws_compute_machine_types.available.machine_types :
    machine_type.type => "${machine_type.cpu} vCPU / ${machine_type.memory_mb} MB / ${machine_type.ephemeral_disk_gb} GB"
  }
}

# Picking by shape rather than by name. The list is ordered by ascending CPU
# count, so the first match is the smallest type that fits.
locals {
  big_enough = [
    for machine_type in data.cbws_compute_machine_types.available.machine_types :
    machine_type.name
    if machine_type.cpu >= 8 && machine_type.memory_mb >= 16384
  ]
}

resource "cbws_compute_machine" "worker" {
  machine_id = "worker-01"
  type       = local.big_enough[0]
  image      = "projects/undercloud/images/ubuntu-2404-lts"
}
