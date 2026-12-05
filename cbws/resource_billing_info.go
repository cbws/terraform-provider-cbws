package cbws

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	billingpb "go.cbws.cloud/api/billing/v1alpha1"
)

// billingInfoParent is what a billing info resource is set on: the attribute
// that names it and how that becomes the billing info's resource name.
//
// An organization's billing info is not offered as a resource. The service
// refuses to delete it, since an organization must always resolve to an
// account, so a destroy could never do what it says.
type billingInfoParent struct {
	// kind is the parent's type in prose, such as "project".
	kind string
	// attribute is the argument that names the parent.
	attribute string
	// schema is that argument.
	schema *schema.Schema
	// name is the billing info's resource name for the parent d names.
	name func(d *schema.ResourceData, config *Config) (string, error)
	// parse is the parent's attribute value in a billing info resource name,
	// reporting whether the name had the parent's shape.
	parse func(name string) (string, bool)
}

func projectBillingInfoParent() billingInfoParent {
	return billingInfoParent{
		kind:      "project",
		attribute: "project",
		schema: &schema.Schema{
			Type:     schema.TypeString,
			Optional: true,
			Computed: true,
			ForceNew: true,
			Description: "The project to bill. Defaults to the provider's `project`. Changing " +
				"this forces a new billing info to be created.",
		},
		name: func(d *schema.ResourceData, config *Config) (string, error) {
			project, err := getProject(d, config)
			if err != nil {
				return "", err
			}

			return config.clientBilling.ProjectBillingInfoName(project), nil
		},
		parse: func(name string) (string, bool) {
			return parseBillingInfoName(name, "projects", func(id string) string { return id })
		},
	}
}

func folderBillingInfoParent() billingInfoParent {
	return billingInfoParent{
		kind:      "folder",
		attribute: "folder",
		schema: &schema.Schema{
			Type:         schema.TypeString,
			Required:     true,
			ForceNew:     true,
			ValidateFunc: validateRegexp(`^folders/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`),
			Description: "The folder to bill, `folders/{folder}`, such as `cbws_folder.example.name`. " +
				"Changing this forces a new billing info to be created.",
		},
		name: func(d *schema.ResourceData, _ *Config) (string, error) {
			return d.Get("folder").(string) + "/billingInfo", nil
		},
		parse: func(name string) (string, bool) {
			return parseBillingInfoName(name, "folders", func(id string) string { return "folders/" + id })
		},
	}
}

// resourceBillingInfo returns a *schema.Resource that sets which billing
// account the parent is billed against. Without one, the parent is billed
// against the nearest ancestor's.
func resourceBillingInfo(parent billingInfoParent) *schema.Resource {
	return &schema.Resource{
		Description: fmt.Sprintf("Sets the billing account a %[1]s is billed against. A %[1]s "+
			"without one is billed against the account of its nearest folder that has one, or "+
			"else of its organization. Destroying this resource returns the %[1]s to that "+
			"inherited account.", parent.kind),

		CreateContext: withDiag(billingInfoWrite(parent, schema.TimeoutCreate)),
		ReadContext:   withDiag(resourceBillingInfoRead(parent)),
		UpdateContext: withDiag(billingInfoWrite(parent, schema.TimeoutUpdate)),
		DeleteContext: withDiag(resourceBillingInfoDelete(parent)),

		Importer: &schema.ResourceImporter{
			StateContext: resourceBillingInfoImportState(parent),
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(2 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(2 * time.Minute),
			Delete: schema.DefaultTimeout(2 * time.Minute),
		},

		Schema: map[string]*schema.Schema{
			parent.attribute: parent.schema,
			"billing_account": {
				Type:     schema.TypeString,
				Required: true,
				ValidateFunc: validateRegexp(
					`^organizations/[^/]+/billingAccounts/[^/]+$`),
				Description: "The billing account to bill against, " +
					"`organizations/{organization}/billingAccounts/{billing_account_id}`, such as " +
					"`cbws_billing_account.example.name`. It must belong to the organization of " +
					"the " + parent.kind + ". Can be changed in place.",
			},
			"name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The full resource name of the billing info, `{" + parent.attribute + "}/billingInfo`.",
			},
			"etag": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The billing info's version when it was last read, sent back on " +
					"update and delete so that a write is refused if it changed in the meantime.",
			},
			"create_time": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "When the billing info was first set, in RFC 3339 format.",
			},
			"update_time": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "When the billing info was last changed, in RFC 3339 format.",
			},
		},
	}
}

// billingInfoWrite is both create and update: UpdateBillingInfo sets the
// billing info whether or not one was set before.
func billingInfoWrite(parent billingInfoParent, timeout string) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		name, err := parent.name(d, config)
		if err != nil {
			return err
		}
		billingAccount := d.Get("billing_account").(string)

		log.Printf("[DEBUG] Setting %s to bill against %s", name, billingAccount)

		operation, err := config.clientBilling.UpdateBillingInfo(ctx, name, billingAccount, d.Get("etag").(string))
		if err != nil {
			return fmt.Errorf("error setting %s to %s: %w", name, billingAccount, err)
		}

		d.SetId(name)

		if _, err := waitForOperation(ctx, config.clientBilling.Longrunning(), operation,
			d.Timeout(timeout), fmt.Sprintf("setting %s", name)); err != nil {
			return err
		}

		return resourceBillingInfoRead(parent)(ctx, d, meta)
	}
}

func resourceBillingInfoRead(parent billingInfoParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		info, err := config.clientBilling.GetBillingInfo(ctx, d.Id())
		if err != nil {
			// NOT_FOUND is a billing info removed outside this configuration,
			// which leaves the parent billed against an inherited account.
			if isNotFound(err) {
				log.Printf("[WARN] Removing billing info %s because it's gone", d.Id())
				d.SetId("")

				return nil
			}

			return fmt.Errorf("error when reading billing info %s: %w", d.Id(), err)
		}

		setBillingInfo(d, parent, info)

		return nil
	}
}

func resourceBillingInfoDelete(parent billingInfoParent) crudFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
		config := meta.(*Config)

		operation, err := config.clientBilling.DeleteBillingInfo(ctx, d.Id(), d.Get("etag").(string))
		if err != nil {
			if isNotFound(err) {
				log.Printf("[WARN] Billing info %s is already gone, treating the delete as done", d.Id())
				d.SetId("")

				return nil
			}

			return fmt.Errorf("error deleting billing info %s: %w", d.Id(), err)
		}

		if _, err := waitForOperation(ctx, config.clientBilling.Longrunning(), operation,
			d.Timeout(schema.TimeoutDelete), fmt.Sprintf("deletion of billing info %s", d.Id())); err != nil {
			return err
		}

		d.SetId("")

		return nil
	}
}

func resourceBillingInfoImportState(parent billingInfoParent) schema.StateContextFunc {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
		name := d.Id()

		if _, ok := parent.parse(name); !ok {
			return nil, fmt.Errorf("invalid billing info ID %q, expected {%s}/billingInfo", name, parent.attribute)
		}

		if err := resourceBillingInfoRead(parent)(ctx, d, meta); err != nil {
			return nil, err
		}

		if d.Id() == "" {
			return nil, fmt.Errorf("billing info %q not found", name)
		}

		return []*schema.ResourceData{d}, nil
	}
}

func setBillingInfo(d *schema.ResourceData, parent billingInfoParent, info *billingpb.BillingInfo) {
	_ = d.Set("name", info.GetName())
	_ = d.Set("billing_account", info.GetBillingAccount())
	_ = d.Set("etag", info.GetEtag())
	_ = d.Set("create_time", formatTimestamp(info.GetCreateTime()))
	_ = d.Set("update_time", formatTimestamp(info.GetUpdateTime()))

	if value, ok := parent.parse(info.GetName()); ok {
		_ = d.Set(parent.attribute, value)
	}
}

// parseBillingInfoName reads {collection}/{id}/billingInfo, returning the
// parent's attribute value that value makes of the id.
func parseBillingInfoName(name, collection string, value func(id string) string) (string, bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 3 || parts[0] != collection || parts[1] == "" || parts[2] != "billingInfo" {
		return "", false
	}

	return value(parts[1]), true
}
