# The account's resource name and the role, separated by a space.
terraform import cbws_service_account_iam_binding.example "projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz services/iam.cbws.xyz/roles/service-account-token-generate"
