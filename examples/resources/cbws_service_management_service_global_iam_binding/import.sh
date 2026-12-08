# Space-separated, because the role contains slashes. Note the /globalPolicy
# suffix: this is the global policy, not the service definition's.
terraform import cbws_service_management_service_global_iam_binding.example "services/widgets.example.com/globalPolicy services/widgets.example.com/roles/widget-reader"
