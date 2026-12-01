# Enablements are imported by their resource name. Use this to adopt a service
# that is already enabled on a project, so the plan reflects reality instead of
# reporting a create for something that already exists.
terraform import cbws_project_service.compute projects/my-project/services/compute.cbws.cloud