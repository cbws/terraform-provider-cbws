package cbws

import (
	"context"
	"fmt"
	"log"
	"net/mail"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/cbws/terraform-provider-cbws/cbws/iam"
)

// resourceServiceAccountKey returns a *schema.Resource that allows a customer
// to declare a service account key resource.
func resourceServiceAccountKey() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A key pair for a service account, used to authenticate as it. The private key " +
			"is returned only when the key is created, so it exists in Terraform state and nowhere " +
			"else. Treat any state backend holding this resource as secret material.",

		CreateContext: withDiag(resourceServiceAccountKeyCreate),
		ReadContext:   withDiag(resourceServiceAccountKeyRead),
		DeleteContext: withDiag(resourceServiceAccountKeyDelete),

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(5 * time.Minute),
			Read:   schema.DefaultTimeout(15 * time.Second),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			// Required
			"service_account": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				ValidateFunc: validation.Any(
					validateRFC1035Name(6, 30),
					func(v interface{}, k string) (s []string, errors []error) {
						value := v.(string)
						_, err := mail.ParseAddress(value)
						if err != nil {
							errors = append(errors, err)
						}

						return
					},
				),
				Description: "The service account to create the key for, either its email address or " +
					"its short `{ACCOUNT}` name. With the short form the project is taken from the " +
					"provider configuration. Changing this forces a new key to be created.",
			},
			// Optional.
			//
			// The first four are inherited from google_service_account_key and
			// none of them reach the API. resourceServiceAccountKeyCreate passes
			// only the project, and cbws/iam/keys.go offers no other option, so
			// setting any of them changes nothing. Two could be wired,
			// CreateServiceAccountKeyRequest accepts private_key_type and
			// key_algorithm; the other two have no CBWS equivalent at all.
			// Documented as ignored rather than removed, so anyone who set them
			// gets an explanation instead of an unknown-attribute error.
			"key_algorithm": {
				Type:         schema.TypeString,
				Default:      "KEY_ALG_RSA_2048",
				Optional:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringInSlice([]string{"KEY_ALG_UNSPECIFIED", "KEY_ALG_RSA_1024", "KEY_ALG_RSA_2048"}, false),
				Description: "**Not implemented: this value is accepted and ignored.** The provider " +
					"does not send an algorithm, so the platform's default is always used. Defaults " +
					"to `KEY_ALG_RSA_2048`. Valid values are `KEY_ALG_UNSPECIFIED`, " +
					"`KEY_ALG_RSA_1024`, `KEY_ALG_RSA_2048`.",
			},
			"private_key_type": {
				Type:         schema.TypeString,
				Default:      "TYPE_CREDENTIALS_FILE",
				Optional:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringInSlice([]string{"TYPE_UNSPECIFIED", "TYPE_PKCS12_FILE", "TYPE_CREDENTIALS_FILE"}, false),
				Description: "**Not implemented: this value is accepted and ignored.** The output " +
					"format of `private_key` is whatever the platform returns, which is a " +
					"credentials file. Defaults to `TYPE_CREDENTIALS_FILE`. Valid values are " +
					"`TYPE_UNSPECIFIED`, `TYPE_PKCS12_FILE`, `TYPE_CREDENTIALS_FILE`.",
			},
			"public_key_type": {
				Type:         schema.TypeString,
				Default:      "TYPE_X509_PEM_FILE",
				Optional:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringInSlice([]string{"TYPE_NONE", "TYPE_X509_PEM_FILE", "TYPE_RAW_PUBLIC_KEY"}, false),
				Description: "**Not implemented: this value is accepted and ignored.** The CBWS API " +
					"has no equivalent field. Defaults to `TYPE_X509_PEM_FILE`. Valid values are " +
					"`TYPE_NONE`, `TYPE_X509_PEM_FILE`, `TYPE_RAW_PUBLIC_KEY`.",
			},
			"public_key_data": {
				Type:          schema.TypeString,
				Optional:      true,
				ForceNew:      true,
				ConflictsWith: []string{"key_algorithm", "private_key_type"},
				Description: "**Not implemented: this value is accepted and ignored.** Uploading your " +
					"own public key is not supported by the CBWS API, so the platform always " +
					"generates the key pair.",
			},
			"keepers": {
				Type:     schema.TypeMap,
				Optional: true,
				ForceNew: true,
				Description: "An arbitrary map whose values, when changed, force a new key to be " +
					"created. The usual way to rotate a key on a schedule or alongside some other " +
					"resource, since nothing else about a key can change.",
			},
			// Computed
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				ForceNew: true,
				Description: "The full resource name of the key, " +
					"`projects/{project}/serviceAccounts/{email}/keys/{key}`.",
			},
			"unique_id": {
				Type:        schema.TypeString,
				Computed:    true,
				ForceNew:    true,
				Description: "The identifier of the key, the last segment of `name`.",
			},
			"public_key": {
				Type:     schema.TypeString,
				Computed: true,
				ForceNew: true,
				Description: "The public key as a PEM-encoded X.509 certificate, beginning " +
					"`-----BEGIN CERTIFICATE-----`. **Not base64** on its own: a PEM carries " +
					"base64 inside its delimiters, so decoding the whole value yields nothing " +
					"usable. Only returned when reading an existing key, so it is empty on the " +
					"apply that creates one.",
			},
			"private_key": {
				Type:      schema.TypeString,
				Computed:  true,
				Sensitive: true,
				Description: "The private key as a credentials file, in plain JSON. **Not base64**, " +
					"unlike the `private_key_data` field in the API's JSON representation and unlike " +
					"the equivalent attribute in some other providers; encode it yourself if the " +
					"consumer needs base64, for example a Kubernetes `Secret` `data:` entry. " +
					"**Returned only when the key is created**, so it is stored in Terraform state " +
					"and cannot be recovered from the API afterwards.",
			},
			"valid_after": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The time from which the key can be used, RFC 3339, for example " +
					"`2014-10-02T15:01:23.045123456Z`. Only populated on create.",
			},
			"valid_before": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The time after which the key can no longer be used, RFC 3339. Only " +
					"populated on create.",
			},
		},
	}
}

func serviceAccountEmail(serviceAccount string, d TerraformResourceData, config *Config) (string, error) {
	// If the service account id is an email
	if strings.Contains(serviceAccount, "@") {
		return serviceAccount, nil
	}

	// Get the project from the resource or fallback to the project
	// in the provider configuration
	project, err := getProject(d, config)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s@%s.iam-sa.cbws.xyz", serviceAccount, project), nil
}

func serviceAccountEmailProject(serviceAccount string) (string, error) {
	return strings.Split(strings.Split(serviceAccount, "@")[1], ".")[0], nil
}

func resourceServiceAccountKeyCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	serviceAccountEmail, err := serviceAccountEmail(d.Get("service_account").(string), d, config)
	if err != nil {
		return err
	}

	project, err := serviceAccountEmailProject(serviceAccountEmail)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG]: Creating new service account key on %s", serviceAccountEmail)

	opts := []iam.CreateServiceAccountKeyOption{
		iam.WithCreateServiceAccountKeyProject(project),
	}

	serviceAccountKey, err := config.clientIAM.CreateServiceAccountKey(ctx, serviceAccountEmail, opts...)
	if err != nil {
		return err
	}

	d.SetId(serviceAccountKey.Name)
	d.Set("name", serviceAccountKey.Name)
	d.Set("unique_id", strings.Split(serviceAccountKey.Name, "/")[5])

	// Data only available on create.
	if err := d.Set("valid_after", serviceAccountKey.ValidAfterTime.AsTime().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("error setting valid_after: %s", err)
	}
	if err := d.Set("valid_before", serviceAccountKey.ValidBeforeTime.AsTime().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("error setting valid_before: %s", err)
	}
	if err := d.Set("private_key", string(serviceAccountKey.PrivateKeyData)); err != nil {
		return fmt.Errorf("error setting private_key: %s", err)
	}

	return resourceServiceAccountKeyRead(ctx, d, meta)
}

func resourceServiceAccountKeyRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	uniqueId := d.Get("unique_id").(string)
	serviceAccountEmail, err := serviceAccountEmail(d.Get("service_account").(string), d, config)
	if err != nil {
		return err
	}

	project, err := serviceAccountEmailProject(serviceAccountEmail)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG]: Getting service account key %s of %s", uniqueId, serviceAccountEmail)

	opts := []iam.GetServiceAccountKeyOption{
		iam.WithGetServiceAccountKeyProject(project),
	}

	serviceAccountKey, err := config.clientIAM.GetServiceAccountKey(ctx, serviceAccountEmail, uniqueId, opts...)
	if err != nil {
		return err
	}

	d.SetId(serviceAccountKey.Name)
	d.Set("name", serviceAccountKey.Name)
	d.Set("unique_id", strings.Split(serviceAccountKey.Name, "/")[5])
	d.Set("public_key", string(serviceAccountKey.PublicKeyData))

	return nil
}

func resourceServiceAccountKeyDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	uniqueId := d.Get("unique_id").(string)
	serviceAccountEmail, err := serviceAccountEmail(d.Get("service_account").(string), d, config)
	if err != nil {
		return err
	}

	project, err := serviceAccountEmailProject(serviceAccountEmail)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG]: Deleting service account key %s of %s", uniqueId, serviceAccountEmail)

	opts := []iam.DeleteServiceAccountKeyOption{
		iam.WithDeleteServiceAccountKeyProject(project),
	}

	err = config.clientIAM.DeleteServiceAccountKey(ctx, serviceAccountEmail, uniqueId, opts...)
	if err != nil {
		// Already gone means the destroy has nothing left to do. Accounts reports
		// NotFound for a missing key and for a missing service account, and a key
		// cannot outlive its account: deleting an account deletes its keys.
		if isNotFound(err) {
			log.Printf("[WARN] Service account key %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	d.SetId("")

	return nil
}
