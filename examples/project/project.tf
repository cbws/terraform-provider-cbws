provider "cloudbear" {
//  organization = "908e6132-1eb9-11ea-939b-9c81b2f6bed2"
}

resource "cloudbear_project" "project" {
  name = "marlinc-test"
  display_name = "Marlinc test project"
}
