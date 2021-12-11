package main

import (
	"github.com/cbws/terraform-provider-cloudbear/cloudbear"
	"github.com/hashicorp/terraform-plugin-sdk/plugin"
)

func main() {
	plugin.Serve(&plugin.ServeOpts{
		ProviderFunc: cloudbear.Provider})
}
