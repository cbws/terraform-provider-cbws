# Node pools are imported by their resource name. The collection identifier is
# camelCase, which is how the API spells it.
terraform import cbws_k8s_node_pool.workers projects/my-project/regions/nl-ein/clusters/some-cluster/nodePools/workers
