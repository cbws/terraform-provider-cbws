resource "cbws_vpc_vpc" "shared" {
  vpc_id = "shared"
}

# One principal, one role, on the VPC and therefore on every private network in
# it. Nothing is claimed about anyone else holding the role, so several of these
# can manage it independently.
resource "cbws_vpc_vpc_iam_member" "hypervisors" {
  vpc_id = cbws_vpc_vpc.shared.vpc_id
  role   = "services/vpc.cbws.cloud/roles/hypervisor"
  member = "group:platform@example.com"
}
