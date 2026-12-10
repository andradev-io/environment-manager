package remote

import (
	"context"
	"fmt"
)

// executeConfig runs config.attach and config.detach on the child (phase G,
// section 4.7): the allowance, the role, then one underSecretGuard with the
// pure profile.AttachSource/DetachSource helpers.
//
// C0 contract: the body is wp-child's. The stub answers as an envmgr that
// does not know the operation, which the hub maps to unknown_operation.
func executeConfig(ctx context.Context, t Target, j Job) Result {
	_, _ = ctx, t
	return Result{Error: fmt.Sprintf("unknown operation %q", j.Op)}
}
