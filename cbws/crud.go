package cbws

import (
	"context"
	"fmt"
	"log"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// crudFunc is a context-aware CRUD implementation that reports a single error,
// which is what every resource in this provider produces.
type crudFunc func(ctx context.Context, d *schema.ResourceData, meta interface{}) error

// errImportOnly is what Create returns for a resource the public API can read
// and update but not create, so the only way one gets into a state is an
// import. kind names the resource in prose and name is its resource name.
func errImportOnly(kind, name string) error {
	return fmt.Errorf("cannot create %s %s: this build of the provider cannot create a %s. "+
		"If it exists, import it with `terraform import <address> %s` or an import block; "+
		"if this apply replaces it, revert the change that forces the replacement", kind, name, kind, name)
}

// forgetImportOnly is what Delete does for a resource errImportOnly guards: it
// removes the resource from the state and leaves it in place. Refusing instead
// would make every destroy of a configuration holding one fail, while the
// resource stays the same either way.
func forgetImportOnly(kind string, d *schema.ResourceData) error {
	log.Printf("[WARN] Removing %s %s from the state only: this build of the provider cannot "+
		"delete it, so it stays in place", kind, d.Id())
	d.SetId("")

	return nil
}

// isNotFound reports whether err says the resource an API call was aimed at does
// not exist.
//
// Read treats that as drift and clears the ID; Delete treats it as a destroy
// that has nothing left to do. status.Code resolves the status through
// errors.As, so a wrapped status error is still recognised, and an error that
// carries no status at all comes back as codes.Unknown rather than matching.
//
// Only useful where the service actually reports NotFound. The IAM backchannel
// maps a missing role or permission to Internal instead, so the
// cbws_service_management_role and _permission deletes have nothing to key on;
// see the comments there.
func isNotFound(err error) bool {
	return status.Code(err) == codes.NotFound
}

// withDiag adapts a crudFunc to the signature the SDK wants for
// CreateContext, ReadContext, UpdateContext and DeleteContext.
//
// The SDK's diag.Diagnostics can carry several diagnostics, warnings as well
// as errors, and attribute paths. Nothing here produces any of those today, so
// the resources keep returning error and this converts at the boundary rather
// than rewriting every return statement into a diag call. A resource that
// grows a genuine need for warnings or multiple diagnostics can drop the
// adapter and implement the SDK signature directly.
//
// Being the single funnel for every resource's error is also what makes it the
// place to render the google.rpc error details a refusal carries. See
// diagnosticsFromError in error_details.go: it splits a detailed refusal across
// Summary and Detail, and falls back to diag.FromErr for everything else, so a
// detail attached by any service shows up here without further provider work.
func withDiag(f crudFunc) func(context.Context, *schema.ResourceData, interface{}) diag.Diagnostics {
	return func(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
		if err := f(ctx, d, meta); err != nil {
			return diagnosticsFromError(err)
		}

		return nil
	}
}
