provider "cbws" {
//  organization = "3f0c5a4e-7f1b-4c43-9a55-2d1d1f6f8b10"
}

resource "cbws_project" "project" {
  project = "my-project"
  display_name = "My project"
}
