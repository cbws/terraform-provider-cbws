resource "cbws_billing_account" "engineering" {
  display_name = "Engineering"
}

# Bill one project against the account. Projects without their own billing
# info are billed against their folder's or their organization's account.
resource "cbws_project_billing_info" "example" {
  project         = "my-project"
  billing_account = cbws_billing_account.engineering.name
}
