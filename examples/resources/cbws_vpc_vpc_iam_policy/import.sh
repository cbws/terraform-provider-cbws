# A VPC's policy is imported by the VPC's own resource name, because the policy
# is an attribute of the VPC rather than a resource with a name of its own.
terraform import cbws_vpc_vpc_iam_policy.example projects/my-project/vpcs/shared
