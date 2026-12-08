resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# Authoritative for this one role across every resource the service owns, in
# every consumer's project: exactly these members hold it and anyone else who
# held it loses it. Every other role in the global policy is left alone.
resource "cbws_service_management_service_global_iam_binding" "readers" {
  service     = cbws_service_management_service.widgets.service_name
  role        = "services/widgets.example.com/roles/widget-reader"
  description = "Partners who may read every widget"

  members = [
    "group:partners@example.com",
    "serviceAccount:indexer@my-project.iam-sa.cbws.xyz",
  ]
}

# Most global policies on the platform predate the API that writes them and were
# inserted by hand, so the safe way to take one over is to import it and confirm
# an empty plan first. An apply adopts the existing binding and corrects it to
# match this configuration in the same step, which means a member missing from
# the list above is revoked for every consumer without a separate plan to
# approve.
