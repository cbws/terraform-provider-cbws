resource "cbws_billing_account" "engineering" {
  display_name = "Engineering"
}

resource "cbws_folder" "engineering" {
  display_name = "Engineering"
}

# Every project in the folder, and in folders under it, is billed against the
# account unless it sets its own.
resource "cbws_folder_billing_info" "engineering" {
  folder          = cbws_folder.engineering.name
  billing_account = cbws_billing_account.engineering.name
}
