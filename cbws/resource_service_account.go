package cbws

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cbws/terraform-provider-cbws/cbws/iam"
)

// resourceServiceAccount returns a *schema.Resource that allows a customer
// to declare a service account resource.
func resourceServiceAccount() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A service account: a non-human identity belonging to a project, which can be " +
			"granted permissions and authenticated as. Pair it with `cbws_service_account_key` to " +
			"get credentials.",

		CreateContext: withDiag(resourceServiceAccountCreate),
		ReadContext:   withDiag(resourceServiceAccountRead),
		UpdateContext: withDiag(resourceServiceAccountUpdate),
		DeleteContext: withDiag(resourceServiceAccountDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceServiceAccountImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(5 * time.Minute),
			Read:   schema.DefaultTimeout(15 * time.Second),
			Delete: schema.DefaultTimeout(1 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of the service account, " +
					"`projects/{project}/serviceAccounts/{email}`.",
			},
			"email": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The email address the platform derived from `account_id`, which is how " +
					"the account is referenced in IAM policy members.",
			},
			"unique_id": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The stable UUID of the service account. Unlike the email address, it " +
					"is never reused.",
			},
			"account_id": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRFC1035Name(6, 30),
				Description: "The short name used to build the account's email address. Six to 30 " +
					"characters, RFC 1035. Changing this forces a new service account to be created.",
			},
			"display_name": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "A human-readable name for the service account. Can be changed in place.",
			},
			"project": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The project the service account belongs to. Defaults to the provider's " +
					"`project`. Changing this forces a new service account to be created.",
			},
		},
	}
}

func resourceServiceAccountCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	accountID := d.Get("account_id").(string)

	log.Printf("[DEBUG]: Creating new service account %s", accountID)

	var opts []iam.CreateServiceAccountOption
	if value := d.Get("display_name").(string); value != "" {
		opts = append(opts, iam.WithCreateServiceAccountDisplayName(value))
	}
	if value := d.Get("project").(string); value != "" {
		opts = append(opts, iam.WithCreateServiceAccountProject(value))
	}

	serviceAccount, err := config.clientIAM.CreateServiceAccount(ctx, accountID, opts...)
	if err != nil {
		return err
	}

	d.SetId(serviceAccount.Name)
	d.Set("email", serviceAccount.Email)

	return resourceServiceAccountRead(ctx, d, meta)
}

func resourceServiceAccountRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	email := d.Get("email").(string)

	log.Printf("[DEBUG]: Getting service account %s", email)

	opts := []iam.GetServiceAccountOption{}
	if value := d.Get("project").(string); value != "" {
		opts = append(opts, iam.WithGetServiceAccountProject(value))
	}

	serviceAccount, err := config.clientIAM.GetServiceAccount(ctx, email, opts...)
	if err != nil {
		return err
	}

	d.SetId(serviceAccount.Name)
	d.Set("name", serviceAccount.Name)
	d.Set("unique_id", serviceAccount.UniqueId)
	d.Set("email", serviceAccount.Email)
	d.Set("display_name", serviceAccount.DisplayName)
	d.Set("project", serviceAccount.ProjectId)
	// Derived from the email rather than returned by the API, because without it an
	// imported service account holds no `account_id`, and the attribute is Required and
	// ForceNew: the next plan then proposes destroy-and-create of the identity a running
	// service authenticates with. Same class of defect as the machine and VPC imports had,
	// and the same fix.
	//
	// The local part of the email IS the account id -- CreateServiceAccount takes the id
	// and the platform composes {account_id}@{project}.iam-sa.cbws.xyz -- so this is a
	// decomposition rather than a guess.
	d.Set("account_id", serviceAccountIDFromEmail(serviceAccount.Email))

	return nil
}

// serviceAccountIDFromEmail returns the account id encoded in a service account email,
// which is everything before the first "@". An email with no "@" is returned unchanged:
// that cannot happen for a real account, and inventing an error here would turn a
// malformed read into a failed plan rather than a visible diff.
func serviceAccountIDFromEmail(email string) string {
	id, _, found := strings.Cut(email, "@")
	if !found {
		return email
	}

	return id
}

func resourceServiceAccountUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	email := d.Get("email").(string)

	log.Printf("[DEBUG]: Updating service account %s", email)

	var opts []iam.UpdateServiceAccountOption
	if d.HasChange("display_name") {
		opts = append(opts, iam.WithUpdateServiceAccountDisplayName(d.Get("display_name").(string)))
	}
	if value := d.Get("project").(string); value != "" {
		opts = append(opts, iam.WithUpdateServiceAccountProject(value))
	}

	_, err := config.clientIAM.UpdateServiceAccount(ctx, email, opts...)
	if err != nil {
		return err
	}

	return resourceServiceAccountRead(ctx, d, meta)
}

func resourceServiceAccountDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	email := d.Get("email").(string)

	log.Printf("[DEBUG]: Deleting service account %s", email)

	opts := []iam.DeleteServiceAccountOption{}
	if value := d.Get("project").(string); value != "" {
		opts = append(opts, iam.WithDeleteServiceAccountProject(value))
	}

	err := config.clientIAM.DeleteServiceAccount(ctx, email, opts...)
	if err != nil {
		// Already gone means the destroy has nothing left to do. Accounts reports
		// NotFound both for a missing account and for one that belongs to another
		// project, and either way this project has no such service account.
		if isNotFound(err) {
			log.Printf("[WARN] Service account %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	d.SetId("")

	return nil
}

func resourceServiceAccountImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	split := strings.Split(d.Id(), "/")

	if len(split) != 4 || split[0] != "projects" || split[2] != "serviceAccounts" {
		return nil, status.Error(codes.InvalidArgument, "id should be in format of projects/project/serviceAccount/email")
	}

	project := split[1]
	email := split[3]

	d.Set("project", project)
	d.Set("email", email)

	err := resourceServiceAccountRead(ctx, d, meta)
	if err != nil {
		return nil, err
	}

	return []*schema.ResourceData{d}, nil
}
