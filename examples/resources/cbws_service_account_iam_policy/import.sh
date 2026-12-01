# A service account's policy is imported by the account's own resource name,
# because the policy is an attribute of the account rather than a resource with
# a name of its own.
terraform import cbws_service_account_iam_policy.example projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz
