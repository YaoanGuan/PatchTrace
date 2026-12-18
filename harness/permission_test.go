package harness

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestPermissionOrderDenyListFirst(t *testing.T) {
	approverCalls := 0
	perm := NewStaticPermission([]string{"rm -rf"}, func(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error) {
		approverCalls++
		return PermissionAllow, "", nil
	})
	decision, reason, err := perm.Check(context.Background(), PermissionRequest{
		ToolCall: ToolCall{ID: "1", Name: "exec", Args: json.RawMessage(`{"command":"rm -rf /tmp/demo"}`)},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if decision != PermissionDeny {
		t.Fatalf("decision = %q, want deny", decision)
	}
	if reason == "" {
		t.Fatal("expected a deny reason")
	}
	if approverCalls != 0 {
		t.Fatalf("approver calls = %d, want 0 (deny list must run first)", approverCalls)
	}
}

func TestPermissionNonInteractiveDenies(t *testing.T) {
	approverCalls := 0
	perm := NewStaticPermission(nil, func(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error) {
		approverCalls++
		return PermissionAsk, "needs approval", nil
	})
	decision, reason, err := perm.Check(context.Background(), PermissionRequest{
		ToolCall:       ToolCall{ID: "1", Name: "exec", Args: json.RawMessage(`{"command":"id"}`)},
		NonInteractive: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if decision != PermissionDeny {
		t.Fatalf("decision = %q, want deny in non-interactive mode", decision)
	}
	if reason == "" {
		t.Fatal("expected a deny reason")
	}
	if approverCalls != 1 {
		t.Fatalf("approver calls = %d, want 1", approverCalls)
	}
}

func TestPermissionWorkspaceOutsidePathDenied(t *testing.T) {
	workspace := t.TempDir()
	perm := NewStaticPermission(nil, nil)
	perm.Workspace = workspace

	inside := filepath.Join(workspace, "notes.txt")
	decision, _, err := perm.Check(context.Background(), PermissionRequest{
		ToolCall:  ToolCall{ID: "1", Name: "read_file", Args: json.RawMessage(`{"path":"` + inside + `"}`)},
		Workspace: workspace,
	})
	if err != nil {
		t.Fatalf("inside Check: %v", err)
	}
	if decision != PermissionAllow {
		t.Fatalf("inside workspace decision = %q, want allow", decision)
	}

	for _, raw := range []string{
		`{"path":"/etc/passwd"}`,
		`{"path":"../outside.txt"}`,
	} {
		decision, reason, err := perm.Check(context.Background(), PermissionRequest{
			ToolCall:  ToolCall{ID: "2", Name: "read_file", Args: json.RawMessage(raw)},
			Workspace: workspace,
		})
		if err != nil {
			t.Fatalf("outside Check(%s): %v", raw, err)
		}
		if decision != PermissionDeny {
			t.Fatalf("outside Check(%s) decision = %q, want deny", raw, decision)
		}
		if reason == "" {
			t.Fatalf("outside Check(%s) returned empty reason", raw)
		}
	}
}
