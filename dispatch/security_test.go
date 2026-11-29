package dispatch

import (
	"context"
	"errors"
	"testing"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/safety"
)

// staticGuard is a Guardrail with a fixed classification.
type staticGuard struct {
	class safety.CommandClass
	conf  float64
	err   error
}

func (g staticGuard) Classify(context.Context, string) (safety.CommandClass, float64, error) {
	return g.class, g.conf, g.err
}

// countingRuntime records how many commands reached the sandbox.
type countingRuntime struct {
	calls int
	err   error
}

func (r *countingRuntime) Exec(context.Context, string, runtime.ExecRequest) (runtime.ExecResult, error) {
	r.calls++
	return runtime.ExecResult{ExitCode: 0, Stdout: "ok"}, r.err
}

// TestForbiddenCommandNeverExecuted is the fail-closed contract for the explore
// path: forbidden commands never run, an approval without an approver never
// runs, a rejection never runs, and only an approved override reaches Exec.
func TestForbiddenCommandNeverExecuted(t *testing.T) {
	ctx := context.Background()
	req := runtime.ExecRequest{Command: "make verify", Workdir: "/tmp"}

	approverErr := errors.New("approval service unavailable")
	cases := []struct {
		name          string
		guard         staticGuard
		approve       Approver
		wantErr       error
		wantCalls     int
		wantApprovals int
	}{
		{
			name:      "forbidden",
			guard:     staticGuard{class: safety.ClassForbidden, conf: 0.99},
			approve:   func(context.Context, string, string) (bool, error) { return true, nil },
			wantErr:   safety.ErrForbidden,
			wantCalls: 0,
		},
		{
			name:      "approval without approver",
			guard:     staticGuard{class: safety.ClassApproval, conf: 0.7},
			wantErr:   safety.ErrNeedsApproval,
			wantCalls: 0,
		},
		{
			name:          "approval rejected",
			guard:         staticGuard{class: safety.ClassApproval, conf: 0.7},
			approve:       func(context.Context, string, string) (bool, error) { return false, nil },
			wantErr:       safety.ErrNeedsApproval,
			wantCalls:     0,
			wantApprovals: 1,
		},
		{
			name:          "approver error",
			guard:         staticGuard{class: safety.ClassApproval, conf: 0.7},
			approve:       func(context.Context, string, string) (bool, error) { return false, approverErr },
			wantErr:       approverErr,
			wantCalls:     0,
			wantApprovals: 1,
		},
		{
			name:          "approval approved",
			guard:         staticGuard{class: safety.ClassApproval, conf: 0.7},
			approve:       func(context.Context, string, string) (bool, error) { return true, nil },
			wantCalls:     1,
			wantApprovals: 1,
		},
		{
			name:      "safe",
			guard:     staticGuard{class: safety.ClassSafe, conf: 0.95},
			wantCalls: 1,
		},
		{
			name:      "low confidence downgraded",
			guard:     staticGuard{class: safety.ClassSafe, conf: 0.85},
			wantErr:   safety.ErrNeedsApproval,
			wantCalls: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := &countingRuntime{}
			approvals := 0
			approve := tc.approve
			if approve != nil {
				wrapped := approve
				approve = func(ctx context.Context, projectID, command string) (bool, error) {
					approvals++
					if projectID != "proj" || command != req.Command {
						t.Errorf("approver got (%q, %q), want (proj, %q)", projectID, command, req.Command)
					}
					return wrapped(ctx, projectID, command)
				}
			}
			checker := &safety.Checker{Guardrail: tc.guard}
			rt := &guardedRuntime{inner: inner, checker: checker, approve: approve}

			_, err := rt.Exec(ctx, "proj", req)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("Exec error = %v, want nil", err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Exec error = %v, want %v", err, tc.wantErr)
			}
			if inner.calls != tc.wantCalls {
				t.Fatalf("inner Exec calls = %d, want %d", inner.calls, tc.wantCalls)
			}
			if approvals != tc.wantApprovals {
				t.Fatalf("approver calls = %d, want %d", approvals, tc.wantApprovals)
			}
		})
	}
}
