resource "cbws_vpc_private_network" "internet" {
  private_network_id = "internet"
  zone               = "nl-ein-1"
}

# Authoritative for this one role on this one segment: exactly these members
# hold it here, and what the VPC above grants is inherited on top and is not
# declared by this resource.
resource "cbws_vpc_private_network_iam_binding" "tenants" {
  private_network_id = cbws_vpc_private_network.internet.private_network_id
  role               = "services/vpc.cbws.cloud/roles/port-admin"
  description        = "Projects allowed onto the shared internet segment"

  members = [
    "group:tenant@example.com",
    "group:platform@example.com",
  ]
}
