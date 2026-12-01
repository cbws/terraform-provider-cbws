package cbws

import "testing"

// An imported service account used to hold no account_id, because neither the importer
// nor Read set it and the API does not return it as a field. The attribute is Required
// and ForceNew, so the next plan proposed destroy-and-create of the identity a running
// service authenticates with -- caught only because the consuming module sets
// prevent_destroy, which turned an outage into a failed plan.
func TestServiceAccountIDFromEmail(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		email string
		want  string
	}{
		"runtime account":                {email: "compute@cbws-compute.iam-sa.cbws.xyz", want: "compute"},
		"account id containing a hyphen": {email: "logging-microservice@cbws-logging.iam-sa.cbws.xyz", want: "logging-microservice"},
		"management account":             {email: "management@cbws-compute.iam-sa.cbws.xyz", want: "management"},
		"service agent":                  {email: "service-cbws-production@compute.agent.cbws.cloud", want: "service-cbws-production"},
		// Cannot happen for a real account. Returned unchanged rather than erroring, so a
		// malformed read shows up as a visible diff instead of a failed plan.
		"no at sign": {email: "malformed", want: "malformed"},
		"empty":      {email: "", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := serviceAccountIDFromEmail(test.email); got != test.want {
				t.Errorf("serviceAccountIDFromEmail(%q) = %q, want %q", test.email, got, test.want)
			}
		})
	}
}
