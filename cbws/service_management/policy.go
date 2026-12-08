package service_management

import (
	"context"

	policypb "go.cbws.cloud/api/iam/policy/v1alpha1"
)

// The policy mixin on the service registration API, which is how the IAM policy
// of a services/{service} resource is read and written.
//
// It is a proxy rather than storage of its own: Service Management checks the
// caller's permission on the named service and then forwards to IAM with its
// own credentials. That indirection exists because IAM offers producers no
// surface for a policy on a service, so this is the only route to a service's
// policy from a Terraform run.
//
// The proxy accepts services/{service} and refuses anything else, so it is not
// a general purpose way to write any policy on the platform with Service
// Management's credentials.

// GetPolicy reads the IAM policy of a service definition. The resource is the
// definition's name, services/{service}.
func (c *Client) GetPolicy(ctx context.Context, resource string) (*policypb.Policy, error) {
	return c.client.GetPolicy(ctx, &policypb.GetPolicyRequest{
		Resource: resource,
	})
}

// SetPolicy writes the IAM policy of a service definition.
//
// The policy is sent whole, including the etag it was read with, which is what
// makes the write a compare-and-swap rather than an overwrite of whatever
// arrived in between. It replaces rather than merges, and a service's policy
// typically carries a service-controller binding for the service's own account,
// so a caller that does not carry that forward takes the service's own access
// away.
func (c *Client) SetPolicy(ctx context.Context, resource string, policy *policypb.Policy) (*policypb.Policy, error) {
	return c.client.SetPolicy(ctx, &policypb.SetPolicyRequest{
		Resource: resource,
		Policy:   policy,
	})
}
