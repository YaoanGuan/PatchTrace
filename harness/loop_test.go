package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeModel struct {
	mu        sync.Mutex
	responses []CompletionResponse
	requests  []CompletionRequest
	calls     int
}

func (m *fakeModel) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	msgCopy := make([]Message, len(req.Messages))
	copy(msgCopy, req.Messages)
	reqCopy := CompletionRequest{Messages: msgCopy, Tools: append([]ToolDef(nil), req.Tools...)}
	m.requests = append(m.requests, reqCopy)
	if len(m.responses) == 0 {
		return CompletionResponse{}, errors.New("fake model has no scripted response")
	}
	idx := m.calls - 1
	if idx >= len(m.responses) {
		idx = len(m.responses) - 1
	}
	return m.responses[idx], nil
}

type countingDispatcher struct {
	mu       sync.Mutex
	registry *Registry
	calls    int
}

func (d *countingDispatcher) Tools() []ToolDef {
	if d.registry == nil {
		return nil
	}
	return d.registry.Tools()
}

func (d *countingDispatcher) Dispatch(ctx context.Context, call ToolCall) ToolResult {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	return d.registry.Dispatch(ctx, call)
}

func TestLoopPairsToolUseResult(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo args"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return string(args), nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{
			{ID: "call-1", Name: "echo", Args: json.RawMessage(`{"n":1}`)},
			{ID: "call-2", Name: "echo", Args: json.RawMessage(`{"n":2}`)},
		}},
		{Content: "done"},
	}}
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go", MaxTurns: 5})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "done" || res.Turns != 2 {
		t.Fatalf("result = %+v, want Done=true Final=done Turns=2", res)
	}
	if len(model.requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(model.requests))
	}

	var assistantCalls []ToolCall
	var toolMsgs []Message
	for _, msg := range res.Transcript {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			assistantCalls = append(assistantCalls, msg.ToolCalls...)
		}
		if msg.Role == "tool" {
			toolMsgs = append(toolMsgs, msg)
		}
	}
	if len(assistantCalls) != 2 {
		t.Fatalf("assistant tool calls = %d, want 2", len(assistantCalls))
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("tool result messages = %d, want 2", len(toolMsgs))
	}
	for i, call := range assistantCalls {
		if toolMsgs[i].ToolCallID != call.ID {
			t.Fatalf("tool result %d CallID = %q, want %q", i, toolMsgs[i].ToolCallID, call.ID)
		}
	}
	secondReq := model.requests[1].Messages
	if len(secondReq) < 4 {
		t.Fatalf("second request messages = %d, want >=4", len(secondReq))
	}
}

func TestLoopUnknownToolReturnsStructuredError(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "missing", Args: json.RawMessage(`{}`)}}},
		{Content: "recovered"},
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
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Hooks: bus, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "recovered" {
		t.Fatalf("result = %+v, want loop to continue to final", res)
	}
	if observed == nil || !observed.IsError || !strings.Contains(observed.Content, "unknown tool") {
		t.Fatalf("observed tool result = %+v, want IsError with unknown tool", observed)
	}
}

func TestLoopToolPanicBecomesToolError(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "boom", Description: "panic"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		panic("kaboom")
	}); err != nil {
		t.Fatalf("register boom: %v", err)
	}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "boom", Args: json.RawMessage(`{}`)}}},
		{Content: "after-panic"},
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
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Hooks: bus, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "after-panic" {
		t.Fatalf("result = %+v, want loop to continue after panic", res)
	}
	if observed == nil || !observed.IsError || !strings.Contains(observed.Content, "panic") {
		t.Fatalf("observed tool result = %+v, want IsError with panic", observed)
	}
}

func TestPreToolUseBlockSkipsDispatch(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	dispatcher := &countingDispatcher{registry: reg}
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "echo", Args: json.RawMessage(`{}`)}}},
		{Content: "done"},
	}}
	bus := NewHookBus()
	bus.Register(Hook{Event: HookPreToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		return &HookDecision{Block: true, Reason: "blocked by policy"}, nil
	}})
	var observed *ToolResult
	bus.Register(Hook{Event: HookPostToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		if in.ToolResult != nil {
			cp := *in.ToolResult
			observed = &cp
		}
		return nil, nil
	}})
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: dispatcher, Hooks: bus, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done {
		t.Fatalf("result = %+v, want done after blocked tool", res)
	}
	if dispatcher.calls != 0 {
		t.Fatalf("dispatcher calls = %d, want 0", dispatcher.calls)
	}
	if observed == nil || !observed.IsError || !strings.Contains(observed.Content, "blocked by policy") {
		t.Fatalf("observed tool result = %+v, want block reason", observed)
	}
}

func TestStopHookCapped(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{{Content: "still working"}}}
	bus := NewHookBus()
	bus.Register(Hook{Event: HookStop, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		return &HookDecision{Continue: true, Prompt: "keep going"}, nil
	}})
	loop, err := NewLoop(LoopConfig{
		Model:            model,
		Dispatcher:       reg,
		Hooks:            bus,
		MaxTurns:         10,
		MaxStopContinues: 2,
	})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.StopReason != "stop_hook_cap" {
		t.Fatalf("StopReason = %q, want stop_hook_cap", res.StopReason)
	}
	if res.Done {
		t.Fatalf("result = %+v, want Done=false at stop hook cap", res)
	}
	if model.calls > 3 {
		t.Fatalf("model calls = %d, want <= MaxStopContinues+1 (3)", model.calls)
	}
	if model.calls != 3 {
		t.Fatalf("model calls = %d, want 3", model.calls)
	}
}

func TestUserPromptSubmitDoesNotRewrite(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{{Content: "done"}}}
	bus := NewHookBus()
	hookCalled := false
	bus.Register(Hook{Event: HookUserPromptSubmit, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		hookCalled = true
		return &HookDecision{Prompt: "rewritten prompt"}, nil
	}})
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Hooks: bus, MaxTurns: 3})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), RunInput{Goal: "original goal"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !hookCalled {
		t.Fatal("UserPromptSubmit hook was not called")
	}
	if len(model.requests) == 0 {
		t.Fatal("model received no requests")
	}
	for _, msg := range model.requests[0].Messages {
		if msg.Role == "user" && msg.Content == "rewritten prompt" {
			t.Fatal("UserPromptSubmit rewrote the prompt sent to the model")
		}
	}
	foundOriginal := false
	for _, msg := range model.requests[0].Messages {
		if msg.Role == "user" && msg.Content == "original goal" {
			foundOriginal = true
		}
	}
	if !foundOriginal {
		t.Fatalf("model first request did not contain original goal: %+v", model.requests[0].Messages)
	}
}

func TestLoopHookErrorReturnsError(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{{Content: "done"}}}
	bus := NewHookBus()
	bus.Register(Hook{Event: HookStop, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		return nil, errors.New("stop hook failed")
	}})
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Hooks: bus, MaxTurns: 3})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err == nil {
		t.Fatalf("Run returned nil error, result = %+v", res)
	}
	if res.Done {
		t.Fatalf("result = %+v, want Done=false on hook error", res)
	}
}
