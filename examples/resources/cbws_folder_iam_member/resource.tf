resource "cbws_folder" "engineering" {
  display_name = "Engineering"
}

# Every folder and project inside the folder inherits the grant.
resource "cbws_folder_iam_member" "platform_team" {
  folder = cbws_folder.engineering.name
  role   = "roles/developer"
  member = "group:platform@example.com"
}
