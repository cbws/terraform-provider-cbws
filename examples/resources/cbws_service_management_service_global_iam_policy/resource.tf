resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# Authoritative for the service's whole global policy: what is written here is
# what every resource the service owns inherits, in every consumer's project,
# and anything not listed is removed from every one of them.
#
# Adopt before you edit. These policies predate the API that writes them, so
# most existing ones were made by hand and nothing in the state knows what they
# say. Import first, confirm an empty plan, and make any correction as a
# separate change; an apply on its own adopts the policy and rewrites it to
# match this configuration in one step, with no plan showing what it removed.
resource "cbws_service_management_service_global_iam_policy" "widgets" {
  service = cbws_service_management_service.widgets.service_name

  binding {
    role        = "services/widgets.example.com/roles/widget-reader"
    description = "Partners who may read every widget"
    members     = ["group:partners@example.com"]
  }

  binding {
    role        = "services/widgets.example.com/roles/widget-admin"
    description = "The team that operates the widgets service"
    members     = ["group:platform@example.com"]
  }
}
