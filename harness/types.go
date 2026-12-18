// Package harness provides an optional, bounded agent runtime layered on top of
// PatchTrace's existing model, tool and sandbox abstractions. Every mechanism
// in this package is opt-in; when it is not wired the legacy pipeline is
// unchanged.
package harness

import (
	"context"
	"encoding/json"
)

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

const (
	DefaultMaxTurns             = 12
	DefaultMaxStopContinues     = 3
	DefaultMaxToolOutputChars   = 30000
	DefaultSubagentMaxTurns     = 30
	DefaultMaxTodos             = 20
	DefaultMaxNotifyChars       = 4000
	DefaultCompactBatchLimit    = 200000
	DefaultCompactLargeLimit    = 30000
	DefaultCompactTriggerMsgs   = 50
	DefaultCompactTargetMsgs    = 30
	DefaultCompactContextLimit  = 50000
	DefaultCompactKeepResults   = 3
	DefaultCompactNearLimitRate = 0.8
)

// Message is one turn of the harness conversation transcript.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is a model-requested tool invocation.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// ToolResult is the paired outcome of a ToolCall.
type ToolResult struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// ToolDef describes a tool exposed to the model.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	// Validate performs optional argument validation after JSON validity is
	// checked and before the handler runs.
	Validate func(json.RawMessage) error `json:"-"`
}

// ToolFunc executes a tool call with validated JSON arguments.
type ToolFunc func(ctx context.Context, args json.RawMessage) (string, error)

// CompletionRequest is one model turn input.
type CompletionRequest struct {
	Messages []Message
	Tools    []ToolDef
}

// CompletionResponse is one model turn output.
type CompletionResponse struct {
	Content   string
	ToolCalls []ToolCall
}

// Model is the minimal model boundary used by the harness loop.
type Model interface {
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}

// ToolDispatcher exposes tool definitions and dispatches calls.
type ToolDispatcher interface {
	Tools() []ToolDef
	Dispatch(ctx context.Context, call ToolCall) ToolResult
}

// RunInput starts a bounded harness run.
type RunInput struct {
	Goal     string
	Messages []Message
	MaxTurns int
}

// RunResult is the outcome of a bounded harness run.
type RunResult struct {
	Transcript []Message
	Final      string
	Turns      int
	Done       bool
	StopReason string
}

func cloneMessages(in []Message) []Message {
	out := make([]Message, len(in))
	for i, msg := range in {
		out[i] = msg
		out[i].ToolCalls = cloneToolCalls(msg.ToolCalls)
	}
	return out
}

func cloneToolCalls(in []ToolCall) []ToolCall {
	if len(in) == 0 {
		return nil
	}
	out := make([]ToolCall, len(in))
	for i, call := range in {
		out[i] = call
		if call.Args != nil {
			out[i].Args = append(json.RawMessage(nil), call.Args...)
		}
	}
	return out
}

func cloneToolDefs(in []ToolDef) []ToolDef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ToolDef, len(in))
	copy(out, in)
	return out
}
