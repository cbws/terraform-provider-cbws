# The service definition's resource name: the policy is not an object of its
# own, so it is identified by what it belongs to.
terraform import cbws_service_management_service_iam_policy.example "services/widgets.example.com"
