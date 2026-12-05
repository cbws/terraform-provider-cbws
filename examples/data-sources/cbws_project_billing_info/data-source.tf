# The account the project is billed against, inherited or its own.
data "cbws_project_billing_info" "example" {
  project = "my-project"
}

output "billed_against" {
  value = data.cbws_project_billing_info.example.billing_account
}
