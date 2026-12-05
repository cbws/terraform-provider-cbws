data "cbws_billing_accounts" "all" {}

resource "cbws_project_billing_info" "example" {
  project         = "my-project"
  billing_account = data.cbws_billing_accounts.all.billing_accounts[0].name
}
