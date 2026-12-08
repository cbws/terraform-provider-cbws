resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# Authoritative for this one role: exactly these members hold it, and anyone
# else who held it loses it. Every other role on the service's policy is left
# alone, including the service-controller binding the service's own account
# needs.
resource "cbws_service_management_service_iam_binding" "consumers" {
  service     = cbws_service_management_service.widgets.service_name
  role        = "services/servicemanagement.cbws.xyz/roles/service-consumer"
  description = "Teams allowed to enable the widgets service"

  members = [
    "group:platform@example.com",
    "group:data@example.com",
  ]
}
