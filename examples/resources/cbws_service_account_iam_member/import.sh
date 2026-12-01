# Space-separated, for the same reason the project one is: the role contains
# slashes and the member contains a colon and an at sign.
terraform import cbws_service_account_iam_member.example "projects/my-project/serviceAccounts/deployer@my-project.iam-sa.cbws.xyz services/iam.cbws.xyz/roles/service-account-token-generate group:platform@example.com"
