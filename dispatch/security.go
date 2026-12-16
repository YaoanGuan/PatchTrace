package dispatch

import (
	"context"
	"errors"
	"fmt"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/safety"
)

// Approver is the human/policy approval seam for the explore path. It is only
// consulted for commands classified as ClassApproval.
type Approver func(ctx context.Context, projectID, command string) (bool, error)

// pocGuardedRuntime wraps a SandboxRuntime with the engagement POC grade. A
// command that is not admitted never reaches the inner runtime; classifier or
// audit failures also fail closed.
type pocGuardedRuntime struct {
	inner runtime.SandboxRuntime
	gate  *safety.POCGate
	mode  string
}

var _ runtime.SandboxRuntime = (*pocGuardedRuntime)(nil)

// Exec classifies req.Command as POC content before delegating. The path used
// for the audit entry is the command itself because explore commands are
// inline shells rather than named files.
func (g *pocGuardedRuntime) Exec(ctx context.Context, projectID string, req runtime.ExecRequest) (runtime.ExecResult, error) {
	if g.gate == nil {
		return runtime.ExecResult{ExitCode: -1}, errors.New("dispatch: poc gate is not configured")
	}
	if _, err := g.gate.Admit(ctx, req.Command, req.Command, g.mode, false); err != nil {
		return runtime.ExecResult{ExitCode: -1}, err
	}
	return g.inner.Exec(ctx, projectID, req)
}

// guardedRuntime wraps a SandboxRuntime with the fail-closed command guardrail.
// A forbidden command never reaches the approver or the sandbox, and an approval
// only proceeds when an approver accepts it and the override re-check is safe.
type guardedRuntime struct {
	inner   runtime.SandboxRuntime
	checker *safety.Checker
	approve Approver
}

var _ runtime.SandboxRuntime = (*guardedRuntime)(nil)

// Exec classifies req.Command before delegating. Classification failures and
// forbidden verdicts return without executing. An approval verdict consults the
// approver only when one is configured; a missing approver, a rejection or an
// approver error all stop the command. Approval is confirmed by re-checking with
// override=true, and the command only runs when that re-check is ClassSafe.
func (g *guardedRuntime) Exec(ctx context.Context, projectID string, req runtime.ExecRequest) (runtime.ExecResult, error) {
	class, err := g.checker.Check(ctx, req.Command, false)
	if err == nil && class == safety.ClassSafe {
		return g.inner.Exec(ctx, projectID, req)
	}
	if err != nil && !errors.Is(err, safety.ErrNeedsApproval) {
		// Forbidden, or an audit failure on an otherwise allowed command: never
		// execute.
		return runtime.ExecResult{ExitCode: -1}, err
	}
	if err == nil {
		// A non-safe class must not run without the approval path. This is
		// unreachable with the current Checker but keeps the wrapper fail-closed.
		err = safety.ErrNeedsApproval
	}

	if g.approve == nil {
		return runtime.ExecResult{ExitCode: -1}, err
	}
	approved, approveErr := g.approve(ctx, projectID, req.Command)
	if approveErr != nil {
		return runtime.ExecResult{ExitCode: -1}, fmt.Errorf("dispatch: approve command: %w", approveErr)
	}
	if !approved {
		return runtime.ExecResult{ExitCode: -1}, err
	}

	class, err = g.checker.Check(ctx, req.Command, true)
	if err != nil {
		return runtime.ExecResult{ExitCode: -1}, err
	}
	if class != safety.ClassSafe {
		return runtime.ExecResult{ExitCode: -1}, fmt.Errorf("%w: override did not yield a safe class", safety.ErrNeedsApproval)
	}
	return g.inner.Exec(ctx, projectID, req)
}
