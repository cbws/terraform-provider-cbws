package iam

import (
	"context"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
)

// The policy mixin on the public IAM service, which is how a service account's
// own policy is read and written. A service account is both an identity and a
// resource; this is the resource half, and it is what grants other principals
// the right to impersonate it.
//
// Deliberately not the same thing as the backchannel policy calls in
// cbws/iam_backchannel: those take any resource name at all and are the
// producer-facing surface. These take a service account and are public.
//
// Both methods take the resource name whole rather than assembling it from the
// client's project, because the caller already holds it: it is the
// `projects/{project}/serviceAccounts/{email}` that the service account
// resource exposes as `name`.

// GetPolicy reads the IAM policy of a resource this service owns.
func (c *Client) GetPolicy(ctx context.Context, resource string) (*policypb.Policy, error) {
	return c.client.GetPolicy(ctx, &policypb.GetPolicyRequest{
		Resource: resource,
	})
}

// SetPolicy writes the IAM policy of a resource this service owns.
//
// The policy is sent whole, including the etag it was read with, which is what
// makes the write a compare-and-swap rather than an overwrite of whatever
// arrived in between.
func (c *Client) SetPolicy(ctx context.Context, resource string, policy *policypb.Policy) (*policypb.Policy, error) {
	return c.client.SetPolicy(ctx, &policypb.SetPolicyRequest{
		Resource: resource,
		Policy:   policy,
	})
}
