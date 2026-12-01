# Service accounts are imported by their resource name, which uses the email
# address as the final segment.
terraform import cbws_service_account.ci projects/my-project/serviceAccounts/ci-deployer@my-project.iam-sa.cbws.xyz
