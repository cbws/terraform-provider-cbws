---
page_title: "Running the provider with workload identity"
subcategory: ""
description: |-
  How to let a GitLab CI job or a Kubernetes workload run the provider as a service account, with a token from its own platform instead of a service account key.
---

# Running the provider with workload identity

A workload that runs outside CBWS can use the provider without a service
account key. The workload gives a token from its own platform to CBWS STS. A
workload identity pool provider verifies that token. IAM then issues an access
token for a service account that the workload can impersonate.

You do the setup in two parts:

1. Apply a configuration that creates the pool, the provider, the service
   account and the grants. Use a credential that you already have for this part.
2. Give the workload an external account configuration. The CBWS provider
   reads that configuration in place of a key.

The external account configuration does not contain a secret. It tells the
provider where to read the workload's token and which service account to
impersonate.

## Create the trust

This example trusts GitLab CI jobs on the `main` branch of one GitLab project.

```terraform
data "cbws_project" "ci" {
  project = "my-project"
}

resource "cbws_sts_workload_identity_pool" "ci" {
  project      = data.cbws_project.ci.project
  pool_id      = "ci"
  display_name = "CI pipelines"
}

resource "cbws_sts_workload_identity_pool_provider" "gitlab" {
  pool        = cbws_sts_workload_identity_pool.ci.id
  provider_id = "gitlab"

  issuer_uri = "https://gitlab.example.com"

  attribute_mapping {
    subject = "assertion.sub"
    attributes = {
      project_path = "assertion.project_path"
      ref          = "assertion.ref"
    }
  }

  attribute_condition = "assertion.project_path == 'my-group/infrastructure' && assertion.ref_protected == 'true'"
}

resource "cbws_service_account" "deployer" {
  project    = data.cbws_project.ci.project
  account_id = "deployer"
}

# The subject is what the attribute mapping gives. For a GitLab ID token, that
# is the sub claim.
locals {
  gitlab_subject = "project_path:my-group/infrastructure:ref_type:branch:ref:main"
}

resource "cbws_service_account_iam_member" "ci_impersonates_deployer" {
  service_account_id = cbws_service_account.deployer.name
  role               = "services/iam.cbws.xyz/roles/service-account-token-generate"
  member = join("", [
    "federated:sts.cbws.cloud/projects/${data.cbws_project.ci.unique_id}",
    "/workloadIdentityPools/${cbws_sts_workload_identity_pool.ci.pool_id}",
    "/subject/${local.gitlab_subject}",
  ])
}

# Give the service account the roles that the pipeline needs.
resource "cbws_project_iam_member" "deployer_can_use_images" {
  project = data.cbws_project.ci.project
  role    = "services/compute.cbws.cloud/roles/image-user"
  member  = "serviceAccount:${cbws_service_account.deployer.email}"
}

output "external_account" {
  value = jsonencode({
    type                          = "external_account"
    audience                      = cbws_sts_workload_identity_pool_provider.gitlab.name
    subject_token_type            = "urn:ietf:params:oauth:token-type:jwt"
    service_account_impersonation = cbws_service_account.deployer.name
    credential_source = {
      file = "/tmp/cbws-id-token"
    }
  })
}
```

### Name the project by its UUID in a federated member

A federated member names the project by its UUID, not by its short name. Use
`unique_id` from `cbws_project` to make the member.

Do not use the `name` of the pool to make the member. That name contains the
short name of the project. IAM accepts a member with the short name, but that
member does not match a workload.

### Match the subject exactly

The member must contain the subject that the attribute mapping gives. A
different branch, tag or project gives a different subject, and IAM does not
match it. Add one member for each subject that can impersonate the account.

The `attribute_condition` on the pool provider controls which tokens STS
accepts. A condition on the binding can only make the member more strict.

### Let STS find the signing keys

When you do not set `jwks_json`, STS gets the signing keys of the issuer
through OpenID Connect discovery. It reads the `jwks_uri` of the issuer from
`issuer_uri`. Thus STS uses the new keys when the issuer replaces its keys.
The issuer must be reachable from the internet.

Set `jwks_json` only when STS cannot get the keys, for example for a
Kubernetes cluster that has a private API server. STS then does not look for
new keys. When the issuer replaces its keys, you must update `jwks_json`.

## Run the provider in GitLab CI

Put the `external_account` output in the repository, for example as
`.cbws/external-account.json`. Then request an ID token in the job and write it
to the file that `credential_source` names:

```yaml
plan:
  id_tokens:
    CBWS_ID_TOKEN:
      aud: projects/my-project/workloadIdentityPools/ci/providers/gitlab
  variables:
    CBWS_CREDENTIALS: $CI_PROJECT_DIR/.cbws/external-account.json
    CBWS_PROJECT: my-project
  script:
    - printf '%s' "$CBWS_ID_TOKEN" > /tmp/cbws-id-token
    - tofu init
    - tofu plan
```

Set `aud` to an audience that the pool provider accepts. When
`allowed_audiences` is not set, the provider accepts its own resource name.

The provider block does not need a credential. `CBWS_CREDENTIALS` gives the
path of the configuration:

```terraform
provider "cbws" {}
```

You can also set `credentials` in the provider block to the path or to the
JSON itself.

## Run the provider in Kubernetes

Use a projected service account token as the subject token. Set the token
audience to an audience that the pool provider accepts. Then set
`credential_source.file` to the path of the projected token. The kubelet
replaces the token before it expires, and the provider reads the file again for
each exchange.

Set `issuer_uri` to the service account issuer of the cluster. When the API
server of the cluster is private, STS cannot get its keys. Then set `jwks_json`
to the output of `kubectl get --raw /openid/v1/jwks`.

## Other token sources

The `credential_source` can also be one of these:

- `{"url": "https://...", "headers": {"Name": "value"}}`: the provider reads
  the token with a GET request.
- `{"executable": {"command": "/path/to/command arg"}}`: the provider runs the
  command and reads the token from its standard output. The provider runs a
  command only when `CBWS_EXTERNAL_ACCOUNT_ALLOW_EXECUTABLES=1` is set.

Each source can have a `format`. With `{"type": "json",
"subject_token_field_name": "value"}`, the token is the string in that field of
a JSON object.

## Use the STS token directly

When you do not set `service_account_impersonation`, the provider uses the
token from STS. Only IAM accepts that token, so other CBWS calls fail. Set
`service_account_impersonation` to run the provider.

## Token lifetime

A token from STS is valid for 10 minutes. When a token expires, the provider
reads the workload's token again and gets a new token. Thus a long apply
continues, but only while the workload's own token is valid.
