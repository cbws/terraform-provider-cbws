package cbws

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	servicecontrolpb "go.cbws.cloud/api/service_management/service_control/v1alpha1"
	pb "go.cbws.cloud/api/service_management/service_management/v1alpha1"

	"github.com/cbws/terraform-provider-cbws/cbws/service_management"
)

// resourceServiceManagementServiceConfig returns a *schema.Resource for a
// service config version: the metrics, metric rules, quota limits, monitored
// resources and billing destinations a producer declares for one of its
// services.
//
// # There is no in-place update, and that is not a limitation to work around
//
// CreateServiceConfig is the only mutating RPC: there is no
// UpdateServiceConfig and no DeleteServiceConfig. Submission is
// whole-document, matching the server's own model - a config version is an
// immutable, versioned snapshot, and a new version simply replaces the
// previous one's metrics, metric rules, quota limits, monitored resources and
// billing wholesale, live immediately with no rollout or canary. So
// UpdateContext below does not try to compute a partial change: it builds the
// full ServiceConfig from the resource's current configuration, exactly as
// CreateContext does, and submits it as a new version, then points the
// resource's id at that new version. The old version is not deleted - it
// still exists and is still readable by name - it is simply no longer the
// newest. DeleteContext therefore only removes the resource from state:
// there is no API call that could delete a historical config version, and
// the service's config history exists independently of whether Terraform is
// still tracking it.
func resourceServiceManagementServiceConfig() *schema.Resource {
	return &schema.Resource{
		SchemaVersion: 1,

		Description: "A service config version: the metrics, metric rules, quota limits, " +
			"monitored resources and billing destinations a producer declares for one of its " +
			"services. Submission is whole-document and versioned - every apply, including an " +
			"in-place change, submits a brand new version carrying every field in this " +
			"configuration, which becomes the service's live config immediately. There is no " +
			"Rollout and no canary traffic split. Destroying this resource only removes it from " +
			"Terraform state: there is no API to delete a config version, and the version this " +
			"resource last submitted continues to exist, and to be the service's live config, " +
			"after the destroy.",

		CreateContext: withDiag(resourceServiceManagementServiceConfigCreate),
		ReadContext:   withDiag(resourceServiceManagementServiceConfigRead),
		UpdateContext: withDiag(resourceServiceManagementServiceConfigUpdate),
		DeleteContext: withDiag(resourceServiceManagementServiceConfigDelete),

		Importer: &schema.ResourceImporter{
			StateContext: resourceServiceManagementServiceConfigImportState,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(1 * time.Minute),
			Read:   schema.DefaultTimeout(30 * time.Second),
			Update: schema.DefaultTimeout(1 * time.Minute),
			Delete: schema.DefaultTimeout(30 * time.Second),
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:     schema.TypeString,
				Computed: true,
				Description: "The full resource name of this specific version, " +
					"`services/{service}/configs/{config}`. Changes on every apply, including an " +
					"in-place one, because every apply submits a new version.",
			},
			"create_time": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "When this version was submitted, RFC 3339 formatted.",
			},
			"service": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateServiceHostname(),
				Description: "The service this config version belongs to, by its API hostname, for " +
					"example `compute.cbws.cloud`. Changing it forces a new resource, since a config " +
					"version is forever tied to the service it was submitted under; it does not " +
					"force a new *version* the way other fields below do, since there is nothing to " +
					"version against the old service.",
			},
			"metric": {
				Type:     schema.TypeList,
				Optional: true,
				Description: "A named quantity this service reports or costs an operation against. " +
					"A metric that is never referenced by a metric_rule, quota_limit or billing " +
					"destination is still valid - a plain counter with no cost and no cap.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"metric_id": {
							Type:     schema.TypeString,
							Required: true,
							Description: "The last segment of the metric's resource name, for example " +
								"`c2-standard-4` or `requests`. Referenced elsewhere in this " +
								"configuration as `services/{service}/metrics/{metric_id}`.",
						},
						"display_name": {
							Type:     schema.TypeString,
							Required: true,
							Description: "Human readable, for example `c2-standard-4 machine-hour` " +
								"for a billed product, or `API requests` for a plain counter.",
						},
						"kind": {
							Type:         schema.TypeString,
							Required:     true,
							ValidateFunc: validation.StringInSlice([]string{"CURRENT", "DELTA", "TOTAL"}, false),
							Description: "Which resourceaccounting.cbws.xyz Account Usage variant a " +
								"reported value for this metric becomes: `CURRENT` for a standing " +
								"gauge, `DELTA` for an incremental change, or `TOTAL` for a running " +
								"total a reconciliation loop corrects.",
						},
						"monitored_resource_types": {
							Type:     schema.TypeSet,
							Optional: true,
							Elem:     &schema.Schema{Type: schema.TypeString},
							Description: "`type` values from this version's own `monitored_resource` " +
								"blocks that a reported value for this metric may be attached to. " +
								"Read-only metadata today; nothing in service-management attaches a " +
								"resource to a reported value yet.",
						},
						"unit": {
							Type:     schema.TypeString,
							Optional: true,
							Description: "The unit of the usage quantity resource accounting records for " +
								"this metric, which is what a price for it is stated against. For `DELTA` " +
								"and `TOTAL` it is the unit of the reported value, for example " +
								"`{request}` or `GiBy`. For `CURRENT` it is the unit after accumulation " +
								"over time: a metric that reports 1 while a machine exists declares `h`. " +
								"A subset of UCUM: base units `bit`, `By`, `s`, `min`, `h`, `d` and `1`, " +
								"SI and binary prefixes, `.` and `/`, and `{annotation}` labels, for " +
								"example `GiBy.h` or `k{request}`. Required on a billed metric, and " +
								"cannot change while the latest version bills the metric.",
						},
					},
				},
			},
			"metric_rule": {
				Type:     schema.TypeList,
				Optional: true,
				Description: "The cost an operation incurs against one or more metrics, resolved by " +
					"the operation's fully qualified method name.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"selector": {
							Type:     schema.TypeString,
							Required: true,
							Description: "The operation this rule prices, as a fully qualified method " +
								"name (for example `cbws.compute.v1alpha1.ComputeService.CreateMachine`), " +
								"or `*` for every method with no more specific rule of its own.",
						},
						"metric_cost": {
							Type:        schema.TypeList,
							Required:    true,
							Description: "What this operation costs, one entry per metric it debits.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"metric": {
										Type:     schema.TypeString,
										Required: true,
										Description: "The full resource name of the metric this costs, " +
											"`services/{service}/metrics/{metric_id}`.",
									},
									"cost": {
										Type:        schema.TypeInt,
										Required:    true,
										Description: "The amount this operation debits from `metric`.",
									},
								},
							},
						},
					},
				},
			},
			"quota_limit": {
				Type:     schema.TypeList,
				Optional: true,
				Description: "The maximum total cost CheckOperation or AllocateOperation admits " +
					"against one metric before refusing further requests.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"metric": {
							Type:     schema.TypeString,
							Required: true,
							Description: "The full resource name of the metric this limits, " +
								"`services/{service}/metrics/{metric_id}`.",
						},
						"default_limit": {
							Type:     schema.TypeInt,
							Required: true,
							Description: "The maximum total cost admitted against `metric` per " +
								"`duration`, or standing if `duration` is unset.",
						},
						"duration": {
							Type:     schema.TypeString,
							Optional: true,
							Description: "The window this limit resets over, as a duration string " +
								"such as `100s`, for a rate limit. Left unset, this is a standing cap " +
								"with no natural expiry.",
						},
					},
				},
			},
			"monitored_resource": {
				Type:     schema.TypeList,
				Optional: true,
				Description: "A monitored resource type: the kind of object a metric value or a " +
					"billing destination attaches to.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"type": {
							Type:     schema.TypeString,
							Required: true,
							Description: "The resource type, in the same `{service}/{Type}` format " +
								"every `google.api.resource` annotation on this platform already " +
								"uses, for example `compute.cbws.cloud/Machine`.",
						},
						"display_name": {
							Type:        schema.TypeString,
							Required:    true,
							Description: "Human readable, a Title Case noun phrase, for example `VM Instance`.",
						},
						"description": {
							Type:     schema.TypeString,
							Optional: true,
						},
						"label": {
							Type:     schema.TypeList,
							Optional: true,
							Description: "A label a value reported against this resource type " +
								"carries, for example a machine's zone or project.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"key": {
										Type:        schema.TypeString,
										Required:    true,
										Description: "The label's key, for example `zone`.",
									},
									"value_type": {
										Type:         schema.TypeString,
										Optional:     true,
										Default:      "STRING",
										ValidateFunc: validation.StringInSlice([]string{"STRING", "BOOL", "INT64"}, false),
										Description:  "The label value's type. Defaults to `STRING`.",
									},
									"description": {
										Type:     schema.TypeString,
										Optional: true,
									},
								},
							},
						},
					},
				},
			},
			"billing": {
				Type:     schema.TypeList,
				Optional: true,
				MaxItems: 1,
				Description: "Which of this version's metrics are billed, and against which " +
					"monitored resource. Left out, no metric in this version is billed.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"consumer_destination": {
							Type:     schema.TypeList,
							Required: true,
							Description: "One destination: a monitored resource type plus the " +
								"metrics billed against it. A metric may appear in at most one " +
								"destination.",
							Elem: &schema.Resource{
								Schema: map[string]*schema.Schema{
									"monitored_resource": {
										Type:     schema.TypeString,
										Required: true,
										Description: "One of this version's own `monitored_resource` " +
											"`type` values.",
									},
									"metric": {
										Type:     schema.TypeSet,
										Required: true,
										Elem:     &schema.Schema{Type: schema.TypeString},
										Description: "Full resource names of metrics billed against " +
											"`monitored_resource`. Each must be one of this version's " +
											"own `metric` blocks.",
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

func resourceServiceManagementServiceConfigCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	serviceName := d.Get("service").(string)

	log.Printf("[DEBUG]: Submitting new service config for %s", serviceName)

	serviceConfig, err := config.clientServiceManagement.CreateServiceConfig(ctx, serviceName, expandServiceConfig(d))
	if err != nil {
		return err
	}

	resourceServiceManagementServiceConfigData(serviceConfig, serviceName, d)

	return nil
}

func resourceServiceManagementServiceConfigRead(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	serviceName := d.Get("service").(string)

	log.Printf("[DEBUG]: Getting service config %s", d.Id())

	serviceConfig, err := config.clientServiceManagement.GetServiceConfig(ctx, d.Id())
	if err != nil {
		if e, ok := status.FromError(err); ok && e.Code() == codes.NotFound {
			log.Printf("[WARN] Removing service config %s because it's gone", d.Id())
			d.SetId("")

			return nil
		}

		return err
	}

	resourceServiceManagementServiceConfigData(serviceConfig, serviceName, d)

	return nil
}

// resourceServiceManagementServiceConfigUpdate submits a brand new version
// rather than attempting a partial change - see the resource's own top
// comment for why there is no narrower update to make here. Every field in
// the schema is therefore read fresh from the configuration, the same as
// Create does, not diffed against the prior version.
func resourceServiceManagementServiceConfigUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) error {
	config := meta.(*Config)
	serviceName := d.Get("service").(string)

	log.Printf("[DEBUG]: Submitting new service config version for %s", serviceName)

	serviceConfig, err := config.clientServiceManagement.CreateServiceConfig(ctx, serviceName, expandServiceConfig(d))
	if err != nil {
		return err
	}

	resourceServiceManagementServiceConfigData(serviceConfig, serviceName, d)

	return nil
}

// resourceServiceManagementServiceConfigDelete only removes the resource from
// state. There is no DeleteServiceConfig RPC, and the version this resource
// last submitted continues to exist, and to be the service's live config,
// after this runs.
func resourceServiceManagementServiceConfigDelete(_ context.Context, d *schema.ResourceData, _ interface{}) error {
	log.Printf("[DEBUG]: Removing service config %s from state only - there is no delete API for a config version", d.Id())
	d.SetId("")

	return nil
}

func resourceServiceManagementServiceConfigImportState(ctx context.Context, d *schema.ResourceData, meta interface{}) ([]*schema.ResourceData, error) {
	config := meta.(*Config)

	parts := strings.Split(d.Id(), "/")
	if len(parts) != 4 || parts[0] != "services" || parts[2] != "configs" {
		return nil, status.Error(codes.InvalidArgument,
			"id should be in format of services/{service}/configs/{config}")
	}
	serviceName := parts[1]

	serviceConfig, err := config.clientServiceManagement.GetServiceConfig(ctx, d.Id())
	if err != nil {
		return nil, err
	}

	d.Set("service", serviceName)
	resourceServiceManagementServiceConfigData(serviceConfig, serviceName, d)

	return []*schema.ResourceData{d}, nil
}

func expandServiceConfig(d *schema.ResourceData) *pb.ServiceConfig {
	serviceConfig := &pb.ServiceConfig{}

	for _, raw := range d.Get("metric").([]interface{}) {
		m := raw.(map[string]interface{})
		serviceConfig.Metrics = append(serviceConfig.Metrics, &pb.Metric{
			MetricId:               m["metric_id"].(string),
			DisplayName:            m["display_name"].(string),
			Kind:                   pb.UsageKind(pb.UsageKind_value["USAGE_KIND_"+m["kind"].(string)]),
			MonitoredResourceTypes: expandStringSet(m["monitored_resource_types"].(*schema.Set)),
			Unit:                   m["unit"].(string),
		})
	}

	for _, raw := range d.Get("metric_rule").([]interface{}) {
		r := raw.(map[string]interface{})
		rule := &pb.MetricRule{Selector: r["selector"].(string)}
		for _, rawCost := range r["metric_cost"].([]interface{}) {
			c := rawCost.(map[string]interface{})
			rule.MetricCosts = append(rule.MetricCosts, &servicecontrolpb.MetricCost{
				Metric: c["metric"].(string),
				Cost:   int64(c["cost"].(int)),
			})
		}
		serviceConfig.MetricRules = append(serviceConfig.MetricRules, rule)
	}

	for _, raw := range d.Get("quota_limit").([]interface{}) {
		q := raw.(map[string]interface{})
		limit := &pb.QuotaLimit{
			Metric:       q["metric"].(string),
			DefaultLimit: int64(q["default_limit"].(int)),
		}
		if durationStr := q["duration"].(string); durationStr != "" {
			parsed, err := time.ParseDuration(durationStr)
			if err == nil {
				limit.Duration = durationpb.New(parsed)
			}
		}
		serviceConfig.QuotaLimits = append(serviceConfig.QuotaLimits, limit)
	}

	for _, raw := range d.Get("monitored_resource").([]interface{}) {
		r := raw.(map[string]interface{})
		descriptor := &pb.MonitoredResourceDescriptor{
			Type:        r["type"].(string),
			DisplayName: r["display_name"].(string),
			Description: r["description"].(string),
		}
		for _, rawLabel := range r["label"].([]interface{}) {
			l := rawLabel.(map[string]interface{})
			descriptor.Labels = append(descriptor.Labels, &pb.LabelDescriptor{
				Key:         l["key"].(string),
				ValueType:   pb.LabelDescriptor_ValueType(pb.LabelDescriptor_ValueType_value["VALUE_TYPE_"+l["value_type"].(string)]),
				Description: l["description"].(string),
			})
		}
		serviceConfig.MonitoredResources = append(serviceConfig.MonitoredResources, descriptor)
	}

	if billingList := d.Get("billing").([]interface{}); len(billingList) == 1 {
		b := billingList[0].(map[string]interface{})
		billing := &pb.Billing{}
		for _, rawDest := range b["consumer_destination"].([]interface{}) {
			dest := rawDest.(map[string]interface{})
			billing.ConsumerDestinations = append(billing.ConsumerDestinations, &pb.Billing_BillingDestination{
				MonitoredResource: dest["monitored_resource"].(string),
				Metrics:           expandStringSet(dest["metric"].(*schema.Set)),
			})
		}
		serviceConfig.Billing = billing
	}

	return serviceConfig
}

// resourceServiceManagementServiceConfigData writes a config version into
// state. Field access rather than the generated getters on sc itself:
// ServiceConfig is a defined type over *pb.ServiceConfig (the same shape as
// service_management.Service), so it carries the fields but not the methods.
// Nested messages reached through those fields (Metric, MetricRule, and so
// on) are genuine *pb.X pointers and keep their getters.
func resourceServiceManagementServiceConfigData(sc service_management.ServiceConfig, serviceName string, d *schema.ResourceData) {
	d.SetId(sc.Name)
	d.Set("name", sc.Name)
	d.Set("service", serviceName)
	d.Set("create_time", sc.CreateTime.AsTime().Format(time.RFC3339))

	var metrics []interface{}
	for _, m := range sc.Metrics {
		metrics = append(metrics, map[string]interface{}{
			"metric_id":                m.GetMetricId(),
			"display_name":             m.GetDisplayName(),
			"kind":                     strings.TrimPrefix(m.GetKind().String(), "USAGE_KIND_"),
			"monitored_resource_types": m.GetMonitoredResourceTypes(),
			"unit":                     m.GetUnit(),
		})
	}
	d.Set("metric", metrics)

	var rules []interface{}
	for _, r := range sc.MetricRules {
		var costs []interface{}
		for _, c := range r.GetMetricCosts() {
			costs = append(costs, map[string]interface{}{
				"metric": c.GetMetric(),
				"cost":   c.GetCost(),
			})
		}
		rules = append(rules, map[string]interface{}{
			"selector":    r.GetSelector(),
			"metric_cost": costs,
		})
	}
	d.Set("metric_rule", rules)

	var limits []interface{}
	for _, q := range sc.QuotaLimits {
		limit := map[string]interface{}{
			"metric":        q.GetMetric(),
			"default_limit": q.GetDefaultLimit(),
		}
		if q.GetDuration() != nil {
			limit["duration"] = q.GetDuration().AsDuration().String()
		}
		limits = append(limits, limit)
	}
	d.Set("quota_limit", limits)

	var resources []interface{}
	for _, r := range sc.MonitoredResources {
		var labels []interface{}
		for _, l := range r.GetLabels() {
			labels = append(labels, map[string]interface{}{
				"key":         l.GetKey(),
				"value_type":  strings.TrimPrefix(l.GetValueType().String(), "VALUE_TYPE_"),
				"description": l.GetDescription(),
			})
		}
		resources = append(resources, map[string]interface{}{
			"type":         r.GetType(),
			"display_name": r.GetDisplayName(),
			"description":  r.GetDescription(),
			"label":        labels,
		})
	}
	d.Set("monitored_resource", resources)

	if b := sc.Billing; b != nil {
		var destinations []interface{}
		for _, dest := range b.GetConsumerDestinations() {
			destinations = append(destinations, map[string]interface{}{
				"monitored_resource": dest.GetMonitoredResource(),
				"metric":             dest.GetMetrics(),
			})
		}
		d.Set("billing", []interface{}{
			map[string]interface{}{"consumer_destination": destinations},
		})
	} else {
		d.Set("billing", nil)
	}
}
