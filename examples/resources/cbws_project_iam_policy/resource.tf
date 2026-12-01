# This declares the project's whole IAM policy. Every binding the project should
# have has to appear here: anything not listed is removed on the next apply, and
# destroying the resource removes all of them.
#
# Import the project's existing policy first, so that the first apply shows what
# it is about to take away.
resource "cbws_project_iam_policy" "example" {
  project = "my-project"

  binding {
    role        = "roles/owner"
    description = "The people who administer this project"
    members = [
      "user:someone@example.com",
      "group:platform@example.com",
    ]
  }

  binding {
    role    = "roles/tech-support"
    members = ["group:tech@example.com"]
  }
}

# A role may be bound more than once, which is how two groups can hold it for
# different documented reasons. Only this resource can express that: a resource
# that manages a single role or a single member has to address one binding, and
# refuses a policy where the role names more than one.
resource "cbws_project_iam_policy" "with_duplicate_role" {
  project = "my-other-project"

  binding {
    role        = "services/compute.cbws.cloud/roles/image-user"
    description = "Allow the build pipeline to boot from the shared images"
    members     = ["serviceAccount:builder@my-other-project.iam-sa.cbws.xyz"]
  }

  binding {
    role        = "services/compute.cbws.cloud/roles/image-user"
    description = "Temporary access for the migration, remove after 2026-12-01"
    members     = ["user:someone@example.com"]
  }
}
