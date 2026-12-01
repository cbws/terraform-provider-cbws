resource "cbws_vpc_vpc" "shared" {
  vpc_id = "shared"
}

# Authoritative for this one role on the VPC: exactly these members hold it, and
# anyone else who held it loses it. Every other role on the VPC's policy is left
# alone. The grant reaches every private network in the VPC.
resource "cbws_vpc_vpc_iam_binding" "hypervisors" {
  vpc_id      = cbws_vpc_vpc.shared.vpc_id
  role        = "services/vpc.cbws.cloud/roles/hypervisor"
  description = "Teams allowed to read the shared VPC's objects"

  members = [
    "group:platform@example.com",
    "group:network@example.com",
  ]
}
