# A binding is imported by its folder and role, separated by a space, because
# the role itself contains slashes.
terraform import cbws_folder_iam_binding.example "folders/7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f roles/viewer"
