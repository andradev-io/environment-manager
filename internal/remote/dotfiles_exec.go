package remote

import (
	"context"
	"fmt"
)

// executeDotfiles runs a validated dotfiles job on the child (admin panel
// phase E, section 6 of the design note). Its checks, in order:
//
//  1. j.Validate (ExecuteJobContext ran it: known op, argument allow-list,
//     plan id form);
//  2. the local allowance (t.Allowance, re-reading agent/parent.json), else
//     CodeNotGranted;
//  3. the role: an op that Mutates needs RoleReadWrite, else CodeReadOnly;
//  4. the privilege: t.Privileged answers CodePrivileged;
//  5. the registered repository only (Dir is always ""), re-checked with
//     Service.CheckRepoDir before status, plan, pull and link
//     (CodeRepoRefused);
//  6. the limits of dotfiles_proto.go (CodePlanTooLarge) before anything is
//     done;
//  7. the deadline of the op (dotfilesChildDeadline) under ctx;
//  8. the dotfiles lock: Link and Unlink take it themselves, the executor
//     takes it around Pull.
//
// Force, NoRestore, Only, Clone, Register and Adopt are never called. The
// answer carries no child free text and no absolute path (dotfiles_proto.go).
//
// Stub (phase E contracts): every dotfiles job answers "unknown operation",
// what an older child answers, so nothing runs and a hub reports "update
// envmgr on this machine". Work package E-2 builds it.
func executeDotfiles(ctx context.Context, t Target, j Job) Result {
	return Result{Error: fmt.Sprintf("unknown operation %q", j.Op), Code: CodeUnknownOperation}
}
