# VPCs are imported by their resource name. Use this to adopt a VPC that
# already exists -- the "default" VPC in particular is usually not one
# Terraform created.
terraform import cbws_vpc_vpc.example projects/my-project/vpcs/default
