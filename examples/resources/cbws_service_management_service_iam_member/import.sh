# Space-separated, because the role contains slashes and the member contains a
# colon and an at sign, so no other delimiter parses back apart.
terraform import cbws_service_management_service_iam_member.example "services/widgets.example.com services/servicemanagement.cbws.xyz/roles/service-consumer group:platform@example.com"
