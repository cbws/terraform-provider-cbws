# A project's policy is imported by the project's own resource name, because the
# policy is an attribute of the project rather than a resource with a name of
# its own.
terraform import cbws_project_iam_policy.example projects/my-project
