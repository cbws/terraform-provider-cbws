package cbws

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// Every autoscaler setting is a string in this schema, including the flags and
// the fraction, and that is the one thing to understand before reading the rest
// of this file.
//
// The API distinguishes a setting a cluster names from one it does not, and the
// difference is what the whole block means: an absent setting runs the
// platform's default for the cluster's Kubernetes version, and the defaults
// move between versions. Two of the flags default to true, so unset and false
// are different answers; zero is a value a cluster can deliberately hold for
// the fraction and for several of the durations. A TypeBool that is not set
// reads as false and a TypeInt as zero, so neither can carry the absence, and a
// schema that mixed the two spellings would leave a reader working out which
// settings lose it. The empty string is therefore how every setting here says
// "not named", uniformly.

// autoscalerKind says what sort of value a setting takes, which decides how it
// is validated and how two spellings of one value are compared.
type autoscalerKind int

const (
	kindDuration autoscalerKind = iota + 1
	kindFraction
	kindExpander
	kindBoolean
)

// autoscalerSetting is one row of what the API publishes about a setting: the
// value it takes, the range it has to fall in, and how it is read off and
// written onto the message.
type autoscalerSetting struct {
	setting     k8s.AutoscalerSetting
	kind        autoscalerKind
	description string

	// min and max bound a numeric setting, inclusive at both ends, and mean
	// nothing for a setting whose kind is not numeric. They are the bounds the
	// API publishes; the service enforces them whatever this schema says, and
	// checking here only moves the refusal from apply time to plan time.
	min, max float64

	// get renders what the message holds for this setting, or the empty string
	// when it holds nothing.
	get func(*k8spb.Cluster_ControlPlane_ClusterAutoscaler) string

	// set writes a value onto the message. It is never called with the empty
	// string: that is the caller naming the setting with nothing to write,
	// which is what returns it to the platform's default.
	set func(*k8spb.Cluster_ControlPlane_ClusterAutoscaler, string) error
}

// autoscalerSettings is every setting the API offers on the component that adds
// and removes nodes, in the order the API declares them.
var autoscalerSettings = []autoscalerSetting{
	{
		setting: k8s.SettingScaleDownUnneededTime,
		kind:    kindDuration,
		min:     float64(time.Minute), max: float64(time.Hour),
		description: "How long a node must be a candidate for removal before it is removed. " +
			"Raising it makes the cluster tolerate idle capacity for longer in exchange for " +
			"removing fewer nodes it is about to need again. Between `1m` and `1h`; left unset " +
			"the platform's default, currently 10 minutes, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetScaleDownUnneededTime())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.ScaleDownUnneededTime = d

			return err
		},
	},
	{
		setting: k8s.SettingScaleDownDelayAfterAdd,
		kind:    kindDuration,
		min:     float64(time.Minute), max: float64(time.Hour),
		description: "How long after a node is added before any node may be removed. It " +
			"suppresses removal across the whole cluster rather than only for the node that was " +
			"added, so work arriving in waves does not have capacity taken away between them. " +
			"Between `1m` and `1h`; left unset the platform's default, currently 10 minutes, " +
			"applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetScaleDownDelayAfterAdd())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.ScaleDownDelayAfterAdd = d

			return err
		},
	},
	{
		setting: k8s.SettingScaleDownUtilizationThreshold,
		kind:    kindFraction,
		min:     0, max: 0.9,
		description: "The fraction of a node's requested capacity below which it is considered " +
			"under-utilized, as a decimal such as `\"0.3\"`. It is measured against what the " +
			"node's pods request rather than what they consume. `\"0\"` is meaningful and means " +
			"no node is ever under-utilized, which leaves nodes to be removed only when they are " +
			"entirely empty. Between `\"0\"` and `\"0.9\"`; left unset the platform's default, " +
			"currently 0.5, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			if a.ScaleDownUtilizationThreshold == nil {
				return ""
			}

			return strconv.FormatFloat(a.GetScaleDownUtilizationThreshold(), 'g', -1, 64)
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			fraction, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return fmt.Errorf("%q is not a decimal fraction", v)
			}
			a.ScaleDownUtilizationThreshold = proto.Float64(fraction)

			return nil
		},
	},
	{
		setting: k8s.SettingExpander,
		kind:    kindExpander,
		description: "Which node the cluster adds when more than one node pool could take the " +
			"pods that are waiting, one of `EXPANDER_RANDOM`, `EXPANDER_LEAST_WASTE`, " +
			"`EXPANDER_MOST_PODS` or `EXPANDER_PRIORITY`. It has no effect when only one pool " +
			"could. Left unset the rule is the component's own, and which rule that is depends " +
			"on the version of it a cluster runs, so a cluster that depends on a particular rule " +
			"names it here rather than inheriting one.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			if a.GetExpander() == k8spb.Cluster_ControlPlane_ClusterAutoscaler_EXPANDER_UNSPECIFIED {
				return ""
			}

			return a.GetExpander().String()
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			value, known := k8spb.Cluster_ControlPlane_ClusterAutoscaler_Expander_value[v]
			if !known || value == int32(k8spb.Cluster_ControlPlane_ClusterAutoscaler_EXPANDER_UNSPECIFIED) {
				return fmt.Errorf("%q is not one of the rules this platform offers", v)
			}
			a.Expander = k8spb.Cluster_ControlPlane_ClusterAutoscaler_Expander(value)

			return nil
		},
	},
	{
		setting: k8s.SettingMaxGracefulTermination,
		kind:    kindDuration,
		min:     0, max: float64(time.Hour),
		description: "How long the cluster waits for a node's pods to shut down before the node " +
			"is removed anyway. A pod that has not finished by then is stopped rather than " +
			"waited on, so this is a ceiling on the delay a badly behaved workload can add to a " +
			"scale-down and not a guarantee offered to it. `0s` is meaningful and means pods are " +
			"not waited for at all. Up to `1h`, and a value that is not a whole number of " +
			"seconds is refused; left unset the platform's default, currently 10 minutes, " +
			"applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetMaxGracefulTermination())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.MaxGracefulTermination = d

			return err
		},
	},
	{
		setting: k8s.SettingScaleDownDelayAfterDelete,
		kind:    kindDuration,
		min:     0, max: float64(time.Hour),
		description: "How long after a node is removed before any node may be removed again. Up " +
			"to `1h`. Left unset it follows the interval at which the cluster is examined, which " +
			"the platform sets and does not publish, so there is no number to quote for the " +
			"default here.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetScaleDownDelayAfterDelete())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.ScaleDownDelayAfterDelete = d

			return err
		},
	},
	{
		setting: k8s.SettingScaleDownDelayAfterFailure,
		kind:    kindDuration,
		min:     0, max: float64(time.Hour),
		description: "How long after a failed removal before any node may be removed again. A " +
			"removal fails when a node cannot be drained in the time allowed, which is usually " +
			"not a momentary condition, so this is the interval at which the cluster retries " +
			"against it. Up to `1h`; left unset the platform's default, currently 3 minutes, " +
			"applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetScaleDownDelayAfterFailure())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.ScaleDownDelayAfterFailure = d

			return err
		},
	},
	{
		setting: k8s.SettingScaleDownUnreadyTime,
		kind:    kindDuration,
		min:     float64(time.Minute), max: float64(2 * time.Hour),
		description: "How long a node that is not ready may remain before it is removed. It " +
			"governs nodes that came up and stopped working rather than nodes that are healthy " +
			"and idle, so it trades how long a node is given to recover against how long the " +
			"cluster carries capacity it cannot schedule on. Between `1m` and `2h`; left unset " +
			"the platform's default, currently 20 minutes, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetScaleDownUnreadyTime())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.ScaleDownUnreadyTime = d

			return err
		},
	},
	{
		setting: k8s.SettingSkipNodesWithLocalStorage,
		kind:    kindBoolean,
		description: "Whether a node running a pod with an `emptyDir` or `hostPath` volume is " +
			"left alone, as `\"true\"` or `\"false\"`. It is the most frequent reason a cluster " +
			"does not scale down at all, and the cost of `\"false\"` is exactly that: such pods " +
			"are evicted with their data. Left unset the platform's default, currently on, " +
			"applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingBool(a.SkipNodesWithLocalStorage)
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			value, err := parseSettingBool(v)
			a.SkipNodesWithLocalStorage = value

			return err
		},
	},
	{
		setting: k8s.SettingSkipNodesWithSystemPods,
		kind:    kindBoolean,
		description: "Whether a node running a pod from `kube-system` is left alone, as " +
			"`\"true\"` or `\"false\"`. With it on, a single `kube-system` pod without a " +
			"disruption budget keeps its node for as long as it runs; with it off such a node " +
			"can be removed, so a workload that belongs in `kube-system` and cannot tolerate " +
			"eviction needs a disruption budget of its own rather than this setting. Left unset " +
			"the platform's default, currently on, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingBool(a.SkipNodesWithSystemPods)
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			value, err := parseSettingBool(v)
			a.SkipNodesWithSystemPods = value

			return err
		},
	},
	{
		setting: k8s.SettingIgnoreDaemonSetsUtilization,
		kind:    kindBoolean,
		description: "Whether the resources DaemonSet pods request are left out of a node's " +
			"utilization, as `\"true\"` or `\"false\"`. Counting them lets a node carrying " +
			"nothing but DaemonSets still read as used and stay; leaving them out measures only " +
			"the workloads scheduled onto the node, which is what " +
			"`scale_down_utilization_threshold` is usually meant to be measuring. Left unset the " +
			"platform's default, currently off, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingBool(a.IgnoreDaemonsetsUtilization)
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			value, err := parseSettingBool(v)
			a.IgnoreDaemonsetsUtilization = value

			return err
		},
	},
	{
		setting: k8s.SettingMaxNodeProvisionTime,
		kind:    kindDuration,
		min:     float64(time.Minute), max: float64(2 * time.Hour),
		description: "How long a node is given to register with the cluster before the attempt " +
			"is abandoned and the machine removed. It bounds how long a pool that cannot produce " +
			"a working node keeps trying, so the right value follows how long a machine takes to " +
			"be built and reach the network rather than anything about the workload. Between " +
			"`1m` and `2h`; left unset the platform's default, currently 15 minutes, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetMaxNodeProvisionTime())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.MaxNodeProvisionTime = d

			return err
		},
	},
	{
		setting: k8s.SettingNewPodScaleUpDelay,
		kind:    kindDuration,
		min:     0, max: float64(time.Hour),
		description: "How long a pod must be unschedulable before it is allowed to cause a node " +
			"to be added. Raising it makes the cluster wait, which suits work that arrives in " +
			"bursts and finishes quickly and costs every other workload that delay before it " +
			"gets a node. Up to `1h`; left unset the platform's default, currently no delay at " +
			"all, applies.",
		get: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler) string {
			return formatSettingDuration(a.GetNewPodScaleUpDelay())
		},
		set: func(a *k8spb.Cluster_ControlPlane_ClusterAutoscaler, v string) error {
			d, err := parseSettingDuration(v)
			a.NewPodScaleUpDelay = d

			return err
		},
	},
}

// controlPlaneSchema is the cluster's `control_plane` block.
//
// Optional and Computed, so that a configuration which names no block leaves
// the cluster's settings where they are rather than proposing to clear them. A
// configuration that does name the block owns it: a setting the block leaves
// out is one the cluster is being asked not to name, and it goes back to the
// platform's default.
func controlPlaneSchema(forDataSource bool) *schema.Schema {
	settings := make(map[string]*schema.Schema, len(autoscalerSettings))
	for _, setting := range autoscalerSettings {
		settings[string(setting.setting)] = autoscalerSettingSchema(setting, forDataSource)
	}

	autoscaler := &schema.Schema{
		Type:     schema.TypeList,
		MaxItems: 1,
		Description: "How the cluster decides to add and remove nodes. This is the behaviour of " +
			"the component, which is one setting for the whole cluster; how far an individual " +
			"pool may grow or shrink is `autoscaling` on `cbws_k8s_node_pool`.",
		Elem: &schema.Resource{Schema: settings},
	}

	block := &schema.Schema{
		Type:     schema.TypeList,
		MaxItems: 1,
		Description: "How the programs that run this cluster behave, as opposed to anything " +
			"scheduled onto it. A setting left out of the block is one the cluster does not " +
			"name, and it runs the platform's default for the cluster's Kubernetes version; " +
			"those defaults move between versions, so leaving a setting out is not the same as " +
			"writing the value the default happens to have today.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{"cluster_autoscaler": autoscaler}},
	}

	if forDataSource {
		autoscaler.Computed = true
		block.Computed = true
		block.MaxItems = 0
		autoscaler.MaxItems = 0

		return block
	}

	autoscaler.Optional = true
	autoscaler.Computed = true
	block.Optional = true
	block.Computed = true

	return block
}

func autoscalerSettingSchema(setting autoscalerSetting, forDataSource bool) *schema.Schema {
	s := &schema.Schema{
		Type:        schema.TypeString,
		Description: setting.description,
	}

	if forDataSource {
		s.Computed = true

		return s
	}

	s.Optional = true
	s.ValidateFunc = validateAutoscalerSetting(setting)
	s.DiffSuppressFunc = suppressAutoscalerSettingSpelling(setting)

	return s
}

// validateAutoscalerSetting refuses at plan time a value the service would
// refuse at apply time. The service is the authority either way; this only
// moves the answer to where it is cheap to act on.
func validateAutoscalerSetting(setting autoscalerSetting) schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errs []error) {
		value, _ := v.(string)
		if value == "" {
			return
		}

		// The setters write onto a message as well as parse, so they are given
		// one to throw away rather than the one an apply will send.
		if err := setting.set(&k8spb.Cluster_ControlPlane_ClusterAutoscaler{}, value); err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", k, err))

			return
		}

		number, ok := settingAsNumber(setting, value)
		if !ok {
			return
		}
		if number < setting.min || number > setting.max {
			errs = append(errs, fmt.Errorf("%q (%q) is outside %s to %s",
				k, value, formatBound(setting, setting.min), formatBound(setting, setting.max)))
		}

		return
	}
}

// suppressAutoscalerSettingSpelling stops two spellings of one value from
// reading as a change.
//
// A duration goes out however it was written and comes back as the largest
// whole unit that describes it, so a configuration saying `600s` would
// otherwise differ from the `10m` every refresh reports, forever. The same
// holds for a fraction written as `0.50`.
func suppressAutoscalerSettingSpelling(setting autoscalerSetting) schema.SchemaDiffSuppressFunc {
	return func(k, old, new string, d *schema.ResourceData) bool {
		if old == "" || new == "" {
			return false
		}

		oldNumber, oldOK := settingAsNumber(setting, old)
		newNumber, newOK := settingAsNumber(setting, new)

		return oldOK && newOK && oldNumber == newNumber
	}
}

// settingAsNumber renders a numeric setting's value as a number, and reports
// whether the setting has one. A flag and an expander do not.
func settingAsNumber(setting autoscalerSetting, value string) (float64, bool) {
	switch setting.kind {
	case kindDuration:
		duration, err := time.ParseDuration(value)
		if err != nil {
			return 0, false
		}

		return float64(duration), true

	case kindFraction:
		fraction, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return 0, false
		}

		return fraction, true

	default:
		return 0, false
	}
}

func formatBound(setting autoscalerSetting, bound float64) string {
	if setting.kind == kindDuration {
		return formatDuration(time.Duration(bound))
	}

	return strconv.FormatFloat(bound, 'g', -1, 64)
}

// expandControlPlane reads the autoscaler settings a configuration names, and
// reports which of them it named.
//
// The two go together everywhere they are used: the message carries the values
// and the list of names is what the update mask carries, and a value the mask
// does not name is dropped by the service rather than written.
func expandControlPlane(v interface{}) (*k8spb.Cluster_ControlPlane_ClusterAutoscaler, []k8s.AutoscalerSetting, error) {
	block := singleBlock(v)
	if block == nil {
		return nil, nil, nil
	}

	autoscaler := singleBlock(block["cluster_autoscaler"])
	if autoscaler == nil {
		return nil, nil, nil
	}

	settings := &k8spb.Cluster_ControlPlane_ClusterAutoscaler{}
	named := make([]k8s.AutoscalerSetting, 0, len(autoscalerSettings))
	for _, setting := range autoscalerSettings {
		value, _ := autoscaler[string(setting.setting)].(string)
		if value == "" {
			continue
		}
		if err := setting.set(settings, value); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", setting.setting, err)
		}

		named = append(named, setting.setting)
	}

	return settings, named, nil
}

// flattenControlPlane renders the settings a cluster names as the nested
// single-element lists the schema stores.
//
// A cluster that names nothing still has a block, holding an empty string for
// every setting. That is the response's own distinction kept intact: the API
// answers a read with an empty message when the settings were read and the
// cluster names none of them, and with no message at all when nobody looked.
func flattenControlPlane(controlPlane *k8spb.Cluster_ControlPlane) []interface{} {
	if controlPlane == nil {
		return []interface{}{}
	}

	// A control plane naming no component at all carries no autoscaler message,
	// and the getters read presence off the message's own fields rather than
	// through the generated accessors, which cannot tell unset from zero. They
	// are handed an empty message rather than nil so that every setting reports
	// itself unnamed instead of the whole read panicking on the one cluster
	// shape that is most ordinary.
	settings := controlPlane.GetClusterAutoscaler()
	if settings == nil {
		settings = &k8spb.Cluster_ControlPlane_ClusterAutoscaler{}
	}

	autoscaler := map[string]interface{}{}
	for _, setting := range autoscalerSettings {
		autoscaler[string(setting.setting)] = setting.get(settings)
	}

	return []interface{}{
		map[string]interface{}{
			"cluster_autoscaler": []interface{}{autoscaler},
		},
	}
}

// singleBlock reads the one element of a MaxItems-1 block, or nil when the
// block is absent or empty.
func singleBlock(v interface{}) map[string]interface{} {
	blocks, ok := v.([]interface{})
	if !ok || len(blocks) == 0 || blocks[0] == nil {
		return nil
	}

	block, ok := blocks[0].(map[string]interface{})
	if !ok {
		return nil
	}

	return block
}

func formatSettingDuration(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}

	return formatDuration(d.AsDuration())
}

func parseSettingDuration(v string) (*durationpb.Duration, error) {
	duration, err := time.ParseDuration(v)
	if err != nil {
		return nil, fmt.Errorf("%q is not a duration, for example \"10m\"", v)
	}

	return durationpb.New(duration), nil
}

func formatSettingBool(held *bool) string {
	if held == nil {
		return ""
	}

	return strconv.FormatBool(*held)
}

func parseSettingBool(v string) (*bool, error) {
	// strconv.ParseBool also takes "1", "t", "T", "TRUE" and the rest, which
	// would give one setting several spellings that the value read back never
	// matches. Two words, and the diff is stable.
	switch v {
	case "true":
		return proto.Bool(true), nil
	case "false":
		return proto.Bool(false), nil
	default:
		return nil, fmt.Errorf("%q is not %q or %q", v, "true", "false")
	}
}

// formatDuration writes a duration as the largest whole unit that describes it
// exactly, which is how the API writes one back. A configuration saying "10m"
// therefore matches what the next refresh reports.
func formatDuration(d time.Duration) string {
	switch {
	case d == 0:
		return "0s"
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	default:
		return strings.TrimSuffix(d.String(), "0s")
	}
}
