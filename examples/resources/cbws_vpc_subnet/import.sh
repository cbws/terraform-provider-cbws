# Subnets are imported by their resource name, which includes the VPC and the private network.
terraform import cbws_vpc_subnet.example projects/my-project/vpcs/default/privateNetworks/nl-ein-1/subnets/app
