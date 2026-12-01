package cbws

import (
	"context"
	"testing"
)

// TestMachineTypeChangesZone covers the CustomizeDiff condition that decides
// whether a change to `type` is a resize or a replacement. It runs on every plan
// for the resource, including creates, and needs no credentials.
func TestMachineTypeChangesZone(t *testing.T) {
	cases := map[string]struct {
		oldValue interface{}
		newValue interface{}
		want     bool
	}{
		"same zone, bigger type": {
			oldValue: "zones/nl-ein-1/types/g2.1",
			newValue: "zones/nl-ein-1/types/g2.2",
			want:     false,
		},
		"same zone, same type": {
			oldValue: "zones/nl-ein-1/types/g2.1",
			newValue: "zones/nl-ein-1/types/g2.1",
			want:     false,
		},
		"same zone, class change": {
			// Refused by the platform when either side is s1, but that is an
			// apply-time error, not a replacement.
			oldValue: "zones/nl-ein-1/types/s1.4",
			newValue: "zones/nl-ein-1/types/g2.2",
			want:     false,
		},
		"other zone": {
			oldValue: "zones/nl-ein-1/types/g2.1",
			newValue: "zones/nl-ein-2/types/g2.1",
			want:     true,
		},
		// A create has no prior value. Forcing replacement there would be
		// meaningless, and the SDK reports it only as a warning in the logs.
		"create": {
			oldValue: "",
			newValue: "zones/nl-ein-1/types/g2.1",
			want:     false,
		},
		// An unparseable value has no zone to compare, so it differs from a
		// parseable one and replaces rather than resizes.
		"malformed new value": {
			oldValue: "zones/nl-ein-1/types/g2.1",
			newValue: "g2.2",
			want:     true,
		},
		"malformed old value": {
			oldValue: "g2.1",
			newValue: "zones/nl-ein-1/types/g2.2",
			want:     true,
		},
		// Two unparseable values compare equal, so this plans a resize, and
		// compute rejects the request with InvalidArgument at apply time.
		"both malformed": {
			oldValue: "g2.1",
			newValue: "g2.2",
			want:     false,
		},
	}

	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			got := machineTypeChangesZone(context.Background(), tc.oldValue, tc.newValue, nil)
			if got != tc.want {
				t.Errorf("machineTypeChangesZone(%q, %q) = %t, want %t",
					tc.oldValue, tc.newValue, got, tc.want)
			}
		})
	}
}

func TestMachineTypeZone(t *testing.T) {
	cases := map[string]string{
		"zones/nl-ein-1/types/g2.1":        "nl-ein-1",
		"zones/nl-ein-2/types/g2.2-20G":    "nl-ein-2",
		"zones/nl-ein-1/machinesType/g2.1": "",
		"projects/my-project/machines/web": "",
		"g2.1":                             "",
		"":                                 "",
	}

	for machineType, want := range cases {
		if got := machineTypeZone(machineType); got != want {
			t.Errorf("machineTypeZone(%q) = %q, want %q", machineType, got, want)
		}
	}
}
