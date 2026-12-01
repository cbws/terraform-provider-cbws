resource "cbws_vpc_vpc" "shared" {
  vpc_id = "shared"
}

# The whole policy of the VPC, and so of every private network in it. This
# replaces whatever the VPC's policy says today, including bindings made outside
# Terraform, so import it and confirm an empty plan before changing anything.
resource "cbws_vpc_vpc_iam_policy" "shared" {
  vpc_id = cbws_vpc_vpc.shared.vpc_id

  binding {
    role    = "services/vpc.cbws.cloud/roles/hypervisor"
    members = ["group:platform@example.com"]
  }

  binding {
    role        = "services/vpc.cbws.cloud/roles/port-admin"
    description = "Runtimes that may put ports on this VPC's segments"
    members     = ["serviceAccount:service-compute@compute.agent.cbws.cloud"]
  }
}
