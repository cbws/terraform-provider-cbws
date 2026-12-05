# Every billing account of the provider's organization.
data "cbws_billing_accounts" "all" {}

output "billing_accounts" {
  value = { for a in data.cbws_billing_accounts.all.billing_accounts : a.name => a.display_name }
}
