resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# Authoritative for the whole policy: what is written here is what the service's
# policy becomes, and anything not listed is removed.
#
# Mind the second binding. A service's own account holds service-controller on
# the service, which is how the service is allowed to serve requests for it.
# Leaving it out of this resource takes that away on the first apply.
resource "cbws_service_management_service_iam_policy" "widgets" {
  service = cbws_service_management_service.widgets.service_name

  binding {
    role        = "services/servicemanagement.cbws.xyz/roles/service-consumer"
    description = "Teams allowed to enable the widgets service"
    members     = ["group:platform@example.com"]
  }

  binding {
    role        = "services/servicemanagement.cbws.xyz/roles/service-controller"
    description = "Allow the widgets service account to serve the widgets service"
    members     = ["serviceAccount:widgets@my-project.iam-sa.cbws.xyz"]
  }

  # Opening the service to everyone is one word, and the one word the API
  # refuses without a second permission. Replacing the members above with
  # ["allUsers"] needs Service/exposePublicly on
  # services/servicemanagement.cbws.xyz, which the service-publisher role
  # grants. The check is the API's, so a configuration without that grant plans
  # clean and fails at apply.
}
