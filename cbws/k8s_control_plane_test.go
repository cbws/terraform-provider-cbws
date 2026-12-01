package cbws

import (
	"reflect"
	"testing"
	"time"

	k8spb "go.cbws.cloud/api/kubernetes/v1alpha1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/cbws/terraform-provider-cbws/cbws/k8s"
)

// block builds the nested shape the schema stores, so a test names only the
// settings it cares about.
func block(settings map[string]interface{}) []interface{} {
	filled := map[string]interface{}{}
	for _, setting := range autoscalerSettings {
		filled[string(setting.setting)] = ""
	}
	for name, value := range settings {
		filled[name] = value
	}

	return []interface{}{
		map[string]interface{}{"cluster_autoscaler": []interface{}{filled}},
	}
}

// TestExpandControlPlane is the guard on the two halves an update needs: the
// values, and the list of settings the mask names. A value the mask does not
// name is dropped by the service rather than written, so a setting missing from
// the second list is a setting that silently does not apply.
func TestExpandControlPlane(t *testing.T) {
	t.Parallel()

	t.Run("no block at all", func(t *testing.T) {
		settings, named, err := expandControlPlane([]interface{}{})
		if err != nil {
			t.Fatalf("expandControlPlane: %v", err)
		}
		if settings != nil || named != nil {
			t.Errorf("got %v / %v, want nothing", settings, named)
		}
	})

	t.Run("a block naming nothing", func(t *testing.T) {
		_, named, err := expandControlPlane(block(nil))
		if err != nil {
			t.Fatalf("expandControlPlane: %v", err)
		}
		if len(named) != 0 {
			t.Errorf("got %v, want no setting named", named)
		}
	})

	t.Run("one setting of each kind", func(t *testing.T) {
		settings, named, err := expandControlPlane(block(map[string]interface{}{
			"scale_down_unneeded_time":         "15m",
			"scale_down_utilization_threshold": "0.3",
			"expander":                         "EXPANDER_MOST_PODS",
			"skip_nodes_with_local_storage":    "false",
		}))
		if err != nil {
			t.Fatalf("expandControlPlane: %v", err)
		}

		want := []k8s.AutoscalerSetting{
			k8s.SettingScaleDownUnneededTime,
			k8s.SettingScaleDownUtilizationThreshold,
			k8s.SettingExpander,
			k8s.SettingSkipNodesWithLocalStorage,
		}
		if !reflect.DeepEqual(named, want) {
			t.Errorf("named: got %v, want %v", named, want)
		}

		if got := settings.GetScaleDownUnneededTime().AsDuration(); got != 15*time.Minute {
			t.Errorf("scale_down_unneeded_time: got %v, want 15m", got)
		}
		if got := settings.GetScaleDownUtilizationThreshold(); got != 0.3 {
			t.Errorf("scale_down_utilization_threshold: got %v, want 0.3", got)
		}
		if got, want := settings.GetExpander(),
			k8spb.Cluster_ControlPlane_ClusterAutoscaler_EXPANDER_MOST_PODS; got != want {
			t.Errorf("expander: got %v, want %v", got, want)
		}
		// False is a value rather than an absence, which is the whole reason
		// the flags are spelled as strings here.
		if settings.SkipNodesWithLocalStorage == nil || settings.GetSkipNodesWithLocalStorage() {
			t.Errorf("skip_nodes_with_local_storage: got %v, want a set false",
				settings.SkipNodesWithLocalStorage)
		}
		// A setting nobody named is left unset so that naming its path returns
		// it to the platform's default rather than writing a zero.
		if settings.SkipNodesWithSystemPods != nil {
			t.Errorf("skip_nodes_with_system_pods: got %v, want it left unset",
				settings.GetSkipNodesWithSystemPods())
		}
	})

	t.Run("a value the setting cannot hold", func(t *testing.T) {
		if _, _, err := expandControlPlane(block(map[string]interface{}{
			"expander": "EXPANDER_WHATEVER",
		})); err == nil {
			t.Error("got no error, want the unknown rule refused")
		}
	})
}

func TestFlattenControlPlane(t *testing.T) {
	t.Parallel()

	// Nobody looked, so there is no block. This is the answer a read mask that
	// did not ask for the settings gets.
	if got := flattenControlPlane(nil); len(got) != 0 {
		t.Errorf("got %v, want an empty list", got)
	}

	// The settings were read and the cluster names none of them, which is a
	// different answer and gets a block of empty strings.
	got := flattenControlPlane(&k8spb.Cluster_ControlPlane{})
	if len(got) != 1 {
		t.Fatalf("an empty control plane: got %v, want one block", got)
	}
	autoscaler := singleBlock(got[0].(map[string]interface{})["cluster_autoscaler"])
	for _, setting := range autoscalerSettings {
		if value := autoscaler[string(setting.setting)]; value != "" {
			t.Errorf("%s: got %q, want it empty", setting.setting, value)
		}
	}

	got = flattenControlPlane(&k8spb.Cluster_ControlPlane{
		ClusterAutoscaler: &k8spb.Cluster_ControlPlane_ClusterAutoscaler{
			ScaleDownUnneededTime:       durationpb.New(time.Hour),
			MaxGracefulTermination:      durationpb.New(0),
			SkipNodesWithSystemPods:     proto.Bool(false),
			IgnoreDaemonsetsUtilization: proto.Bool(true),
			Expander:                    k8spb.Cluster_ControlPlane_ClusterAutoscaler_EXPANDER_PRIORITY,
		},
	})
	autoscaler = singleBlock(got[0].(map[string]interface{})["cluster_autoscaler"])

	for setting, want := range map[string]string{
		// The largest whole unit, which is how the API writes one back, so a
		// configuration saying "1h" matches the refresh instead of fighting it.
		"scale_down_unneeded_time": "1h",
		// A zero duration is a value a cluster deliberately holds, and it has
		// to survive as one rather than come back as "not named".
		"max_graceful_termination":      "0s",
		"skip_nodes_with_system_pods":   "false",
		"ignore_daemonsets_utilization": "true",
		"expander":                      "EXPANDER_PRIORITY",
		"scale_down_delay_after_add":    "",
	} {
		if got := autoscaler[setting]; got != want {
			t.Errorf("%s: got %q, want %q", setting, got, want)
		}
	}
}

func TestValidateAutoscalerSetting(t *testing.T) {
	t.Parallel()

	settings := map[k8s.AutoscalerSetting]autoscalerSetting{}
	for _, setting := range autoscalerSettings {
		settings[setting.setting] = setting
	}

	for label, tc := range map[string]struct {
		setting k8s.AutoscalerSetting
		value   string
		ok      bool
	}{
		"a duration in range":               {k8s.SettingScaleDownUnneededTime, "30m", true},
		"a duration at the bound":           {k8s.SettingScaleDownUnneededTime, "1h", true},
		"a duration over the bound":         {k8s.SettingScaleDownUnneededTime, "2h", false},
		"a duration under the bound":        {k8s.SettingScaleDownUnneededTime, "30s", false},
		"not a duration":                    {k8s.SettingScaleDownUnneededTime, "soon", false},
		"a zero where zero is allowed":      {k8s.SettingNewPodScaleUpDelay, "0s", true},
		"a fraction in range":               {k8s.SettingScaleDownUtilizationThreshold, "0.3", true},
		"a fraction over the bound":         {k8s.SettingScaleDownUtilizationThreshold, "0.95", false},
		"a flag":                            {k8s.SettingSkipNodesWithSystemPods, "false", true},
		"a flag spelled some other way":     {k8s.SettingSkipNodesWithSystemPods, "no", false},
		"a flag in the wrong case":          {k8s.SettingSkipNodesWithSystemPods, "TRUE", false},
		"a rule the platform offers":        {k8s.SettingExpander, "EXPANDER_LEAST_WASTE", true},
		"the unspecified rule":              {k8s.SettingExpander, "EXPANDER_UNSPECIFIED", false},
		"unset, whatever the setting is":    {k8s.SettingScaleDownUnneededTime, "", true},
		"unset, for a bounded zero as well": {k8s.SettingScaleDownUtilizationThreshold, "", true},
	} {
		t.Run(label, func(t *testing.T) {
			_, errs := validateAutoscalerSetting(settings[tc.setting])(tc.value, string(tc.setting))
			if tc.ok && len(errs) > 0 {
				t.Errorf("got %v, want it accepted", errs)
			}
			if !tc.ok && len(errs) == 0 {
				t.Error("got no error, want it refused")
			}
		})
	}
}

// TestSuppressAutoscalerSettingSpelling is the guard against a setting that
// never converges: a duration goes out as it was written and comes back as the
// largest whole unit, so two spellings of one value must not read as a change.
func TestSuppressAutoscalerSettingSpelling(t *testing.T) {
	t.Parallel()

	settings := map[k8s.AutoscalerSetting]autoscalerSetting{}
	for _, setting := range autoscalerSettings {
		settings[setting.setting] = setting
	}

	for label, tc := range map[string]struct {
		setting    k8s.AutoscalerSetting
		old, new   string
		suppressed bool
	}{
		"the same duration spelled twice": {k8s.SettingScaleDownUnneededTime, "10m", "600s", true},
		"a different duration":            {k8s.SettingScaleDownUnneededTime, "10m", "20m", false},
		"the same fraction spelled twice": {k8s.SettingScaleDownUtilizationThreshold, "0.5", "0.50", true},
		"a setting being named for once":  {k8s.SettingScaleDownUnneededTime, "", "10m", false},
		"a setting going back to default": {k8s.SettingScaleDownUnneededTime, "10m", "", false},
		"a flag, which has one spelling":  {k8s.SettingSkipNodesWithSystemPods, "true", "false", false},
	} {
		t.Run(label, func(t *testing.T) {
			got := suppressAutoscalerSettingSpelling(settings[tc.setting])(
				string(tc.setting), tc.old, tc.new, nil)
			if got != tc.suppressed {
				t.Errorf("got %v, want %v", got, tc.suppressed)
			}
		})
	}
}

// TestAutoscalerSettingPaths pins the update mask paths, which are the only
// thing the service matches on: a path it does not recognise is refused, and a
// path naming the message rather than a setting is refused as well.
func TestAutoscalerSettingPaths(t *testing.T) {
	t.Parallel()

	if got, want := k8s.SettingScaleDownUnneededTime.Path(),
		"control_plane.cluster_autoscaler.scale_down_unneeded_time"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	seen := map[string]bool{}
	for _, setting := range autoscalerSettings {
		path := setting.setting.Path()
		if seen[path] {
			t.Errorf("%s is declared twice", path)
		}
		seen[path] = true
	}
}
