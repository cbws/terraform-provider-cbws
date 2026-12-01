resource "cbws_project_service" "vpc" {
  project = "my-project"
  service = "vpc.cbws.cloud"
}

resource "cbws_vpc_vpc" "example" {
  project    = cbws_project_service.vpc.project
  vpc_id     = "default"
  depends_on = [cbws_project_service.vpc]
}

# A subnet can only be created under a private network that carries a zone.
# Private networks created before zone became a stored attribute do not, so
# keeping the private network in the same configuration is the reliable way to
# have one that does.
resource "cbws_vpc_private_network" "example" {
  project            = cbws_vpc_vpc.example.project
  vpc                = cbws_vpc_vpc.example.vpc_id
  private_network_id = "nl-ein-1"
  zone               = "nl-ein-1"
}

# The CIDR is yours to choose. It is refused if it overlaps a subnet the VPC
# already has, and the gateway is derived from it rather than configured: always
# the first usable address, so this one gets 10.240.0.1.
resource "cbws_vpc_subnet" "example" {
  project         = cbws_vpc_private_network.example.project
  vpc             = cbws_vpc_private_network.example.vpc
  private_network = cbws_vpc_private_network.example.private_network_id
  subnet_id       = "app"
  prefix          = "10.240.0.0/24"
}

# IPv6 works the same way, and the rule for the gateway does not change: this
# one gets 2001:db8:1::1.
resource "cbws_vpc_subnet" "example_v6" {
  project         = cbws_vpc_private_network.example.project
  vpc             = cbws_vpc_private_network.example.vpc
  private_network = cbws_vpc_private_network.example.private_network_id
  subnet_id       = "app-v6"
  prefix          = "2001:db8:1::/64"
}

output "app_gateway" {
  description = "Derived by the platform, not configured."
  value       = cbws_vpc_subnet.example.gateway
}
