package harness

import (
	"context"
	"strings"
	"testing"
)

func TestHooksFirstNonNilShortCircuits(t *testing.T) {
	bus := NewHookBus()
	calls := []string{}
	bus.Register(Hook{Event: HookPreToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		calls = append(calls, "first")
		return nil, nil
	}})
	bus.Register(Hook{Event: HookPreToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		calls = append(calls, "second")
		if in.Event != HookPreToolUse {
			t.Errorf("hook input event = %q, want PreToolUse", in.Event)
		}
		return &HookDecision{Block: true, Reason: "stop here"}, nil
	}})
	bus.Register(Hook{Event: HookPreToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		calls = append(calls, "third")
		return nil, nil
	}})

	decision, err := bus.Trigger(context.Background(), HookPreToolUse, HookInput{
		ToolCall: ToolCall{ID: "1", Name: "exec"},
	})
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	if decision == nil || !decision.Block || decision.Reason != "stop here" {
		t.Fatalf("decision = %+v, want block with reason", decision)
	}
	if len(calls) != 2 || calls[0] != "first" || calls[1] != "second" {
		t.Fatalf("hook call order = %v, want [first second]", calls)
	}
}

func TestHooksPanicReturnsError(t *testing.T) {
	bus := NewHookBus()
	afterPanic := false
	bus.Register(Hook{Event: HookStop, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		panic("hook exploded")
	}})
	bus.Register(Hook{Event: HookStop, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		afterPanic = true
		return nil, nil
	}})

	decision, err := bus.Trigger(context.Background(), HookStop, HookInput{Prompt: "go"})
	if err == nil {
		t.Fatalf("Trigger returned nil error, decision = %+v", decision)
	}
	if !strings.Contains(err.Error(), "panic") {
		t.Fatalf("error = %v, want panic context", err)
	}
	if afterPanic {
		t.Fatal("hooks after a panicking hook must not run")
	}
}
