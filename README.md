# terraform-provider-cbws

A Terraform and OpenTofu provider for the CBWS public cloud. It talks to the CBWS APIs over gRPC
through the [CBWS Go SDK](https://github.com/cbws/go-sdk), `go.cbws.cloud/sdk`.

This repository is published from CBWS's internal repository on every release. Changes are made
there, so pull requests here cannot be merged directly; open an issue instead.

## What it manages

Folders, projects and the services enabled on them, billing accounts and which account a project or
folder is billed against, service accounts and their keys, virtual machines,
subnets, Kubernetes node pools, container registry repositories, and workload identity pools and
their providers. VPCs, private networks and Kubernetes clusters cannot be created through the API,
so they are imported and then managed from here.

A type that carries an IAM policy also carries the three tiers `_iam_policy`, `_iam_binding` and
`_iam_member`. Data sources read what a configuration cannot declare, such as images, machine types,
Kubernetes nodes and registry manifests.

The reference for every resource and data source is in [`docs/`](docs/), and an example of each is
in [`examples/`](examples/).

## Using it

Credentials follow the CBWS SDK's own resolution order, so anything that works for `cbws-cli` works
here. Note that `CBWS_CREDENTIALS` holds the **path** to a service account key file, not the key
itself.

```hcl
provider "cbws" {
  # organization = "..."   # or CBWS_ORG
  # project      = "..."   # or CBWS_PROJECT
}

resource "cbws_project" "example" {
  project      = "my-project"
  display_name = "My project"
}
```

The provider arguments are described in [`docs/index.md`](docs/index.md).

## Building

```bash
make build       # gofmt check, then go install
go test ./...    # unit tests, no network
```

Acceptance tests create and destroy real CBWS resources in the project that `CBWS_PROJECT` names:

```bash
TF_ACC=1 go test ./cbws/ -run '^TestAccProject_' -v -timeout 30m
```

They need `CBWS_CREDENTIALS` and `CBWS_PROJECT`, and some need `CBWS_ORG`.

## License

[Mozilla Public License 2.0](LICENSE).
