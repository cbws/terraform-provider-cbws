data "cbws_billing_account" "main" {
  billing_account_id = "0b6f0c4e-1d2a-4b3c-8d4e-5f6a7b8c9d0e"
}

output "billing_account" {
  value = data.cbws_billing_account.main.display_name
}
