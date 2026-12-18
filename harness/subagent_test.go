package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSubagentFreshMessages(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{
		{Content: "one"},
		{Content: "two"},
	}}
	sub, err := NewSubagent(SubagentConfig{Model: model, Dispatcher: reg})
	if err != nil {
		t.Fatalf("NewSubagent: %v", err)
	}
	got, err := sub.Run(context.Background(), "first prompt")
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if got != "one" {
		t.Fatalf("first result = %q, want one", got)
	}
	got, err = sub.Run(context.Background(), "second prompt")
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got != "two" {
		t.Fatalf("second result = %q, want two", got)
	}
	if len(model.requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(model.requests))
	}
	for i, want := range []string{"first prompt", "second prompt"} {
		msgs := model.requests[i].Messages
		if len(msgs) != 1 {
			t.Fatalf("run %d first request messages = %+v, want only user prompt", i+1, msgs)
		}
		if msgs[0].Role != RoleUser || msgs[0].Content != want {
			t.Fatalf("run %d first message = %+v, want user %q", i+1, msgs[0], want)
		}
	}
}

func TestSubagentNoRecursiveTask(t *testing.T) {
	reg := NewRegistry()
	parentTaskCalls := 0
	if err := reg.Register(ToolDef{Name: "task", Description: "delegate"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		parentTaskCalls++
		return "parent-task-ran", nil
	}); err != nil {
		t.Fatalf("register task: %v", err)
	}
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	parent := &countingDispatcher{registry: reg}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "task", Args: json.RawMessage(`{"prompt":"child"}`)}}},
		{Content: "done"},
	}}
	var observed *ToolResult
	bus := NewHookBus()
	bus.Register(Hook{Event: HookPostToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		if in.ToolResult != nil {
			cp := *in.ToolResult
			observed = &cp
		}
		return nil, nil
	}})
	sub, err := NewSubagent(SubagentConfig{Model: model, Dispatcher: parent, Hooks: bus, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewSubagent: %v", err)
	}
	if _, err := sub.Run(context.Background(), "subtask"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if parentTaskCalls != 0 {
		t.Fatalf("parent task handler calls = %d, want 0", parentTaskCalls)
	}
	if observed == nil || !observed.IsError || !strings.Contains(observed.Content, "task") {
		t.Fatalf("task tool result = %+v, want structured error", observed)
	}
	for _, def := range model.requests[0].Tools {
		if def.Name == "task" {
			t.Fatal("subagent tool list still exposes task")
		}
	}
	foundEcho := false
	for _, def := range model.requests[0].Tools {
		if def.Name == "echo" {
			foundEcho = true
		}
	}
	if !foundEcho {
		t.Fatal("subagent tool list should retain non-dropped tools")
	}
}

func TestSubagentMaxTurnsReturnsError(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "echo", Args: json.RawMessage(`{}`)}}},
	}}
	sub, err := NewSubagent(SubagentConfig{Model: model, Dispatcher: reg})
	if err != nil {
		t.Fatalf("NewSubagent: %v", err)
	}
	summary, err := sub.Run(context.Background(), "never finish")
	if err == nil {
		t.Fatalf("Run error = nil, summary = %q; want max-turn error", summary)
	}
	want := "Subagent stopped after 30 turns without a final answer."
	if summary != want {
		t.Fatalf("summary = %q, want %q", summary, want)
	}
	if model.calls != DefaultSubagentMaxTurns {
		t.Fatalf("model calls = %d, want %d", model.calls, DefaultSubagentMaxTurns)
	}
}

func TestSubagentFinalSummaryOnly(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "INTERMEDIATE", nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "echo", Args: json.RawMessage(`{}`)}}},
		{Content: "  final summary  "},
	}}
	sub, err := NewSubagent(SubagentConfig{Model: model, Dispatcher: reg, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewSubagent: %v", err)
	}
	summary, err := sub.Run(context.Background(), "subtask")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary != "final summary" {
		t.Fatalf("summary = %q, want trimmed final summary", summary)
	}
	if strings.Contains(summary, "INTERMEDIATE") {
		t.Fatalf("summary leaked intermediate messages: %q", summary)
	}
}
