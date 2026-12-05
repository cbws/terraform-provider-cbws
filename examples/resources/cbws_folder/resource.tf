resource "cbws_folder" "engineering" {
  display_name = "Engineering"
}

resource "cbws_folder" "playground" {
  display_name = "Playground"
  parent       = cbws_folder.engineering.name
}

resource "cbws_project" "example" {
  project      = "my-project"
  display_name = "My project"
  parent       = cbws_folder.playground.name
}
