package main

import (
	"github.com/hashicorp/terraform-plugin-sdk/plugin"

	"github.com/cbws/terraform-provider-cloudbear/cloudbear"
)

func main() {
	plugin.Serve(&plugin.ServeOpts{
		ProviderFunc: cloudbear.Provider})
}
