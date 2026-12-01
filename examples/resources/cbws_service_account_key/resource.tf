resource "cbws_service_account" "ci" {
  account_id = "ci-deployer"
}

resource "cbws_service_account_key" "ci" {
  service_account = cbws_service_account.ci.email
}

# private_key is only returned when the key is created, so it lives in Terraform
# state and cannot be read back from the API. Anything holding this state is
# holding a credential.
output "credentials" {
  value     = cbws_service_account_key.ci.private_key
  sensitive = true
}

# Rotation: nothing about a key can change in place, so change a keeper to force
# a new one. Combine with time_rotating to rotate on a schedule.
resource "time_rotating" "quarterly" {
  rotation_days = 90
}

resource "cbws_service_account_key" "rotated" {
  service_account = cbws_service_account.ci.email

  keepers = {
    rotated_at = time_rotating.quarterly.rotation_rfc3339
  }
}
