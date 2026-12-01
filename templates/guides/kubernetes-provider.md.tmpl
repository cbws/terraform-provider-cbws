---
page_title: "Connecting the Kubernetes provider to a CBWS cluster"
subcategory: ""
description: |-
  How to point the hashicorp/kubernetes provider at a cbws_k8s_cluster, what the credential should be, and why the cluster usually has to be built by a separate apply.
---

# Connecting the Kubernetes provider to a CBWS cluster

Pointing a Kubernetes client at a CBWS cluster takes three things: where the API
server is, what verifies it, and who is calling. The first two come off the
cluster; the third is a credential plugin rather than anything this provider
reads.

```terraform
data "cbws_k8s_cluster" "platform" {
  project    = "my-project"
  region     = "nl-ein"
  cluster_id = "some-cluster"
}

data "cbws_accounts_access_token" "current" {}

provider "kubernetes" {
  host                   = data.cbws_k8s_cluster.platform.endpoint
  cluster_ca_certificate = join("", data.cbws_k8s_cluster.platform.certificate_authority)
  token                  = data.cbws_accounts_access_token.current.access_token
}
```

The token is the one the CBWS provider is already authenticating with, so the
Kubernetes provider reaches the cluster as the identity the rest of the
configuration is acting as, with no second credential lookup to keep in step and
nothing to install alongside OpenTofu.

## The trust anchor is a bundle

`certificate_authority` is a list, and every entry is joined rather than the
first one taken. More than one is how a change of trust anchor is served: the
old and the new anchor are presented together while clients move across, so a
client trusting only the first loses the cluster halfway through the rotation.

The list is empty for a cluster whose API server presents a certificate that
chains to a publicly trusted root. Leave `cluster_ca_certificate` out entirely
for such a cluster rather than passing the empty string, and the client falls
back to the system roots the way it would for any other HTTPS endpoint. An empty
authority is not the same as an absent one: it is an authority that trusts
nothing.

## What a token in the graph costs

Two things follow from the credential being a value rather than a subprocess,
and both have a remedy.

It is **written to state**, like any other data source result, so the state file
holds a working credential until the token expires. State holding this should be
treated as holding a credential.

It is **read when the plan is made and spent when the plan is applied**. Where
those are separate steps, which is any pipeline running `tofu plan -out` and
applying the saved plan later, the token can lapse in between.

Nothing in the configuration closes that gap. The data source is read while the
plan is being made and its value is baked into the saved plan, so a later apply
uses the token as it was, however long it sat. An assertion cannot help either:
`check` blocks report a failed assertion as a warning and the apply proceeds
anyway, and a `precondition` is evaluated against the same plan-time value. The
honest answer where plan and apply are separated is the credential plugin
below, which is read at neither point but at the moment the credential is used.

`expires_at` is still worth exporting, as something to look at when a run is
rejected and the reason is not obvious.

## The alternative: a credential plugin

Where neither is acceptable, the Kubernetes provider will run a credential
plugin instead, and nothing is read into the graph at all:

```terraform
provider "kubernetes" {
  host                   = data.cbws_k8s_cluster.platform.endpoint
  cluster_ca_certificate = join("", data.cbws_k8s_cluster.platform.certificate_authority)

  exec {
    api_version = "client.authentication.k8s.io/v1"
    command     = "cbws"
    args        = ["accounts", "access-token", "--format", "exec-credential"]
  }
}
```

The client runs the plugin when it needs a credential and the plugin answers
with an expiry, so nothing is stored and nothing goes stale. This is the same
shape `cbws k8s clusters get-kubeconfig` writes into a kubeconfig, so a
configuration built this way and a kubeconfig written by the CLI reach the
cluster as the same principal.

What it needs in return is `cbws` on the `PATH` of whatever runs OpenTofu, which
is not something you control on a hosted runner, and an environment that
resolves an identity: the plugin authenticates as whoever that environment
names, so `CBWS_CREDENTIALS` selects a service account key here exactly as it
does for the CLI.

## The cluster has to admit platform identities

None of this works unless the cluster accepts them:

```terraform
resource "cbws_k8s_cluster" "example" {
  cluster_id = "some-cluster"
  region     = "nl-ein"

  access {
    authentication = "true"
    role_bindings  = "true"
  }
}
```

With `authentication` off, the cluster has never heard of accounts and the token
the plugin returns is refused, whatever the kubeconfig says. What the principal
may do once it is in is an IAM binding on the cluster, and `role_bindings`
decides whether CBWS binds the resulting groups to the built-in roles or the
cluster binds them itself. See `cbws_k8s_cluster` for what each setting costs.

## Build the cluster in a different apply

The example above reads the cluster with a data source rather than creating it,
and that is not incidental.

A provider's configuration has to be resolvable when the plan is made. A cluster
created in the same run has no endpoint and no trust anchor until it exists, so
those values are unknown at plan time and the Kubernetes provider cannot be
configured from them. OpenTofu reports this as a provider configuration that
depends on values that cannot be determined until apply, and no amount of
`depends_on` fixes it, because the problem is when the value is known rather
than what order things happen in.

Split the two. One root module creates the cluster and its node pools; another
reads the cluster with `cbws_k8s_cluster` and manages what runs inside it. That
also matches how the two change: a cluster is built rarely and what runs on it
changes constantly, and a single state holding both makes every workload change
wait behind a plan that has to refresh the cluster.

## Reaching the nodes

`cbws_k8s_nodes` lists nodes without a Kubernetes client at all, which is worth
knowing when the question is why the cluster is not answering. A node carries
what the cluster reports about it, so a pool that will not converge can be
diagnosed from the same configuration that built it:

```terraform
data "cbws_k8s_nodes" "all" {
  cluster = data.cbws_k8s_cluster.platform.name
}

output "unready_nodes" {
  value = {
    for node in data.cbws_k8s_nodes.all.nodes :
    node.name => one(node.node_status).message
    if length(node.node_status) > 0 && !one(node.node_status).ready
  }
}
```

Leaving `node_pool_id` out lists every pool in the cluster, which is how to find
an unready node without working out which pool holds it first.
