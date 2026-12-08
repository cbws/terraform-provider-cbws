resource "cbws_service_management_service" "widgets" {
  service_name = "widgets.example.com"
  title        = "Widgets service"
}

# The default tier. It says this group may bind the service into a project, and
# says nothing about who else may, so several of these can manage the same role
# independently.
resource "cbws_service_management_service_iam_member" "consumers" {
  service = cbws_service_management_service.widgets.service_name
  role    = "services/servicemanagement.cbws.xyz/roles/service-consumer"
  member  = "group:platform@example.com"
}

# Note which policy this is. It belongs to the service definition and says who
# may do things to the service. What the service's own account may do elsewhere
# is a binding on that elsewhere, with the account as the member.
resource "cbws_project_iam_member" "widgets_agent_reads_images" {
  project = "some-other-project"
  role    = "services/compute.cbws.cloud/roles/image-user"
  member  = "serviceAccount:service-some-other-project@widgets.agent.cbws.cloud"
}
