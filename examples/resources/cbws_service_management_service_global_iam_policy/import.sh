# The global policy's resource name. Importing is not optional housekeeping
# here: it is how an existing hand-made policy is taken over without an apply
# rewriting it first.
terraform import cbws_service_management_service_global_iam_policy.example "services/widgets.example.com/globalPolicy"
