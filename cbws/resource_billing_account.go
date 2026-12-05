package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	billingpb "go.cbws.cloud/api/billing/v1alpha1"
)

// resourceBillingAccount returns a *schema.Resource for a billing account of an
// organization, which projects, folders and the organization itself are billed
// against through their billing info.
//
// The billing service finishes every change inline and returns an operation
// that is already done, so the waits below return without polling. It does not
// act on an Idempotency-Key, so none is sent.
func resourceBillingAccount() *schema.Resource {
	return &schema.Resource{
		Description: "A CBWS billing account: the account an organization's usage is invoiced " +
			"to. Set which account a project, folder or organization is billed against with " +
			"`cbws_project_billing_info` or `cbws_folder_billing_info`.",

		CreateContext: withDiag(resourceBillingAccountCreate),
		ReadContext:   withDiag(resourceBillingAccountRead),
		UpdateContext: withDiag(resourceBillingAccountUpdate),
		DeleteContext: withDiag(resourceBillingAccountDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceBillingAccountImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(2 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(2 * time.Minute),
			Delete: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: billingAccountSchema(map[string]*schema.Schema{
			"organization": {
				Type:     schema.TypeString,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "The organization the billing account belongs to. Defaults to the " +
					"provider's `organization`. Changing this forces a new billing account to be " +
					"created.",
			},
			"display_name": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringIsNotWhiteSpace,
				Description:  "A human-readable name for the billing account. Can be changed in place.",
			},
		}),
	}
}

// billingAccountSchema adds the attributes the billing service computes to the
// ones a caller sets, so the resource and the data sources describe a billing
// account the same way.
func billingAccountSchema(set map[string]*schema.Schema) map[string]*schema.Schema {
	computed := map[string]*schema.Schema{
		"name": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The full resource name of the billing account, " +
				"`organizations/{organization}/billingAccounts/{billing_account_id}`. Pass it as " +
				"`billing_account` to a billing info resource.",
		},
		"billing_account_id": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "The UUID the billing service assigned to the billing account.",
		},
		"uid": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "A system-assigned identifier, unique for every billing account ever " +
				"created. A billing account deleted and created again gets a new one.",
		},
		"etag": {
			Type:     schema.TypeString,
			Computed: true,
			Description: "The billing account's version when it was last read, sent back on " +
				"update and delete so that a write is refused if the account changed in the " +
				"meantime.",
		},
		"create_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the billing account was created, in RFC 3339 format.",
		},
		"update_time": {
			Type:        schema.TypeString,
			Computed:    true,
			Description: "When the billing account was last changed, in RFC 3339 format.",
		},
	}

	for key, s := range set {
		computed[key] = s
	}

	return computed
}

func resourceBillingAccountCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	organization, err := getOrganization(d, config)
	if err != nil {
		return err
	}

	log.Printf("[DEBUG] Creating new billing account in organization %s", organization)

	operation, err := config.clientBilling.CreateBillingAccount(ctx, organization, &billingpb.BillingAccount{
		DisplayName: d.Get("display_name").(string),
	})
	if err != nil {
		return fmt.Errorf("error creating billing account in organization %s: %w", organization, err)
	}

	operation, err = waitForOperation(ctx, config.clientBilling.Longrunning(), operation,
		d.Timeout(schema.TimeoutCreate), fmt.Sprintf("creation of a billing account in organization %s", organization))
	if err != nil {
		return err
	}

	// The service assigns the id, so the name is only known from the
	// operation's response.
	var account billingpb.BillingAccount
	result, ok := operation.Result.(*longrunningpb.Operation_Response)
	if !ok {
		return fmt.Errorf("creation of a billing account in organization %s finished without a response", organization)
	}
	if err := result.Response.UnmarshalTo(&account); err != nil {
		return fmt.Errorf("error reading the billing account created in organization %s: %w", organization, err)
	}

	d.SetId(account.GetName())

	return resourceBillingAccountRead(ctx, d, meta)
}

func resourceBillingAccountRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	organization, billingAccountID, ok := parseBillingAccountName(d.Id())
	if !ok {
		return fmt.Errorf("invalid billing account ID %q", d.Id())
	}

	account, err := config.clientBilling.GetBillingAccount(ctx, organization, billingAccountID)
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Removing billing account %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error when reading billing account %s: %w", d.Id(), err)
	}

	setBillingAccount(d, account)

	return nil
}

func resourceBillingAccountUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	if !d.HasChange("display_name") {
		return resourceBillingAccountRead(ctx, d, meta)
	}

	organization, billingAccountID, _ := parseBillingAccountName(d.Id())

	operation, err := config.clientBilling.UpdateBillingAccount(ctx, organization, billingAccountID, &billingpb.BillingAccount{
		DisplayName: d.Get("display_name").(string),
		Etag:        d.Get("etag").(string),
	}, "display_name")
	if err != nil {
		return fmt.Errorf("error updating billing account %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientBilling.Longrunning(), operation,
		d.Timeout(schema.TimeoutUpdate), fmt.Sprintf("update of billing account %s", d.Id())); err != nil {
		return err
	}

	return resourceBillingAccountRead(ctx, d, meta)
}

func resourceBillingAccountDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	organization, billingAccountID, _ := parseBillingAccountName(d.Id())

	operation, err := config.clientBilling.DeleteBillingAccount(ctx, organization, billingAccountID, d.Get("etag").(string))
	if err != nil {
		if isNotFound(err) {
			log.Printf("[WARN] Billing account %s is already gone, treating the delete as done", d.Id())
			d.SetId("")

			return nil
		}

		return fmt.Errorf("error deleting billing account %s: %w", d.Id(), err)
	}

	if _, err := waitForOperation(ctx, config.clientBilling.Longrunning(), operation,
		d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of billing account %s", d.Id())); err != nil {
		return err
	}

	d.SetId("")

	return nil
}

func resourceBillingAccountImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	name := d.Id()

	if _, _, ok := parseBillingAccountName(name); !ok {
		return nil, fmt.Errorf("invalid billing account ID %q, expected "+
			"organizations/{organization}/billingAccounts/{billing_account_id}", name)
	}

	if err := resourceBillingAccountRead(ctx, d, meta); err != nil {
		return nil, err
	}

	// Read clears the ID when the account is gone; see resourceVpcImportState.
	if d.Id() == "" {
		return nil, fmt.Errorf("billing account %q not found", name)
	}

	return []*schema.ResourceData{d}, nil
}

// setBillingAccount writes a billing account, and the organization and id its
// name is made of, so that an import populates them and the next plan does
// not propose a replacement.
func setBillingAccount(d *schema.ResourceData, account *billingpb.BillingAccount) {
	_ = d.Set("name", account.GetName())
	_ = d.Set("display_name", account.GetDisplayName())
	_ = d.Set("uid", account.GetUid())
	_ = d.Set("etag", account.GetEtag())
	_ = d.Set("create_time", formatTimestamp(account.GetCreateTime()))
	_ = d.Set("update_time", formatTimestamp(account.GetUpdateTime()))

	if organization, billingAccountID, ok := parseBillingAccountName(account.GetName()); ok {
		_ = d.Set("organization", organization)
		_ = d.Set("billing_account_id", billingAccountID)
	}
}

// flattenBillingAccount is a billing account as an entry of a list data
// source, which carries no version to send back.
func flattenBillingAccount(account *billingpb.BillingAccount) map[string]interface{} {
	organization, billingAccountID, _ := parseBillingAccountName(account.GetName())

	return map[string]interface{}{
		"name":               account.GetName(),
		"organization":       organization,
		"billing_account_id": billingAccountID,
		"display_name":       account.GetDisplayName(),
		"uid":                account.GetUid(),
		"create_time":        formatTimestamp(account.GetCreateTime()),
		"update_time":        formatTimestamp(account.GetUpdateTime()),
	}
}

// parseBillingAccountName splits a billing account resource name into its
// organization and id, reporting whether it had the
// organizations/{organization}/billingAccounts/{billing_account} shape.
func parseBillingAccountName(name string) (organization, billingAccountID string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "organizations" || parts[2] != "billingAccounts" {
		return "", "", false
	}
	if parts[1] == "" || parts[3] == "" {
		return "", "", false
	}

	return parts[1], parts[3], true
}
