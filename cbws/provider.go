package cbws

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"os"
	"time"

	cbwsoauth "go.cbws.cloud/sdk/oauth2"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/cbws/terraform-provider-cbws/version"
)

// Provider returns a terraform.ResourceProvider.
func Provider() *schema.Provider {
	provider := &schema.Provider{
		Schema: map[string]*schema.Schema{
			"credentials": {
				Type:     schema.TypeString,
				Optional: true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{
					"CBWS_CREDENTIALS",
				}, nil),
				ValidateFunc: validateCredentials,
				Description: "Path to a service account key file, or the key JSON itself. " +
					"Either can instead be an external account configuration (`\"type\": " +
					"\"external_account\"`), which exchanges a token from another platform, such " +
					"as a GitLab CI ID token, for one through a workload identity pool provider. " +
					"Defaults to $CBWS_CREDENTIALS. When unset, the SDK's own resolution order " +
					"applies: $CLOUDBEAR_CREDENTIALS, then $CBWS_CREDENTIALS, then " +
					"~/.config/cbws/credentials.json, then the cbws-cli config, then the CBWS " +
					"metadata service.",
			},

			"access_token": {
				Type:     schema.TypeString,
				Optional: true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{
					// The name cbws-cli reads, as viper key access_token, and the
					// one the MCP server sets when it execs the CLI.
					"CBWS_ACCESS_TOKEN",
				}, nil),
				ConflictsWith: []string{"credentials"},
				Description: "A short-lived OAuth2 access token to use instead of credentials. " +
					"Defaults to $CBWS_ACCESS_TOKEN, the same variable cbws-cli reads. " +
					"Takes precedence over `credentials`.",
			},

			"project": {
				Type:     schema.TypeString,
				Optional: true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{
					"CBWS_PROJECT",
				}, nil),
				Description: "The project resources are created in, unless a resource sets its " +
					"own `project`. Defaults to $CBWS_PROJECT.",
			},

			// Regional resources only. Nothing else in the provider is
			// regional today, so this stays off the resources that have no
			// region rather than being threaded through them.
			"region": {
				Type:     schema.TypeString,
				Optional: true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{
					"CBWS_REGION",
				}, nil),
				Description: "The region regional resources are created in, unless a resource " +
					"sets its own `region`, for example `nl-ein`. Defaults to $CBWS_REGION.",
			},

			"organization": {
				Type:     schema.TypeString,
				Optional: true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{
					"CBWS_ORG",
				}, nil),
				Description: "The organization new projects are created under. Defaults to " +
					"$CBWS_ORG. Required by `cbws_project`, ignored otherwise.",
			},

			"scopes": {
				Type:        schema.TypeList,
				Optional:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "OAuth2 scopes to request. Defaults to an empty list, which lets the token source decide.",
			},

			"user_project_override": {
				Type:     schema.TypeBool,
				Optional: true,
				Description: "Accepted and ignored. Inherited from terraform-provider-google, " +
					"where it controls quota attribution; nothing reads it here. Defaults to false.",
			},

			"request_timeout": {
				Type:     schema.TypeString,
				Optional: true,
				Description: "Per-request timeout as a Go duration, for example \"30s\". " +
					"Defaults to 30s. This bounds a single API call, not a whole apply, and not a " +
					"long-running operation.",
			},

			// Per-service endpoint overrides, so a plan can target something
			// other than production. Named after the cbws-cli convention of a
			// --<area>-endpoint flag per area.
			//
			// The value is a gRPC target, handed verbatim to grpc.Dial by the
			// SDK, so the scheme is a behavioural choice and not decoration:
			// grpc.Dial defaults to the passthrough resolver, which never reads
			// the service config published as a _grpc_config TXT record, while a
			// dns:/// target uses the dns resolver, which does.
			//
			// Mind which default you are replacing. go-cbws already sets
			// dns:///compute.cbws.cloud:443 and dns:///projects.cbws.cloud:443,
			// and compute is the only CBWS service publishing such a record, so
			// overriding compute_endpoint with a bare host switches its retry
			// policy and deadlines off. The local clients in cbws/iam and
			// cbws/service_usage use bare hosts and lose nothing today, because
			// those services publish no record.
			// See docs/internal/local-development.md.
			"compute_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_COMPUTE_ENDPOINT"}, nil),
				Description: "Override the Compute service endpoint. This is a gRPC target, for example \"compute.example.com:443\" or \"dns:///compute.example.com:443\". Defaults to the SDK's own compute endpoint.",
			},

			"projects_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_PROJECTS_ENDPOINT"}, nil),
				Description: "Override the Projects service endpoint. This is a gRPC target, for example \"projects.example.com:443\" or \"dns:///projects.example.com:443\". Defaults to the SDK's own projects endpoint.",
			},

			"iam_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_IAM_ENDPOINT"}, nil),
				Description: "Override the IAM service endpoint. This is a gRPC target, for example \"iam.example.com:443\" or \"dns:///iam.example.com:443\". Defaults to iam.cbws.cloud:443.",
			},

			"service_usage_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_SERVICE_USAGE_ENDPOINT"}, nil),
				Description: "Override the Service Usage service endpoint. This is a gRPC target, for example \"serviceusage.example.com:443\" or \"dns:///serviceusage.example.com:443\". Defaults to serviceusage.cbws.cloud:443.",
			},

			// A separate override from service_usage_endpoint even though both
			// surfaces answer on one hostname in production, because they are
			// two deployments behind one gateway: the registration API is
			// routed by method service to its own backend, and a development
			// run reaches the two on different addresses.
			"service_management_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_SERVICE_MANAGEMENT_ENDPOINT"}, nil),
				Description: "Override the Service Management registration endpoint, which serves service definitions and their IAM policies. This is a gRPC target, for example \"servicemanagement.example.com:443\" or \"dns:///servicemanagement.example.com:443\". Defaults to servicemanagement.cbws.cloud:443.",
			},

			// go-cbws defaults this to dns:///vpc.cbws.cloud:443. The dns:///
			// prefix costs nothing to keep today, because vpc publishes no
			// _grpc_config TXT record, but it is the reason to write an override
			// as dns:///host:port rather than host:port: if the service ever
			// starts publishing one, a bare host silently opts out of it.
			"vpc_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_VPC_ENDPOINT"}, nil),
				Description: "Override the VPC service endpoint. This is a gRPC target, for example \"vpc.example.com:443\" or \"dns:///vpc.example.com:443\". Defaults to dns:///vpc.cbws.cloud:443.",
			},

			"k8s_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_K8S_ENDPOINT"}, nil),
				Description: "Override the Kubernetes service endpoint. This is a gRPC target, for example \"k8s.example.com:443\" or \"dns:///k8s.example.com:443\". Defaults to dns:///k8s.cbws.cloud:443.",
			},

			"registry_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_REGISTRY_ENDPOINT"}, nil),
				Description: "Override the container registry API endpoint. This is a gRPC target, for example \"registry.example.com:443\" or \"dns:///registry.example.com:443\". Defaults to dns:///registry.cbws.cloud:443. It does not move the Docker registry images are pushed to and pulled from.",
			},

			"sts_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_STS_ENDPOINT"}, nil),
				Description: "Override the security token service endpoint, which serves workload identity pools and providers. This is a gRPC target, for example \"sts.example.com:443\" or \"dns:///sts.example.com:443\". Defaults to dns:///sts.cbws.cloud:443.",
			},

			"billing_endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.MultiEnvDefaultFunc([]string{"CBWS_BILLING_ENDPOINT"}, nil),
				Description: "Override the billing service endpoint, which serves billing accounts and billing info. This is a gRPC target, for example \"billing.example.com:443\" or \"dns:///billing.example.com:443\". Defaults to dns:///billing.cbws.cloud:443.",
			},
		},

		DataSourcesMap: DataSourceMap(),

		ResourcesMap: ResourceMap(),
	}

	if internalBuild && internalProviderSchema != nil {
		for name, argument := range internalProviderSchema() {
			provider.Schema[name] = argument
		}
	}

	provider.ConfigureContextFunc = func(ctx context.Context, d *schema.ResourceData) (interface{}, diag.Diagnostics) {
		return providerConfigure(ctx, d, provider)
	}

	return provider
}

// Generated resources: 139
// Generated IAM resources: 57
// Total generated resources: 196
func ResourceMap() map[string]*schema.Resource {
	resourceMap, _ := ResourceMapWithErrors()
	return resourceMap
}

// The internal build's additions to the provider. provider_internal.go sets
// them; the published source leaves that file out, so there they stay nil and
// the provider is the public one.
var (
	internalResources      func() map[string]*schema.Resource
	internalDataSources    func() map[string]*schema.Resource
	internalProviderSchema func() map[string]*schema.Schema
)

// ResourceMapWithErrors holds the public resources, plus the internal ones when
// the provider is built with the `internal` tag.
func ResourceMapWithErrors() (map[string]*schema.Resource, error) {
	var internal map[string]*schema.Resource
	if internalBuild && internalResources != nil {
		internal = internalResources()
	}

	return mergeResourceMaps(
		internal,
		map[string]*schema.Resource{
			"cbws_billing_account":             resourceBillingAccount(),
			"cbws_compute_machine":             resourceComputeMachine(),
			"cbws_folder":                      resourceFolder(),
			"cbws_folder_billing_info":         resourceBillingInfo(folderBillingInfoParent()),
			"cbws_folder_iam_binding":          iamBindingResource(folderIAMParent()),
			"cbws_folder_iam_member":           iamMemberResource(folderIAMParent()),
			"cbws_folder_iam_policy":           resourceFolderIAMPolicy(),
			"cbws_project_billing_info":        resourceBillingInfo(projectBillingInfoParent()),
			"cbws_project":                     resourceProject(),
			"cbws_project_iam_binding":         iamBindingResource(projectIAMParent()),
			"cbws_project_iam_member":          iamMemberResource(projectIAMParent()),
			"cbws_project_iam_policy":          resourceProjectIAMPolicy(),
			"cbws_project_service":             resourceProjectService(),
			"cbws_service_account":             resourceServiceAccount(),
			"cbws_service_account_iam_binding": iamBindingResource(serviceAccountIAMParent()),
			"cbws_service_account_iam_member":  iamMemberResource(serviceAccountIAMParent()),
			"cbws_service_account_iam_policy":  resourceServiceAccountIAMPolicy(),
			"cbws_service_account_key":         resourceServiceAccountKey(),

			"cbws_k8s_cluster":   resourceK8sCluster(),
			"cbws_k8s_node_pool": resourceK8sNodePool(),

			"cbws_registry_repository": resourceRegistryRepository(),

			// The producer's side of Service Management: the definition of a
			// service and its config versions. Enabling a service on a project
			// is cbws_project_service.
			"cbws_service_management_service":        resourceServiceManagementService(),
			"cbws_service_management_service_config": resourceServiceManagementServiceConfig(),

			"cbws_service_management_service_iam_binding": iamBindingResource(serviceIAMParent()),
			"cbws_service_management_service_iam_member":  iamMemberResource(serviceIAMParent()),
			"cbws_service_management_service_iam_policy":  resourceServiceManagementServiceIAMPolicy(),

			// A service's *other* policy: inherited by every resource the
			// service owns, in every consumer's project, rather than governing
			// the definition. Separate types rather than a flag on the ones
			// above, so that the reach is in the name.
			"cbws_service_management_service_global_iam_binding": iamBindingResource(serviceGlobalIAMParent()),
			"cbws_service_management_service_global_iam_member":  iamMemberResource(serviceGlobalIAMParent()),
			"cbws_service_management_service_global_iam_policy":  resourceServiceManagementServiceGlobalIAMPolicy(),

			"cbws_sts_workload_identity_pool":          resourceStsWorkloadIdentityPool(),
			"cbws_sts_workload_identity_pool_provider": resourceStsWorkloadIdentityPoolProvider(),

			"cbws_vpc_vpc":             resourceVpc(),
			"cbws_vpc_private_network": resourcePrivateNetwork(),
			"cbws_vpc_subnet":          resourceSubnet(),

			// The two policy-bearing resources in the vpc service. A subnet and
			// a port are absent because they have no policy of their own: they
			// inherit from the private network above them.
			"cbws_vpc_vpc_iam_binding": iamBindingResource(vpcIAMParent()),
			"cbws_vpc_vpc_iam_member":  iamMemberResource(vpcIAMParent()),
			"cbws_vpc_vpc_iam_policy":  resourceVpcIAMPolicy(),

			// Separate types rather than an attribute on the three above, so
			// that the reach is in the name: a binding on a VPC is inherited by
			// every private network in it, and one written here is not.
			"cbws_vpc_private_network_iam_binding": iamBindingResource(privateNetworkIAMParent()),
			"cbws_vpc_private_network_iam_member":  iamMemberResource(privateNetworkIAMParent()),
			"cbws_vpc_private_network_iam_policy":  resourcePrivateNetworkIAMPolicy(),
		},
	)
}

// DataSourceMap is the single place Terraform data source type names map to
// their implementation, the counterpart of ResourceMapWithErrors.
//
// It goes through mergeResourceMaps for the same reason that does, so that a
// name declared twice is reported rather than silently resolved by map
// iteration order, and DataSourceMapWithErrors is what the test asserts on.
func DataSourceMap() map[string]*schema.Resource {
	dataSourceMap, _ := DataSourceMapWithErrors()

	return dataSourceMap
}

func DataSourceMapWithErrors() (map[string]*schema.Resource, error) {
	var internal map[string]*schema.Resource
	if internalBuild && internalDataSources != nil {
		internal = internalDataSources()
	}

	return mergeResourceMaps(
		internal,
		map[string]*schema.Resource{
			"cbws_accounts_access_token":                dataSourceAccountsAccessToken(),
			"cbws_billing_account":                      dataSourceBillingAccount(),
			"cbws_billing_accounts":                     dataSourceBillingAccounts(),
			"cbws_project_billing_info":                 dataSourceProjectBillingInfo(),
			"cbws_compute_image":                        dataSourceComputeImage(),
			"cbws_compute_images":                       dataSourceComputeImages(),
			"cbws_compute_machine_type":                 dataSourceComputeMachineType(),
			"cbws_compute_machine_types":                dataSourceComputeMachineTypes(),
			"cbws_k8s_cluster":                          dataSourceK8sCluster(),
			"cbws_k8s_clusters":                         dataSourceK8sClusters(),
			"cbws_k8s_node_pool":                        dataSourceK8sNodePool(),
			"cbws_k8s_node_pools":                       dataSourceK8sNodePools(),
			"cbws_k8s_node":                             dataSourceK8sNode(),
			"cbws_k8s_nodes":                            dataSourceK8sNodes(),
			"cbws_project":                              dataSourceProject(),
			"cbws_project_iam_allowed_permissions":      dataSourceProjectIAMAllowedPermissions(),
			"cbws_project_iam_policy":                   dataSourceProjectIAMPolicy(),
			"cbws_registry_image":                       dataSourceRegistryImage(),
			"cbws_registry_images":                      dataSourceRegistryImages(),
			"cbws_registry_manifest":                    dataSourceRegistryManifest(),
			"cbws_registry_manifests":                   dataSourceRegistryManifests(),
			"cbws_registry_repositories":                dataSourceRegistryRepositories(),
			"cbws_registry_repository":                  dataSourceRegistryRepository(),
			"cbws_sts_workload_identity_pool":           dataSourceStsWorkloadIdentityPool(),
			"cbws_sts_workload_identity_pools":          dataSourceStsWorkloadIdentityPools(),
			"cbws_sts_workload_identity_pool_provider":  dataSourceStsWorkloadIdentityPoolProvider(),
			"cbws_sts_workload_identity_pool_providers": dataSourceStsWorkloadIdentityPoolProviders(),
			"cbws_vpc_port":                             dataSourcePort(),
			"cbws_vpc_ports":                            dataSourcePorts(),
		},
	)
}

func providerConfigure(ctx context.Context, d *schema.ResourceData, p *schema.Provider) (interface{}, diag.Diagnostics) {
	config := Config{
		Project:             d.Get("project").(string),
		Region:              d.Get("region").(string),
		Organization:        d.Get("organization").(string),
		UserProjectOverride: d.Get("user_project_override").(bool),
		// Reports the real CLI version and SDK version, and honours
		// TF_APPEND_USER_AGENT. p.TerraformVersion is populated by the SDK from
		// the plugin protocol before this runs.
		userAgent: p.UserAgent("terraform-provider-cbws", version.ProviderVersion),

		ComputeEndpoint:           d.Get("compute_endpoint").(string),
		ProjectsEndpoint:          d.Get("projects_endpoint").(string),
		IAMEndpoint:               d.Get("iam_endpoint").(string),
		ServiceUsageEndpoint:      d.Get("service_usage_endpoint").(string),
		ServiceManagementEndpoint: d.Get("service_management_endpoint").(string),
		VpcEndpoint:               d.Get("vpc_endpoint").(string),
		K8sEndpoint:               d.Get("k8s_endpoint").(string),
		RegistryEndpoint:          d.Get("registry_endpoint").(string),
		StsEndpoint:               d.Get("sts_endpoint").(string),
		BillingEndpoint:           d.Get("billing_endpoint").(string),
	}

	if internalBuild && configureInternal != nil {
		configureInternal(d, &config)
	}

	if v, ok := d.GetOk("request_timeout"); ok {
		var err error
		config.RequestTimeout, err = time.ParseDuration(v.(string))
		if err != nil {
			return nil, []diag.Diagnostic{
				{
					Severity: diag.Error,
					Summary:  err.Error(),
				},
			}

		}
	}
	// Add credential source
	if v, ok := d.GetOk("access_token"); ok {
		config.AccessToken = v.(string)
	} else if v, ok := d.GetOk("credentials"); ok {
		config.Credentials = v.(string)
	}

	scopes := d.Get("scopes").([]interface{})
	if len(scopes) > 0 {
		config.Scopes = make([]string, len(scopes))
	}
	for i, scope := range scopes {
		config.Scopes[i] = scope.(string)
	}

	if err := config.LoadAndValidate(ctx); err != nil {
		return nil, []diag.Diagnostic{
			{
				Severity: diag.Error,
				Summary:  err.Error(),
			},
		}

	}

	return &config, nil
}

func validateCredentials(v interface{}, k string) (warnings []string, errors []error) {
	if v == nil || v.(string) == "" {
		return
	}
	creds := v.(string)
	// if this is a path and we can stat it, assume it's ok
	if _, err := os.Stat(creds); err == nil {
		return
	}
	if _, err := cbwsoauth.NewFromJSON(context.Background(), []byte(creds), []string{}); err != nil {
		errors = append(errors,
			fmt.Errorf("JSON credentials in %q are not valid: %s", creds, err))
	}

	return
}
