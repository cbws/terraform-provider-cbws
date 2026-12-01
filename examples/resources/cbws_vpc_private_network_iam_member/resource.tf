resource "cbws_vpc_private_network" "internet" {
  private_network_id = "internet"
  zone               = "nl-ein-1"
}

# One principal, one role, on this segment alone. Granting attach is what lets
# another project put its machines on a network this project owns.
resource "cbws_vpc_private_network_iam_member" "tenant" {
  private_network_id = cbws_vpc_private_network.internet.private_network_id
  role               = "services/vpc.cbws.cloud/roles/port-admin"
  member             = "group:tenant@example.com"
}
