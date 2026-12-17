package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"AIxVuln/dispatch"
	"AIxVuln/graph"
	"AIxVuln/labgraph"
	"AIxVuln/safety"
)

type mainFixedGuardrail struct {
	class safety.CommandClass
}

func (g mainFixedGuardrail) Classify(ctx context.Context, command string) (safety.CommandClass, float64, error) {
	return g.class, 0.99, nil
}

func TestConfigureLabGraphStoreOnly(t *testing.T) {
	st, err := graph.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("open graph: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t.Cleanup(labgraph.Reset)

	configureLabGraph(st, nil)
	if !labgraph.Enabled() {
		t.Fatal("labgraph should be enabled")
	}
	if err := labgraph.GuardCommand(context.Background(), "ls"); err != nil {
		t.Fatalf("store-only GuardCommand = %v, want nil", err)
	}
	if _, err := labgraph.EnsureProject(context.Background(), labgraph.Spec{
		ID: "main-1", Title: "t", Origin: "lab:blackbox", Goal: "g",
	}); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
}

func TestConfigureLabGraphWithV3Guardrail(t *testing.T) {
	st, err := graph.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("open graph: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t.Cleanup(labgraph.Reset)

	configureLabGraph(st, &dispatch.V3Components{
		Settings:  dispatch.V3Settings{EngagementMode: "validation"},
		Guardrail: mainFixedGuardrail{class: safety.ClassForbidden},
	})
	if err := labgraph.GuardCommand(context.Background(), "id"); !errors.Is(err, safety.ErrForbidden) {
		t.Fatalf("GuardCommand err = %v, want ErrForbidden", err)
	}
}

func TestConfigureLabGraphNilStoreResets(t *testing.T) {
	configureLabGraph(nil, nil)
	if labgraph.Enabled() {
		t.Fatal("labgraph should be disabled when store is nil")
	}
}
