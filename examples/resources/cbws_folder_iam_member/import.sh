# A member grant is imported by its folder, role and member, separated by
# spaces, because the role and the member contain slashes and colons.
terraform import cbws_folder_iam_member.example "folders/7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f roles/developer group:platform@example.com"
