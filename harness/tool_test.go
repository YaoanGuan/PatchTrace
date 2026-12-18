package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestToolOutputTruncated(t *testing.T) {
	reg := NewRegistry()
	huge := strings.Repeat("x", DefaultMaxToolOutputChars+500)
	if err := reg.Register(ToolDef{Name: "big", Description: "big output"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return huge, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	res := reg.Dispatch(context.Background(), ToolCall{ID: "call-1", Name: "big", Args: json.RawMessage(`{}`)})
	if res.IsError {
		t.Fatalf("Dispatch error: %+v", res)
	}
	if res.CallID != "call-1" || res.Name != "big" {
		t.Fatalf("result identity = %+v", res)
	}
	if !strings.Contains(res.Content, "truncated") {
		t.Fatalf("output was not marked truncated: %q", res.Content[max(0, len(res.Content)-80):])
	}
	if strings.Count(res.Content, "x") != DefaultMaxToolOutputChars {
		t.Fatalf("kept x chars = %d, want %d", strings.Count(res.Content, "x"), DefaultMaxToolOutputChars)
	}
}

func TestToolInvalidJSONArgsStructuredError(t *testing.T) {
	reg := NewRegistry()
	called := false
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		called = true
		return string(args), nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	res := reg.Dispatch(context.Background(), ToolCall{ID: "call-1", Name: "echo", Args: json.RawMessage(`{"bad"`)})
	if !res.IsError {
		t.Fatalf("invalid JSON result = %+v, want IsError=true", res)
	}
	if !strings.Contains(res.Content, "invalid arguments") {
		t.Fatalf("content = %q, want invalid arguments", res.Content)
	}
	if called {
		t.Fatal("handler must not run for invalid JSON")
	}
}

func TestToolValidateRejectsArgs(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{
		Name:        "strict",
		Description: "strict",
		Validate: func(args json.RawMessage) error {
			return errors.New("bad field")
		},
	}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	res := reg.Dispatch(context.Background(), ToolCall{ID: "call-1", Name: "strict", Args: json.RawMessage(`{}`)})
	if !res.IsError || !strings.Contains(res.Content, "bad field") {
		t.Fatalf("result = %+v, want validation error", res)
	}
}

func TestToolRegistryRejectsInvalidRegistrations(t *testing.T) {
	reg := NewRegistry()
	fn := func(ctx context.Context, args json.RawMessage) (string, error) { return "ok", nil }
	if err := reg.Register(ToolDef{Name: " "}, fn); err == nil {
		t.Fatal("expected empty tool name to be rejected")
	}
	if err := reg.Register(ToolDef{Name: "dup"}, fn); err != nil {
		t.Fatalf("first register: %v", err)
	}
	if err := reg.Register(ToolDef{Name: "dup"}, fn); err == nil {
		t.Fatal("expected duplicate tool name to be rejected")
	}
	if err := reg.Register(ToolDef{Name: "nilfn"}, nil); err == nil {
		t.Fatal("expected nil tool func to be rejected")
	}
	tools := reg.Tools()
	if len(tools) != 1 || tools[0].Name != "dup" {
		t.Fatalf("tools = %+v, want only dup", tools)
	}
}
