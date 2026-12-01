resource "cbws_project_service" "k8s" {
  project = "my-project"
  service = "k8s.cbws.cloud"
}

# A cluster cannot be created through the API, so an existing one is imported
# and managed from here. Destroying the resource only forgets the cluster.
import {
  to = cbws_k8s_cluster.example
  id = "projects/my-project/regions/nl-ein/clusters/some-cluster"
}

resource "cbws_k8s_cluster" "example" {
  project    = cbws_project_service.k8s.project
  region     = "nl-ein"
  cluster_id = "some-cluster"

  # Leaving `version` out lets the platform choose one and report it back.
  # Kubernetes cannot be downgraded and upgrades one minor version at a time, so
  # a configuration that skips a minor version is refused: reach a further
  # version with one apply per minor version.
  version = "1.31.4"

  # How the programs that run the cluster behave. Naming the block makes it
  # authoritative: a setting it leaves out is one the cluster does not name, so
  # it runs the platform's default for its Kubernetes version and moves when
  # that default does. Leaving the whole block out leaves the cluster's settings
  # alone, which is what a cluster whose autoscaler an operator tunes wants.
  control_plane {
    cluster_autoscaler {
      # Wait longer before giving capacity back, and measure utilization
      # against the workloads rather than the DaemonSets that follow them.
      scale_down_unneeded_time      = "20m"
      ignore_daemonsets_utilization = "true"
    }
  }

  # Which control plane logs are copied into the project's logs, where they are
  # read with the logging API like any other log and billed the same way. This
  # is deliberately not a control plane setting: changing it does not replace
  # the control plane, and leaving it out collects nothing. The components
  # differ by orders of magnitude in how much they say, so naming one is a
  # decision about cost as much as about visibility.
  control_plane_logging = [
    "COMPONENT_KUBE_APISERVER",
    "COMPONENT_CLUSTER_AUTOSCALER",
  ]

  # Who may sign in with their platform identity and what they may do once they
  # are in. A principal arrives carrying the Kubernetes groups their IAM
  # bindings on this cluster earn them, and role_bindings decides whether CBWS
  # binds those groups to the built-in roles or the cluster binds them itself.
  access {
    authentication = "true"
    role_bindings  = "true"
  }

  depends_on = [cbws_project_service.k8s]
}

data "cbws_compute_machine_type" "workers" {
  zone = "nl-ein-1"
  type = "g4.16"
}

# A cluster has no workers of its own. Nodes come from node pools attached to
# it, which have their own lifecycle: a pool can be provisioning while the
# cluster around it serves.
resource "cbws_k8s_node_pool" "workers" {
  cluster      = cbws_k8s_cluster.example.id
  node_pool_id = "workers"
  machine_type = data.cbws_compute_machine_type.workers.name
  node_count   = 3
}
