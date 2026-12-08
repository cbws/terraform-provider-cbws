package cbws

import (
	"context"
	"fmt"
	computesdk "go.cbws.cloud/sdk/cbws/compute/v1alpha1"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/hashicorp/go-cleanhttp"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/logging"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/mitchellh/go-homedir"
	billingsdk "go.cbws.cloud/sdk/cbws/billing/v1alpha1"
	projects "go.cbws.cloud/sdk/cbws/projects/v1alpha1"
	registrysdk "go.cbws.cloud/sdk/cbws/registry/v1alpha1"
	vpcsdk "go.cbws.cloud/sdk/cbws/vpc/v1alpha1"
	cbwsoauth "go.cbws.cloud/sdk/oauth2"
	option2 "go.cbws.cloud/sdk/option"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"

	"github.com/cbws/terraform-provider-cbws/cbws/grpclog"
	"github.com/cbws/terraform-provider-cbws/cbws/iam"
	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
	"github.com/cbws/terraform-provider-cbws/cbws/service_usage"
	"github.com/cbws/terraform-provider-cbws/cbws/sts"
)

// Config is the configuration structure used to instantiate the CBWS
// provider.
type Config struct {
	Credentials         string
	AccessToken         string
	Organization        string
	Project             string
	Region              string
	Scopes              []string
	UserProjectOverride bool
	RequestTimeout      time.Duration
	PollInterval        time.Duration

	// Per-service endpoint overrides, empty meaning "use the client's default".
	// Named after the cbws-cli convention of a --<area>-endpoint flag per area.
	ComputeEndpoint           string
	ProjectsEndpoint          string
	IAMEndpoint               string
	ServiceUsageEndpoint      string
	ServiceManagementEndpoint string
	VpcEndpoint               string
	K8sEndpoint               string
	RegistryEndpoint          string
	StsEndpoint               string
	BillingEndpoint           string

	// client is the oauth2 HTTP client. Almost everything here speaks gRPC, so
	// this exists for the one thing that does not: the OIDC userinfo endpoint,
	// which is where an email address is recovered from when Accounts does not
	// supply one. It was inherited dead from terraform-provider-google and went
	// unassigned for as long, which is why it reads as new despite the field
	// being old.
	client    *http.Client
	context   context.Context
	userAgent string

	tokenSource oauth2.TokenSource

	// credentials is what the token source above was built from, kept so that a
	// caller needing a token for other scopes can reissue one from the same
	// material. Resolving again would re-enter credential discovery and could
	// land on a different principal, which is exactly what everything reading
	// this expects not to happen.
	credentials *cbwsoauth.Credentials

	clientCompute      *computesdk.Client
	clientProjects     *projects.Client
	clientServiceUsage *service_usage.Client
	clientIAM          *iam.Client
	clientVpc          *vpcsdk.Client
	clientK8s          *k8s.Client
	clientRegistry     *registrysdk.Client
	clientSts          *sts.Client
	clientBilling      *billingsdk.Client

	// The registration API is a second surface on the same hostname as service
	// usage, served by its own deployment, so it gets its own client and its
	// own endpoint override rather than sharing either.
	clientServiceManagement *service_management.Client

	// internal is what only the internal build needs, such as the clients of
	// APIs whose protos are not public. Its type is declared in
	// config_internal.go, which the published source leaves out.
	internal any
}

// configureInternal and loadInternal extend providerConfigure and LoadAndValidate
// for the internal build. config_internal.go sets them; the published source
// leaves that file out, so there they stay nil.
var (
	configureInternal func(d *schema.ResourceData, c *Config)
	loadInternal      func(ctx context.Context, c *Config) error
)

var defaultClientScopes = []string{}

// clientOptions returns the options every client gets, plus an endpoint override
// when one is configured. Order matters and works in our favour: the clients set
// their own default endpoint first and append these afterwards, and
// DialSettings applies options in order, so a WithEndpoint here wins.
func (c *Config) clientOptions(endpoint string) []option2.ClientOption {
	opts := []option2.ClientOption{
		option2.WithUserAgent(c.userAgent),
		option2.WithTokenSource(c.tokenSource),
		// One interceptor on the connection rather than logging per resource:
		// this is the only place every client is built, so every RPC the
		// provider makes is covered by it. WithGRPCDialOption appends to the
		// dial options the SDK assembles, and chaining leaves room for a retry
		// or tracing interceptor beside it later.
		option2.WithGRPCDialOption(
			grpc.WithChainUnaryInterceptor(grpclog.UnaryClientInterceptor(logGRPCCall)),
		),
	}
	if endpoint != "" {
		log.Printf("[INFO] Overriding endpoint with %s", endpoint)
		opts = append(opts, option2.WithEndpoint(endpoint))
	}
	return opts
}

func (c *Config) LoadAndValidate(ctx context.Context) error {
	if len(c.Scopes) == 0 {
		c.Scopes = defaultClientScopes
	}

	credentials, err := c.GetCredentials(c.Scopes)
	if err != nil {
		return fmt.Errorf("%s", err)
	}
	c.credentials = credentials
	c.tokenSource = credentials.TokenSource

	c.context = ctx

	cleanCtx := context.WithValue(ctx, oauth2.HTTPClient, cleanhttp.DefaultClient())

	// 1. OAUTH2 TRANSPORT/CLIENT - sets up proper auth headers
	client := oauth2.NewClient(cleanCtx, c.tokenSource)

	// 2. Logging Transport - ensure we log HTTP requests to CBWS APIs.
	loggingTransport := logging.NewSubsystemLoggingHTTPTransport("CBWS", client.Transport)

	// Set final transport value.
	client.Transport = loggingTransport

	// This timeout is a timeout per HTTP request, not per logical operation.
	client.Timeout = c.synchronousTimeout()

	// Kept, rather than built and dropped as it was until now. The userinfo
	// lookup behind cbws_accounts_who_am_i is the only caller.
	c.client = client

	log.Printf("[INFO] Instantiating compute client")
	c.clientCompute, err = computesdk.NewClient(ctx, c.Project, c.clientOptions(c.ComputeEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating projects client")
	c.clientProjects, err = projects.NewClient(ctx, c.clientOptions(c.ProjectsEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating service usage client")
	c.clientServiceUsage, err = service_usage.NewClient(ctx, c.clientOptions(c.ServiceUsageEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating service management client")
	c.clientServiceManagement, err = service_management.NewClient(ctx, c.clientOptions(c.ServiceManagementEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating IAM client")
	c.clientIAM, err = iam.NewClient(ctx, c.Project, c.clientOptions(c.IAMEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating VPC client")
	c.clientVpc, err = vpcsdk.NewClient(ctx, c.Project, c.clientOptions(c.VpcEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating Kubernetes client")
	c.clientK8s, err = k8s.NewClient(ctx, c.clientOptions(c.K8sEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating registry client")
	c.clientRegistry, err = registrysdk.NewClient(ctx, c.Project, c.clientOptions(c.RegistryEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating security token service client")
	c.clientSts, err = sts.NewClient(ctx, c.clientOptions(c.StsEndpoint)...)
	if err != nil {
		return err
	}

	log.Printf("[INFO] Instantiating billing client")
	c.clientBilling, err = billingsdk.NewClient(ctx, c.clientOptions(c.BillingEndpoint)...)
	if err != nil {
		return err
	}

	if internalBuild && loadInternal != nil {
		if err := loadInternal(ctx, c); err != nil {
			return err
		}
	}

	c.PollInterval = 10 * time.Second

	return nil
}

func (c *Config) synchronousTimeout() time.Duration {
	if c.RequestTimeout == 0 {
		return 30 * time.Second
	}
	return c.RequestTimeout
}

// scopedTokenSource issues a token for scopes other than the provider's own,
// from the credentials the provider already resolved.
//
// It works from the resolved material rather than resolving again, so the token
// it issues belongs to the same principal every client here authenticates as.
//
// Not every credential carries material to reissue from: a token source built
// from a CLI login or from the metadata service holds no key, and there is
// nothing to mint a differently scoped token with. That is refused rather than
// answered by resolving again, because resolving again is the thing that could
// quietly produce a token for somebody else.
func (c *Config) scopedTokenSource(ctx context.Context, scopes []string) (oauth2.TokenSource, error) {
	if c.credentials == nil || len(c.credentials.JSON) == 0 {
		return nil, fmt.Errorf(
			"scopes need credentials this provider can reissue a token from, and the credentials " +
				"in force carry none: they are a CLI login or the metadata service, which hand " +
				"over tokens rather than the key behind them. Configure the provider with " +
				"`credentials`, or drop `scopes` and take the token as issued")
	}

	credentials, err := cbwsoauth.NewFromJSON(ctx, c.credentials.JSON, scopes)
	if err != nil {
		return nil, fmt.Errorf("error issuing a token for scopes %v: %w", scopes, err)
	}

	return credentials.TokenSource, nil
}

// staticTokenSource is used to be able to identify static token sources without reflection.
type staticTokenSource struct {
	oauth2.TokenSource
}

func (c *Config) GetCredentials(clientScopes []string) (*cbwsoauth.Credentials, error) {
	if c.AccessToken != "" {
		contents, _, err := Read(c.AccessToken)
		if err != nil {
			return nil, fmt.Errorf("Error loading access token: %s", err)
		}

		log.Printf("[INFO] Authenticating using configured CBWS JSON 'access_token'...")
		log.Printf("[INFO]   -- Scopes: %s", clientScopes)
		token := &oauth2.Token{AccessToken: contents}

		return &cbwsoauth.Credentials{
			TokenSource: staticTokenSource{oauth2.StaticTokenSource(token)},
		}, nil
	}

	if c.Credentials != "" {
		contents, _, err := Read(c.Credentials)
		if err != nil {
			return &cbwsoauth.Credentials{}, fmt.Errorf("error loading credentials: %s", err)
		}

		// The token source fetches on this context for as long as the provider
		// runs, so it cannot be a request's, which ends with the configure call,
		// and it must not be nil, which the SDK refuses. The default credentials
		// below are built the same way.
		creds, err := cbwsoauth.NewFromJSON(context.Background(), []byte(contents), clientScopes)
		if err != nil {
			return nil, fmt.Errorf("unable to parse credentials from '%s': %s", contents, err)
		}

		log.Printf("[INFO] Authenticating using configured CBWS JSON 'credentials'...")
		log.Printf("[INFO]   -- Scopes: %s", clientScopes)
		return creds, nil
	}

	log.Printf("[INFO] Authenticating using DefaultClient...")
	log.Printf("[INFO]   -- Scopes: %s", clientScopes)

	creds, err := cbwsoauth.FindDefaultCredentials(context.Background(), clientScopes...)
	if err != nil {
		return nil, fmt.Errorf("could not get default CBWS crdentials: %s", err)
	}
	return creds, nil
}

// If the argument is a path, Read loads it and returns the contents,
// otherwise the argument is assumed to be the desired contents and is simply
// returned.
//
// The boolean second return value can be called `wasPath` - it indicates if a
// path was detected and a file loaded.
func Read(poc string) (string, bool, error) {
	if len(poc) == 0 {
		return poc, false, nil
	}

	path := poc
	if path[0] == '~' {
		var err error
		path, err = homedir.Expand(path)
		if err != nil {
			return path, true, err
		}
	}

	if _, err := os.Stat(path); err == nil {
		contents, err := ioutil.ReadFile(path)
		if err != nil {
			return string(contents), true, err
		}
		return string(contents), true, nil
	}

	return poc, false, nil
}
