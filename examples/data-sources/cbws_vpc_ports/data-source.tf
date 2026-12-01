# Every port the project holds, whatever network each is on.
data "cbws_vpc_ports" "mine" {
  project = "my-project"
}

# Every port on a network, including ports other projects hold.
data "cbws_vpc_ports" "on_network" {
  private_network = "projects/my-project/vpcs/default/privateNetworks/nl-ein-1"
}

output "unattached_ports" {
  description = "Ports reserved but not attached to anything."
  value       = [for port in data.cbws_vpc_ports.mine.ports : port.name if port.owner == ""]
}
