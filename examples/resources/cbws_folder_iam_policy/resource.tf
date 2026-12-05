resource "cbws_folder" "engineering" {
  display_name = "Engineering"
}

# Authoritative for the whole policy: every binding on the folder not listed
# here is removed on the next apply.
resource "cbws_folder_iam_policy" "engineering" {
  folder = cbws_folder.engineering.name

  binding {
    role    = "roles/owner"
    members = ["group:platform@example.com"]
  }

  binding {
    role    = "roles/viewer"
    members = ["group:engineering@example.com"]
  }
}
