resource "cbws_project_service" "iam" {
  project = "my-project"
  service = "iam.cbws.cloud"
}

resource "cbws_service_account" "ci" {
  account_id   = "ci-deployer"
  display_name = "CI deployment account"

  depends_on = [cbws_project_service.iam]
}

# The email address is what an IAM policy binding refers to.
output "ci_member" {
  value = "serviceAccount:${cbws_service_account.ci.email}"
}
