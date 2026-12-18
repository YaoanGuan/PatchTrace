package harness

import (
	"context"
	"fmt"
	"strings"
)

// LoopConfig configures the bounded agent loop.
type LoopConfig struct {
	Model            Model
	Dispatcher       ToolDispatcher
	Permissions      PermissionChecker
	Hooks            *HookBus
	MaxTurns         int
	MaxStopContinues int
	NonInteractive   bool
	Workspace        string
	Todo             *TodoManager
	Compactor        *Compactor
	IsContextLimit   func(error) bool
}

// Loop is a bounded model/tool loop with permission checks and lifecycle hooks.
type Loop struct {
	cfg   LoopConfig
	hooks *HookBus
}

// NewLoop validates config and applies defaults.
func NewLoop(cfg LoopConfig) (*Loop, error) {
	if cfg.Model == nil {
		return nil, fmt.Errorf("harness: model is required")
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("harness: dispatcher is required")
	}
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = DefaultMaxTurns
	}
	if cfg.MaxStopContinues == 0 {
		cfg.MaxStopContinues = DefaultMaxStopContinues
	}
	hooks := cfg.Hooks
	if hooks == nil {
		hooks = NewHookBus()
	}
	return &Loop{cfg: cfg, hooks: hooks}, nil
}

// Run executes the loop until a final answer, a stop-hook cap, the turn budget
// or an error. Unfinished results have Done=false and are never reported as
// success.
func (l *Loop) Run(ctx context.Context, in RunInput) (RunResult, error) {
	transcript := cloneMessages(in.Messages)
	if in.Goal != "" {
		needGoal := len(transcript) == 0
		if !needGoal {
			last := transcript[len(transcript)-1]
			needGoal = last.Role != RoleUser || last.Content != in.Goal
		}
		if needGoal {
			transcript = append(transcript, Message{Role: RoleUser, Content: in.Goal})
		}
	}
	hookPrompt := in.Goal
	if hookPrompt == "" {
		for i := len(transcript) - 1; i >= 0; i-- {
			if transcript[i].Role == RoleUser {
				hookPrompt = transcript[i].Content
				break
			}
		}
	}
	if _, err := l.hooks.Trigger(ctx, HookUserPromptSubmit, HookInput{Prompt: hookPrompt}); err != nil {
		return RunResult{Transcript: transcript, Done: false, StopReason: "hook_error"}, err
	}

	maxTurns := l.cfg.MaxTurns
	if in.MaxTurns > 0 {
		maxTurns = in.MaxTurns
	}
	turns := 0
	stopContinues := 0
	reactiveCompactUsed := false
	for turns < maxTurns {
		if err := ctx.Err(); err != nil {
			return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "canceled"}, err
		}
		turns++
		var resp CompletionResponse
		for {
			req := CompletionRequest{
				Messages: cloneMessages(transcript),
				Tools:    l.toolDefs(),
			}
			var err error
			resp, err = l.cfg.Model.Complete(ctx, req)
			if err == nil {
				break
			}
			if l.cfg.Compactor != nil && l.cfg.IsContextLimit != nil && l.cfg.IsContextLimit(err) && !reactiveCompactUsed {
				reactiveCompactUsed = true
				activeRequest := lastUserContent(transcript)
				compacted, cerr := l.cfg.Compactor.Compact(ctx, transcript, activeRequest)
				if cerr != nil {
					return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "compact_error"}, cerr
				}
				transcript = compacted
				continue
			}
			return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "model_error"}, err
		}
		assistant := Message{
			Role:      RoleAssistant,
			Content:   resp.Content,
			ToolCalls: cloneToolCalls(resp.ToolCalls),
		}
		transcript = append(transcript, assistant)
		if len(assistant.ToolCalls) == 0 {
			goalForHook := in.Goal
			if strings.TrimSpace(goalForHook) == "" {
				goalForHook = hookPrompt
			}
			decision, err := l.hooks.Trigger(ctx, HookStop, HookInput{
				Prompt:     hookPrompt,
				Goal:       goalForHook,
				Transcript: cloneMessages(transcript),
			})
			if err != nil {
				return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "hook_error"}, err
			}
			if decision != nil && decision.Continue {
				stopContinues++
				if stopContinues > l.cfg.MaxStopContinues {
					return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "stop_hook_cap"}, nil
				}
				prompt := strings.TrimSpace(decision.Prompt)
				if prompt == "" {
					prompt = "Continue working toward the goal."
				}
				transcript = append(transcript, Message{Role: RoleUser, Content: prompt})
				continue
			}
			return RunResult{
				Transcript: transcript,
				Final:      resp.Content,
				Turns:      turns,
				Done:       true,
				StopReason: "final",
			}, nil
		}

		todoUpdated := false
		for _, call := range assistant.ToolCalls {
			result, hookErr := l.handleToolCall(ctx, call)
			if hookErr != nil {
				return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "hook_error"}, hookErr
			}
			if l.cfg.Todo != nil && call.Name == "todo_write" && !result.IsError {
				todoUpdated = true
			}
			transcript = append(transcript, Message{
				Role:       RoleTool,
				Content:    result.Content,
				ToolCallID: result.CallID,
			})
		}
		if l.cfg.Todo != nil {
			remind := l.cfg.Todo.ObserveRound(todoUpdated)
			if remind && len(transcript) > 0 && transcript[len(transcript)-1].Role == RoleTool {
				transcript[len(transcript)-1].Content += "\n<reminder>Update your todos.</reminder>"
			}
		}
	}
	return RunResult{Transcript: transcript, Turns: turns, Done: false, StopReason: "max_turns"}, nil
}

func lastUserContent(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == RoleUser {
			return messages[i].Content
		}
	}
	return ""
}

func (l *Loop) toolDefs() []ToolDef {
	tools := cloneToolDefs(l.cfg.Dispatcher.Tools())
	if l.cfg.Todo == nil {
		return tools
	}
	for _, def := range tools {
		if def.Name == "todo_write" {
			return tools
		}
	}
	return append(tools, todoWriteToolDef())
}

func (l *Loop) handleToolCall(ctx context.Context, call ToolCall) (ToolResult, error) {
	result := ToolResult{CallID: call.ID, Name: call.Name}
	preDecision, preErr := l.hooks.Trigger(ctx, HookPreToolUse, HookInput{ToolCall: call})
	switch {
	case preErr != nil:
		result.IsError = true
		result.Content = fmt.Sprintf("error: pre-tool hook blocked call: %v", preErr)
	case preDecision != nil && preDecision.Block:
		result.IsError = true
		result.Content = strings.TrimSpace(preDecision.Reason)
		if result.Content == "" {
			result.Content = "blocked by PreToolUse hook"
		}
	default:
		allowed, reason, permErr := l.authorize(ctx, call)
		switch {
		case permErr != nil:
			result.IsError = true
			result.Content = fmt.Sprintf("error: permission check failed: %v", permErr)
		case !allowed:
			result.IsError = true
			result.Content = reason
		default:
			if l.cfg.Todo != nil && call.Name == "todo_write" {
				result = l.handleTodoWrite(call)
			} else {
				result = l.cfg.Dispatcher.Dispatch(ctx, call)
				if call.ID != "" {
					result.CallID = call.ID
				}
				if result.Name == "" {
					result.Name = call.Name
				}
			}
		}
	}

	postDecision, postErr := l.hooks.Trigger(ctx, HookPostToolUse, HookInput{
		ToolCall:   call,
		ToolResult: &result,
	})
	if postErr != nil {
		return result, postErr
	}
	if postDecision != nil && postDecision.Block {
		result.IsError = true
		if reason := strings.TrimSpace(postDecision.Reason); reason != "" {
			result.Content = reason
		}
	}
	return result, nil
}

func (l *Loop) authorize(ctx context.Context, call ToolCall) (bool, string, error) {
	if l.cfg.Permissions == nil {
		return true, "", nil
	}
	req := PermissionRequest{
		ToolCall:       call,
		Workspace:      l.cfg.Workspace,
		NonInteractive: l.cfg.NonInteractive,
	}
	decision, reason, err := l.cfg.Permissions.Check(ctx, req)
	if err != nil {
		return false, "", err
	}
	if decision == PermissionAsk && l.cfg.NonInteractive {
		return false, "non-interactive mode requires approval; denied", nil
	}
	switch decision {
	case PermissionAllow:
		return true, "", nil
	case PermissionDeny, PermissionAsk:
		if strings.TrimSpace(reason) == "" {
			reason = fmt.Sprintf("permission %s", decision)
		}
		return false, reason, nil
	default:
		return false, fmt.Sprintf("invalid permission decision %q", decision), nil
	}
}

func (l *Loop) handleTodoWrite(call ToolCall) ToolResult {
	res := ToolResult{CallID: call.ID, Name: call.Name}
	items, err := parseTodoWriteArgs(call.Args)
	if err != nil {
		res.IsError = true
		res.Content = fmt.Sprintf("error: invalid todo arguments: %v", err)
		return res
	}
	if err := l.cfg.Todo.Update(items); err != nil {
		res.IsError = true
		res.Content = fmt.Sprintf("error: todo update failed: %v", err)
		return res
	}
	res.Content = l.cfg.Todo.Render()
	return res
}
