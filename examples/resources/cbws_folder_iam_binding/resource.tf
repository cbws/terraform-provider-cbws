resource "cbws_folder" "engineering" {
  display_name = "Engineering"
}

# Authoritative for one role: anybody else holding roles/viewer on the folder
# loses it on the next apply.
resource "cbws_folder_iam_binding" "viewers" {
  folder = cbws_folder.engineering.name
  role   = "roles/viewer"
  members = [
    "group:engineering@example.com",
  ]
}
