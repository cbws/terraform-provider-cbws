# A member grant is imported by its project, role and member, separated by
# spaces. A resource name cannot be used here: the role contains slashes and the
# member contains a colon and an at sign, so a space is the only delimiter none
# of the three parts can contain.
terraform import cbws_project_iam_member.example "projects/my-project roles/owner user:someone@example.com"
