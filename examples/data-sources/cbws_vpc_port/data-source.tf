data "cbws_vpc_port" "app" {
  project = "my-project"
  port_id = "app-1"
}

output "app_address" {
  value = data.cbws_vpc_port.app.ipv4_address
}

output "app_owner" {
  description = "Empty while the port is reserved and unused."
  value       = data.cbws_vpc_port.app.owner
}
