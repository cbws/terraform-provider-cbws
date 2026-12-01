resource "cbws_project_service" "vpc" {
  project = "my-project"
  service = "vpc.cbws.cloud"
}

resource "cbws_vpc_vpc" "example" {
  project    = cbws_project_service.vpc.project
  vpc_id     = "default"
  depends_on = [cbws_project_service.vpc]
}

# Keeping the private network and its VPC in one configuration is what orders
# the teardown. The platform refuses to delete a VPC that still holds private
# networks, so without the dependency edge a `terraform destroy` fails on the
# VPC instead of tearing the pair down in order.
resource "cbws_vpc_private_network" "example" {
  project            = cbws_vpc_vpc.example.project
  vpc                = cbws_vpc_vpc.example.vpc_id
  private_network_id = "nl-ein-1"
  zone               = "nl-ein-1"
}

# `vpc` defaults to "default", so a configuration that only ever uses the
# default VPC can leave it out entirely. `zone` has no default and must always
# be given: a VPC spans zones and a private network does not, so there is no
# sensible value to assume.
resource "cbws_vpc_private_network" "implicit_default_vpc" {
  private_network_id = "nl-ein-2"
  zone               = "nl-ein-2"
  depends_on         = [cbws_vpc_vpc.example]
}
