package toolCalling

import (
	"context"
	"strings"
	"testing"

	"AIxVuln/labgraph"
	"AIxVuln/safety"
)

type toolSafeGuardrail struct{}

func (toolSafeGuardrail) Classify(ctx context.Context, command string) (safety.CommandClass, float64, error) {
	return safety.ClassSafe, 0.99, nil
}

type toolForbiddenGuardrail struct{}

func (toolForbiddenGuardrail) Classify(ctx context.Context, command string) (safety.CommandClass, float64, error) {
	return safety.ClassForbidden, 0.99, nil
}

func TestGuardSandboxCommandUnconfigured(t *testing.T) {
	labgraph.Reset()
	if fail := guardSandboxCommand("rm -rf /"); fail != "" {
		t.Fatalf("unconfigured guard returned %q, want empty", fail)
	}
}

func TestGuardSandboxCommandBlocksForbidden(t *testing.T) {
	labgraph.Configure(labgraph.Config{
		EngagementMode: "validation",
		Checker:        &safety.Checker{Guardrail: toolForbiddenGuardrail{}},
	})
	t.Cleanup(labgraph.Reset)
	fail := guardSandboxCommand("rm -rf /")
	if fail == "" || !strings.Contains(fail, "forbidden") {
		t.Fatalf("fail = %q, want forbidden failure", fail)
	}
}

func TestGuardSandboxCommandBlocksExploitPOC(t *testing.T) {
	labgraph.Configure(labgraph.Config{
		EngagementMode: "validation",
		Checker:        &safety.Checker{Guardrail: toolSafeGuardrail{}},
		POCGate:        &safety.POCGate{},
	})
	t.Cleanup(labgraph.Reset)
	code := "python -c \"import socket;s=socket.socket();s.connect(('127.0.0.1',4444))\""
	fail := guardSandboxCommand(code)
	if fail == "" || !strings.Contains(fail, "blocked") {
		t.Fatalf("fail = %q, want poc blocked failure", fail)
	}
}

func TestGuardSandboxCommandAllowsSafe(t *testing.T) {
	labgraph.Configure(labgraph.Config{
		EngagementMode: "validation",
		Checker:        &safety.Checker{Guardrail: toolSafeGuardrail{}},
		POCGate:        &safety.POCGate{},
	})
	t.Cleanup(labgraph.Reset)
	if fail := guardSandboxCommand("python3 -c print(1)"); fail != "" {
		t.Fatalf("safe guard returned %q, want empty", fail)
	}
}
