package cbws

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
)

// loggingComponents are the control plane programs whose logs CBWS can collect.
//
// The set is closed and holds what CBWS runs and can reach. A component running
// on the customer's own nodes is not among them, because its logs are already
// readable from inside the cluster and nothing has to be copied for anyone to
// see them.
var loggingComponents = []k8spb.Cluster_ControlPlaneLogging_Component{
	k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_APISERVER,
	k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_CONTROLLER_MANAGER,
	k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_SCHEDULER,
	k8spb.Cluster_ControlPlaneLogging_COMPONENT_CLUSTER_AUTOSCALER,
	k8spb.Cluster_ControlPlaneLogging_COMPONENT_KONNECTIVITY_SERVER,
}

// loggingComponentNames spells the components the way the API does, which is
// what the schema validates against and what a configuration writes.
func loggingComponentNames() []string {
	names := make([]string, 0, len(loggingComponents))
	for _, component := range loggingComponents {
		names = append(names, component.String())
	}

	return names
}

// controlPlaneLoggingSchema is the set of components whose logs are collected
// into the cluster's project.
//
// It is a set rather than a list because the API attaches no meaning to the
// order and treats a component named twice as named once.
//
// It is Optional without Computed, unlike the control plane settings beside it.
// Those default to whatever the platform picks for a Kubernetes version, so the
// provider cannot know what an omitted setting resolves to and has to let the
// read fill it in. This default is fixed and known: collecting nothing. Marking
// it Computed as well would make an emptied set indistinguishable from an
// absent one and leave a practitioner unable to turn collection off at all.
func controlPlaneLoggingSchema(forDataSource bool) *schema.Schema {
	block := &schema.Schema{
		Type: schema.TypeSet,
		Elem: &schema.Schema{
			Type:         schema.TypeString,
			ValidateFunc: validation.StringInSlice(loggingComponentNames(), false),
		},
		Description: "The control plane components whose logs are collected into this cluster's " +
			"project, where they are read with the logging API like any other log, retained " +
			"for as long as the project retains logs, and billed the same way. Defaults to " +
			"collecting nothing.\n\n" +
			"One of `COMPONENT_KUBE_APISERVER`, `COMPONENT_KUBE_CONTROLLER_MANAGER`, " +
			"`COMPONENT_KUBE_SCHEDULER`, `COMPONENT_CLUSTER_AUTOSCALER` or " +
			"`COMPONENT_KONNECTIVITY_SERVER`. They differ by orders of magnitude in how much " +
			"they say, so naming one is a decision about cost as much as about visibility; " +
			"`COMPONENT_KONNECTIVITY_SERVER` is by far the loudest, saying almost nothing " +
			"while a control plane runs and thousands of lines each time one starts.\n\n" +
			"Collection does not change how a component runs and does not replace the control " +
			"plane, which is what separates this from `control_plane`. Entries already written " +
			"are not removed by dropping a component from the set.",
	}

	if forDataSource {
		block.Computed = true

		return block
	}

	block.Optional = true

	return block
}

// expandControlPlaneLogging reads the components a configuration names.
//
// An empty set and an absent one are the same request, to collect nothing,
// which is what the API does with an empty list.
func expandControlPlaneLogging(v interface{}) []k8spb.Cluster_ControlPlaneLogging_Component {
	set, ok := v.(*schema.Set)
	if !ok {
		return nil
	}

	byName := make(map[string]k8spb.Cluster_ControlPlaneLogging_Component, len(loggingComponents))
	for _, component := range loggingComponents {
		byName[component.String()] = component
	}

	// Built in the order the API declares them rather than the order the set
	// happens to iterate in, so that the same configuration sends the same
	// request twice running.
	named := make(map[string]bool, set.Len())
	for _, raw := range set.List() {
		name, ok := raw.(string)
		if !ok {
			continue
		}
		named[name] = true
	}

	components := make([]k8spb.Cluster_ControlPlaneLogging_Component, 0, len(named))
	for _, component := range loggingComponents {
		if named[component.String()] {
			components = append(components, component)
		}
	}

	return components
}

// flattenControlPlaneLogging renders the collected components as the set of
// strings the schema stores.
func flattenControlPlaneLogging(logging *k8spb.Cluster_ControlPlaneLogging) []interface{} {
	collected := logging.GetComponents()
	components := make([]interface{}, 0, len(collected))
	for _, component := range collected {
		components = append(components, component.String())
	}

	return components
}
