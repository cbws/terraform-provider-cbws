resource "cbws_vpc_private_network" "internet" {
  private_network_id = "internet"
  zone               = "nl-ein-1"
}

# The whole policy of this segment. It replaces whatever the network's policy
# says today, including bindings made outside Terraform, and it says nothing
# about the VPC above it, whose bindings the network inherits anyway.
resource "cbws_vpc_private_network_iam_policy" "internet" {
  private_network_id = cbws_vpc_private_network.internet.private_network_id

  binding {
    role        = "services/vpc.cbws.cloud/roles/port-admin"
    description = "Projects allowed onto the shared internet segment"
    members     = ["group:tenant@example.com"]
  }
}
