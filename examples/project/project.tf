provider "cbws" {
//  organization = "908e6132-1eb9-11ea-939b-9c81b2f6bed2"
}

resource "cbws_project" "project" {
  project = "marlinc-test"
  display_name = "Marlinc test project"
}
