package cbws

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/protobuf/proto"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// accessSettings are the cluster's access settings, in the order the API
// declares them. Each is named individually in an update mask, because `access`
// is refused as a path in its own right.
var accessSettings = []k8s.AccessSetting{
	k8s.SettingAuthentication,
	k8s.SettingRoleBindings,
	k8s.SettingIamAuthorization,
}

// accessDefaults are the values in force for a cluster that has never named a
// setting. Unlike the control plane settings, these do not move with the
// Kubernetes version, which is what makes them safe to write into a schema and
// to fall back on when a read leaves one out.
var accessDefaults = map[k8s.AccessSetting]bool{
	k8s.SettingAuthentication:   false,
	k8s.SettingRoleBindings:     true,
	k8s.SettingIamAuthorization: false,
}

// accessSchema is whether a principal signs in to the cluster with their
// platform identity, what that identity may do once it is in, and how much of
// that is decided outside the cluster.
//
// The settings are strings holding "true" or "false" rather than booleans, for
// the reason the control plane settings are: a boolean has no third state, so
// an attribute the configuration never wrote would be indistinguishable from
// one written false, and a block naming one setting would silently write false
// over the other two. The empty string is what "this configuration does not
// name the setting" needs to be.
//
// Unlike the autoscaler's settings they are Computed as well as Optional,
// because the two APIs answer a read differently. A control plane setting a
// cluster never named comes back absent, so the provider can report it as unset
// and leave it alone. An access setting always comes back holding the value in
// force, never absent, so without Computed a configuration that names one
// setting would show the other two changing on every plan.
//
// The three are separate attributes rather than one mode naming the
// combinations, following the API, so that a setting added later composes with
// what is here instead of re-cutting a list of modes.
func accessSchema(forDataSource bool) *schema.Schema {
	settings := map[string]*schema.Schema{
		string(k8s.SettingAuthentication): {
			Type: schema.TypeString,
			Description: "Whether a principal may sign in to this cluster with their platform " +
				"identity, as `\"true\"` or `\"false\"`. Left unset, `\"false\"` applies, " +
				"which means the cluster has never heard of " +
				"accounts and the only way in is a credential handed out of band, which IAM " +
				"neither governs nor revokes.\n\n" +
				"With it on, a token no other authenticator recognises is offered to accounts, " +
				"and the principal behind it arrives carrying the Kubernetes groups their IAM " +
				"bindings on this cluster earn them: `cbws:cluster-admin`, `cbws:edit` or " +
				"`cbws:view`. A principal holding no tier is refused rather than admitted with " +
				"nothing. Service account tokens and client certificates are still verified " +
				"inside the cluster, so nothing already running in it gains a dependency on " +
				"this.\n\n" +
				"Changing this changes the API server's arguments and so replaces the control " +
				"plane.",
		},
		string(k8s.SettingRoleBindings): {
			Type: schema.TypeString,
			Description: "Whether the cluster is given bindings for the access tiers, or binds " +
				"those groups itself, as `\"true\"` or `\"false\"`. Left unset, `\"true\"` " +
				"applies, the one setting here that is on by default.\n\n" +
				"On, it installs one cluster-scoped `ClusterRoleBinding` per tier, each binding " +
				"a group to the built-in `ClusterRole` of the same name, so a tier promises " +
				"exactly what the built-in role already grants. Off, the groups still arrive on " +
				"every request and grant nothing until the cluster binds them to roles of its " +
				"own, which is the point of the switch: a tier bound in both places has no " +
				"single answer to what it grants.\n\n" +
				"What the edit tier reaches is worth knowing before granting it. The built-in " +
				"`edit` role carries `secrets`, `serviceaccounts` including `impersonate`, and " +
				"create on `serviceaccounts/token`, in every namespace. Each is an escalation " +
				"path reaching whatever those identities are themselves bound to, so `edit` " +
				"should not be relied on as a boundary beneath the admin tier; a cluster that " +
				"needs one turns this off and binds `cbws:edit` to a role of its own.\n\n" +
				"This writes objects inside the cluster and passes nothing to the programs that " +
				"run it, so changing it does not replace the control plane. It describes what " +
				"happens while `authentication` is on; with that off, no bindings are installed " +
				"whatever this holds.",
		},
		string(k8s.SettingIamAuthorization): {
			Type: schema.TypeString,
			Description: "Whether IAM is added as an authorizer, rather than the cluster's own " +
				"rules deciding alone, as `\"true\"` or `\"false\"`. Left unset, `\"false\"` " +
				"applies.\n\n" +
				"On, IAM is consulted after RBAC. Authorizers are asked in order and the first " +
				"allow wins, so anything RBAC already permits never reaches IAM: this can only " +
				"widen what a principal may do and can never narrow a grant the cluster made. " +
				"What it buys is a refusal naming the permission that was missing rather than " +
				"only the resource, and an IAM decision recorded for each request the authorizer " +
				"is consulted about.\n\n" +
				"It requires `authentication`, since an authorizer is only ever asked about a " +
				"principal some authenticator already accepted, and setting it without is " +
				"refused. Changing it changes the API server's arguments and so replaces the " +
				"control plane.",
		},
	}

	block := &schema.Schema{
		Type:     schema.TypeList,
		MaxItems: 1,
		Elem:     &schema.Resource{Schema: settings},
		Description: "Who may sign in to this cluster with their platform identity and what " +
			"they may do once they are in.\n\n" +
			"Deliberately not part of `control_plane`. That block holds settings of the " +
			"programs that run a cluster, each naming a switch some binary offers; this names " +
			"a policy, and it does not share that block's single blast radius, so what a " +
			"change costs is stated on each setting rather than once for the block.",
	}

	if forDataSource {
		for _, setting := range settings {
			setting.Computed = true
		}
		block.Computed = true
		block.MaxItems = 0

		return block
	}

	for _, setting := range settings {
		setting.Optional = true
		setting.Computed = true
		setting.ValidateFunc = validateAccessSetting
	}
	block.Optional = true
	block.Computed = true

	return block
}

// validateAccessSetting refuses at plan time a spelling the value read back
// would never match. The empty string is a setting the configuration does not
// name and is not a value.
func validateAccessSetting(v interface{}, k string) (ws []string, errs []error) {
	value, _ := v.(string)
	if value == "" {
		return
	}

	if _, err := parseSettingBool(value); err != nil {
		errs = append(errs, fmt.Errorf("%q: %w", k, err))
	}

	return
}

// expandAccess reads the access settings a configuration names.
//
// A nil result is a setting the configuration does not name, and the request
// carries nothing for it. Where the update mask names it anyway, the service
// takes that as a request for the setting's own default.
func expandAccess(v interface{}) (authentication, roleBindings, iamAuthorization *bool, err error) {
	block := singleBlock(v)
	if block == nil {
		return nil, nil, nil, nil
	}

	held := make(map[k8s.AccessSetting]*bool, len(accessSettings))
	for _, setting := range accessSettings {
		value, _ := block[string(setting)].(string)
		if value == "" {
			continue
		}

		parsed, err := parseSettingBool(value)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", setting, err)
		}

		held[setting] = parsed
	}

	return held[k8s.SettingAuthentication],
		held[k8s.SettingRoleBindings],
		held[k8s.SettingIamAuthorization],
		nil
}

// flattenAccess renders the access settings as the single-element list the
// schema stores.
//
// A read is documented to carry every setting with the value in force, so that
// a cluster can be read without knowing any default. A setting that arrives
// unset anyway is reported as its default rather than as false, because false
// is wrong for the one setting whose default is true.
func flattenAccess(access *k8spb.Cluster_Access) []interface{} {
	if access == nil {
		return []interface{}{}
	}

	held := map[string]interface{}{}
	for setting, value := range map[k8s.AccessSetting]*bool{
		k8s.SettingAuthentication:   access.Authentication,
		k8s.SettingRoleBindings:     access.RoleBindings,
		k8s.SettingIamAuthorization: access.IamAuthorization,
	} {
		if value == nil {
			value = proto.Bool(accessDefaults[setting])
		}
		held[string(setting)] = formatSettingBool(value)
	}

	return []interface{}{held}
}

// changedAccessSettings reports which access settings this apply moves.
//
// The mask is built from what changed rather than from what the block holds,
// for the reason given on changedAutoscalerSettings: naming a setting is what
// writes it, and a mask carrying every setting would rewrite the ones nobody
// touched.
func changedAccessSettings(d *schema.ResourceData) []k8s.AccessSetting {
	if !d.HasChange("access") {
		return nil
	}

	changed := make([]k8s.AccessSetting, 0, len(accessSettings))
	for _, setting := range accessSettings {
		if d.HasChange("access.0." + string(setting)) {
			changed = append(changed, setting)
		}
	}

	return changed
}
