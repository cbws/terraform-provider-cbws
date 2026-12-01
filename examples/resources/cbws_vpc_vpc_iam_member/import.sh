# A member grant is imported by the VPC's resource name, the role and the
# member, separated by spaces. A space is the only delimiter none of the three
# parts can contain: the role has slashes and the member a colon and an at sign.
terraform import cbws_vpc_vpc_iam_member.example "projects/my-project/vpcs/shared services/vpc.cbws.cloud/roles/hypervisor group:platform@example.com"
