# Space-separated, and the resource carries the /globalPolicy suffix: without
# it this would import a binding on the service definition's policy, which is a
# different policy with a different reach.
terraform import cbws_service_management_service_global_iam_member.example "services/widgets.example.com/globalPolicy services/widgets.example.com/roles/widget-reader group:partners@example.com"
