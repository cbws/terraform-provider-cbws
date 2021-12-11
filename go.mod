module github.com/cbws/terraform-provider-cloudbear

go 1.14

require (
	github.com/aws/aws-sdk-go v1.30.12
	github.com/cbws/go-cbws v0.0.6-0.20200813214523-c18fa999df4a
	github.com/cbws/go-cbws-grpc v0.3.4
	github.com/cbws/go-pagination v0.0.1
	github.com/dnaeon/go-vcr v1.0.1
	github.com/hashicorp/errwrap v1.0.0
	github.com/hashicorp/go-cleanhttp v0.5.1
	github.com/hashicorp/go-getter v1.4.2-0.20200106182914-9813cbd4eb02 // indirect
	github.com/hashicorp/go-plugin v1.3.0 // indirect
	github.com/hashicorp/hcl/v2 v2.3.0 // indirect
	github.com/hashicorp/terraform-config-inspect v0.0.0-20191212124732-c6ae6269b9d7 // indirect
	github.com/hashicorp/terraform-plugin-sdk v1.15.0
	golang.org/x/oauth2 v0.0.0-20200107190931-bf48bf16ab8d
	google.golang.org/grpc v1.31.1
)

replace github.com/cbws/go-cbws => ../go-cbws
