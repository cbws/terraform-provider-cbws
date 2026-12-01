# A binding is imported by its project and role, separated by a space. A
# resource name cannot be used here, because the role itself contains slashes.
terraform import cbws_project_iam_binding.example "projects/my-project services/compute.cbws.cloud/roles/image-user"
