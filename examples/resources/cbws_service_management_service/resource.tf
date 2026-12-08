# Registering a service says it exists on the platform, who produces it, and
# what enabling it entails. It does not enable it anywhere: that is
# cbws_project_service, on the consumer's side.
resource "cbws_service_management_service" "widgets" {
  service_name     = "widgets.example.com"
  title            = "Widgets service"
  producer_project = "my-project"

  # Unlike the title, this leaves Service Management: resource accounting
  # renders it into the usage document a customer sees. Declaring it here is
  # what keeps that prose reviewable rather than something set by hand.
  description = "Provision and manage widgets for your workloads."

  # A label for consumers and documentation, INTERNAL when left out. It does
  # not decide who may enable the service; the IAM policy below does.
  launch_stage = "PREVIEW"

  # The agent is one setting in two fields. Consumers who enable this service
  # get an account named service-{consumer}@widgets.agent.cbws.cloud, granted
  # this role on their project, so the service can act there.
  service_agent_role         = "widget-agent"
  service_agent_domain_label = "widgets"

  # Enabling this service enables these first. A set, because the graph is
  # unordered.
  dependencies = ["vpc.cbws.cloud"]
}

# The definition is also the resource its IAM policy hangs off, which is how a
# producer delegates its own service.
resource "cbws_service_management_service_iam_member" "consumers" {
  service = cbws_service_management_service.widgets.service_name
  role    = "services/servicemanagement.cbws.xyz/roles/service-consumer"
  member  = "group:platform@example.com"
}

# What a consumer does with all of the above.
resource "cbws_project_service" "widgets" {
  project = "some-other-project"
  service = cbws_service_management_service.widgets.service_name
}
