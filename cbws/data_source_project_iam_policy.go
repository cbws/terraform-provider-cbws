package cbws

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// dataSourceProjectIAMPolicy reads a project's IAM policy without claiming any
// authority over it.
//
// Worth having for inspection and for assertions, and it is where the `etag`
// that the managed resources deliberately omit can be seen.
//
// One trap, which the description repeats:
// do not feed this into cbws_project_iam_policy to carry existing bindings
// forward. That turns an authoritative write into a read-modify-write whose
// window is the whole plan-to-apply gap, which is worse than the one the sliced
// tiers do inside a single apply. Terraform reads data sources at plan time and
// applies minutes or hours later, and nothing rechecks in between.
func dataSourceProjectIAMPolicy() *schema.Resource {
	return &schema.Resource{
		Description: "Reads the IAM policy of a project. Useful for inspecting a policy or asserting " +
			"on it. Do not use it to copy existing bindings into a `cbws_project_iam_policy` " +
			"resource: the value is read at plan time and applied later, so anything changed in " +
			"between is silently overwritten. Declare the bindings you intend to keep, or use the " +
			"binding and member resources, which merge inside a single apply.",

		ReadContext: withDiag(dataSourceProjectIAMPolicyRead),

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"project": {
				Type:         schema.TypeString,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validateProjectName(),
				Description:  "The project to read the policy of. Defaults to the provider's `project`.",
			},
			"etag": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The policy's version, which IAM changes on every write and compares " +
					"on the next one. Reading it is how to tell that a policy moved without " +
					"comparing the bindings themselves.",
			},
			"binding": {
				Type:        schema.TypeSet,
				Computed:    true,
				Description: "The role bindings the policy carries, including any role bound more than once.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"role": {
							Type:     schema.TypeString,
							Computed: true,
						},
						"description": {
							Type:     schema.TypeString,
							Computed: true,
						},
						"members": {
							Type:     schema.TypeSet,
							Computed: true,
							Elem:     &schema.Schema{Type: schema.TypeString},
						},
						"condition": {
							Type:     schema.TypeList,
							Computed: true,
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"expression": {
										Type:     schema.TypeString,
										Computed: true,
									},
									"title": {
										Type:     schema.TypeString,
										Computed: true,
									},
									"description": {
										Type:     schema.TypeString,
										Computed: true,
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func dataSourceProjectIAMPolicyRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)

	project, err := getProject(d, config)
	if err != nil {
		return err
	}

	policy, err := newProjectPolicyUpdater(config, project).GetPolicy(ctx)
	if err != nil {
		return err
	}

	d.SetId(projectPolicyID(project))

	if err := d.Set("project", project); err != nil {
		return err
	}
	if err := d.Set("etag", string(policy.GetEtag())); err != nil {
		return err
	}

	return d.Set("binding", flattenPolicyBindings(policy.GetBindings()))
}
