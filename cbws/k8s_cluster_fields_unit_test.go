package cbws

import (
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/protobuf/proto"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

func TestFlattenCertificateAuthority(t *testing.T) {
	t.Parallel()

	// No trust anchor is an empty list rather than a null, so a configuration
	// indexing into it fails on the length rather than on the type. It means
	// the API server chains to a publicly trusted root, never that a client
	// should skip verification.
	if got := flattenCertificateAuthority(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	// Two certificates is what a change of trust anchor looks like, and both
	// have to survive: a client trusts every entry rather than the first.
	got := flattenCertificateAuthority(&k8spb.Cluster_CertificateAuthority{
		Pem: [][]byte{[]byte("-----BEGIN CERTIFICATE-----\nold\n"), []byte("-----BEGIN CERTIFICATE-----\nnew\n")},
	})
	want := []interface{}{
		"-----BEGIN CERTIFICATE-----\nold\n",
		"-----BEGIN CERTIFICATE-----\nnew\n",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestExpandControlPlaneLogging(t *testing.T) {
	t.Parallel()

	set := func(names ...string) *schema.Set {
		values := make([]interface{}, 0, len(names))
		for _, name := range names {
			values = append(values, name)
		}

		return schema.NewSet(schema.HashString, values)
	}

	// Built in the order the API declares them rather than the order the set
	// iterates in, so the same configuration sends the same request twice
	// running. The input here is deliberately out of order.
	t.Run("declared order, not set order", func(t *testing.T) {
		got := expandControlPlaneLogging(set(
			"COMPONENT_KONNECTIVITY_SERVER",
			"COMPONENT_KUBE_APISERVER",
			"COMPONENT_KUBE_SCHEDULER",
		))
		want := []k8spb.Cluster_ControlPlaneLogging_Component{
			k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_APISERVER,
			k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_SCHEDULER,
			k8spb.Cluster_ControlPlaneLogging_COMPONENT_KONNECTIVITY_SERVER,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("an empty set collects nothing", func(t *testing.T) {
		if got := expandControlPlaneLogging(set()); len(got) != 0 {
			t.Errorf("got %v, want nothing", got)
		}
	})

	t.Run("an absent block collects nothing", func(t *testing.T) {
		if got := expandControlPlaneLogging(nil); len(got) != 0 {
			t.Errorf("got %v, want nothing", got)
		}
	})
}

func TestFlattenControlPlaneLogging(t *testing.T) {
	t.Parallel()

	// A cluster that never named a component and one that emptied the list are
	// the same state and read alike, so there is no absence to preserve here.
	if got := flattenControlPlaneLogging(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	got := flattenControlPlaneLogging(&k8spb.Cluster_ControlPlaneLogging{
		Components: []k8spb.Cluster_ControlPlaneLogging_Component{
			k8spb.Cluster_ControlPlaneLogging_COMPONENT_KUBE_APISERVER,
			k8spb.Cluster_ControlPlaneLogging_COMPONENT_CLUSTER_AUTOSCALER,
		},
	})
	want := []interface{}{"COMPONENT_KUBE_APISERVER", "COMPONENT_CLUSTER_AUTOSCALER"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFlattenAccess(t *testing.T) {
	t.Parallel()

	// Nothing served is an absent block rather than a block of falses, which
	// keeps a cluster the API said nothing about apart from one that named
	// every setting off.
	if got := flattenAccess(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	t.Run("every setting as it was read", func(t *testing.T) {
		got := flattenAccess(&k8spb.Cluster_Access{
			Authentication:   proto.Bool(true),
			RoleBindings:     proto.Bool(false),
			IamAuthorization: proto.Bool(true),
		})
		want := []interface{}{
			map[string]interface{}{
				"authentication":    "true",
				"role_bindings":     "false",
				"iam_authorization": "true",
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	// A read is documented to carry every setting. One that arrives unset
	// anyway reports its own default, which matters for role_bindings: false is
	// the wrong answer for the one setting whose default is true.
	t.Run("a setting left out reads as its default, not as false", func(t *testing.T) {
		got := flattenAccess(&k8spb.Cluster_Access{Authentication: proto.Bool(true)})
		want := []interface{}{
			map[string]interface{}{
				"authentication":    "true",
				"role_bindings":     "true",
				"iam_authorization": "false",
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}

func TestExpandAccess(t *testing.T) {
	t.Parallel()

	t.Run("an absent block writes nothing", func(t *testing.T) {
		authentication, roleBindings, iamAuthorization, err := expandAccess([]interface{}{})
		if err != nil {
			t.Fatalf("expandAccess: %v", err)
		}
		if authentication != nil || roleBindings != nil || iamAuthorization != nil {
			t.Errorf("got %v %v %v, want three nils", authentication, roleBindings, iamAuthorization)
		}
	})

	// The one that matters at create time. A setting the block leaves out has
	// to stay nil, or a block naming one setting would write false over the
	// other two, and false is the wrong answer for role_bindings.
	t.Run("a setting the block leaves out writes nothing", func(t *testing.T) {
		authentication, roleBindings, iamAuthorization, err := expandAccess([]interface{}{
			map[string]interface{}{
				"authentication":    "true",
				"role_bindings":     "",
				"iam_authorization": "",
			},
		})
		if err != nil {
			t.Fatalf("expandAccess: %v", err)
		}

		if authentication == nil || !*authentication {
			t.Errorf("authentication: got %v, want true", authentication)
		}
		if roleBindings != nil {
			t.Errorf("role_bindings: got %v, want nil", *roleBindings)
		}
		if iamAuthorization != nil {
			t.Errorf("iam_authorization: got %v, want nil", *iamAuthorization)
		}
	})

	// False written out has to arrive as a pointer to false rather than as
	// nothing, because nothing is how the default is asked for back.
	t.Run("false is a value, not an absence", func(t *testing.T) {
		_, roleBindings, _, err := expandAccess([]interface{}{
			map[string]interface{}{"role_bindings": "false"},
		})
		if err != nil {
			t.Fatalf("expandAccess: %v", err)
		}
		if roleBindings == nil || *roleBindings {
			t.Errorf("role_bindings: got %v, want false", roleBindings)
		}
	})

	t.Run("a spelling the read would never match is refused", func(t *testing.T) {
		if _, _, _, err := expandAccess([]interface{}{
			map[string]interface{}{"authentication": "TRUE"},
		}); err == nil {
			t.Error("got no error, want one")
		}
	})
}

// TestChangedAccessSettings is the guard against an apply rewriting settings
// nobody touched: the mask is built from what moved, not from what the block
// holds.
func TestChangedAccessSettings(t *testing.T) {
	t.Parallel()

	resource := resourceK8sCluster()

	t.Run("no block at all names nothing", func(t *testing.T) {
		d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
			"cluster_id": "some-cluster",
		})

		if got := changedAccessSettings(d); len(got) != 0 {
			t.Errorf("got %v, want nothing", got)
		}
	})

	// Only the settings that moved, never the whole block. The other two sit at
	// false here and are left unnamed, which is what stops an apply from
	// rewriting a setting nobody touched and, for role_bindings, from writing
	// false over a default of true.
	t.Run("only the settings that moved", func(t *testing.T) {
		d := schema.TestResourceDataRaw(t, resource.Schema, map[string]interface{}{
			"cluster_id": "some-cluster",
			"access": []interface{}{
				map[string]interface{}{"authentication": "true"},
			},
		})

		want := []k8s.AccessSetting{k8s.SettingAuthentication}
		if got := changedAccessSettings(d); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("the settings are named in the order the API declares them", func(t *testing.T) {
		want := []k8s.AccessSetting{
			k8s.SettingAuthentication,
			k8s.SettingRoleBindings,
			k8s.SettingIamAuthorization,
		}
		if !reflect.DeepEqual(accessSettings, want) {
			t.Errorf("got %v, want %v", accessSettings, want)
		}
	})
}

// TestLoggingComponentNames pins the spelling a configuration writes to the
// spelling the API uses, which is what the schema validates against.
func TestLoggingComponentNames(t *testing.T) {
	t.Parallel()

	want := []string{
		"COMPONENT_KUBE_APISERVER",
		"COMPONENT_KUBE_CONTROLLER_MANAGER",
		"COMPONENT_KUBE_SCHEDULER",
		"COMPONENT_CLUSTER_AUTOSCALER",
		"COMPONENT_KONNECTIVITY_SERVER",
	}
	if got := loggingComponentNames(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// COMPONENT_UNSPECIFIED is not offered. It is the zero value of the enum
	// rather than a component anyone can ask to collect.
	for _, name := range want {
		if name == k8spb.Cluster_ControlPlaneLogging_COMPONENT_UNSPECIFIED.String() {
			t.Errorf("%q is offered and should not be", name)
		}
	}
}
