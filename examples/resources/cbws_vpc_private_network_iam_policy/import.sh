# A private network's policy is imported by the network's own resource name,
# because the policy is an attribute of the network rather than a resource with
# a name of its own.
terraform import cbws_vpc_private_network_iam_policy.example projects/my-project/vpcs/default/privateNetworks/internet
