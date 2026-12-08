resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# A service has two policies, and these two resources look alike while reaching
# very different things.

# This one is the definition policy: who may administer the registry entry and
# bind the service into a project. It reaches one resource.
resource "cbws_service_management_service_iam_member" "consumers" {
  service = cbws_service_management_service.widgets.service_name
  role    = "services/servicemanagement.cbws.xyz/roles/service-consumer"
  member  = "group:platform@example.com"
}

# This one is the global policy. The binding is inherited by every widget this
# service owns, in every customer's project, so it is how a producer publishes
# something once instead of writing a binding per resource. A mistake here is
# visible to every consumer of the service at once.
resource "cbws_service_management_service_global_iam_member" "readers" {
  service = cbws_service_management_service.widgets.service_name
  role    = "services/widgets.example.com/roles/widget-reader"
  member  = "group:partners@example.com"
}

# Granting the same role to allUsers would publish the service's resources to
# everyone, and the API refuses it unless the caller holds
# Service/exposePublicly on services/servicemanagement.cbws.xyz, which the
# service-publisher role grants. That check is the API's, so a configuration
# without the grant plans clean and fails at apply.
