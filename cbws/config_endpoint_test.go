package cbws

import (
	"testing"

	option2 "go.cbws.cloud/sdk/option"
)

// TestClientOptions_endpointOverride checks the two properties the endpoint
// override rests on.
//
// The clients in cbws/iam, cbws/iam_backchannel, cbws/service_usage and
// cbws/service_management each set their own default endpoint and then append
// the caller's options, and
// DialSettings applies options in order, so a WithEndpoint from here wins. The
// second case matters just as much: with no override configured we must not emit
// a WithEndpoint at all, or we would overwrite that default with an empty host.
func TestClientOptions_endpointOverride(t *testing.T) {
	c := &Config{}

	t.Run("override reaches the dial settings", func(t *testing.T) {
		var ds option2.DialSettings
		for _, o := range c.clientOptions("iam.staging.example.com:443") {
			o.Apply(&ds)
		}
		if ds.Endpoint != "iam.staging.example.com:443" {
			t.Errorf("Endpoint: got %q, want %q", ds.Endpoint, "iam.staging.example.com:443")
		}
	})

	t.Run("no override leaves the client default alone", func(t *testing.T) {
		var ds option2.DialSettings
		for _, o := range c.clientOptions("") {
			o.Apply(&ds)
		}
		if ds.Endpoint != "" {
			t.Errorf("Endpoint: got %q, want it untouched so the client's own default stands", ds.Endpoint)
		}
	})
}
