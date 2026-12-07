resource "cbws_project_service" "compute" {
  project = "my-project"
  service = "compute.cbws.cloud"
}

resource "cbws_service_account" "web" {
  project    = "my-project"
  account_id = "web-server"
}

resource "cbws_compute_machine" "example" {
  machine_id = "web-server-01"

  # The type also picks the zone the machine runs in.
  type  = "zones/nl-ein-1/types/g2.1"
  image = "projects/undercloud/images/ubuntu-2404-lts"

  # Defaults to machine_id when unset.
  hostname = "web-01"

  # Installed for the image's default user on first boot. Neither this nor
  # userdata is ever read back from the platform.
  ssh_keys = [trimspace(file("~/.ssh/id_ed25519.pub"))]

  # Software on the machine gets access tokens for this account from the
  # metadata service.
  service_account = cbws_service_account.web.email

  # The platform changes the service account only on a stopped machine. This
  # lets Terraform stop the machine for that change and start it again.
  allow_stopping_for_update = true

  # Creation is a long-running operation, so the apply blocks until the platform
  # reports the machine built. Raise this for bare metal types.
  timeouts {
    create = "20m"
    delete = "15m"
  }

  # Compute has to be enabled on the project first.
  depends_on = [cbws_project_service.compute]
}

output "address" {
  value = cbws_compute_machine.example.address
}

# Empty when the machine's network has no IPv6 subnet.
output "ipv6_address" {
  value = cbws_compute_machine.example.ipv6_address
}