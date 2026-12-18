package harness

import (
	"context"
	"fmt"
	"strings"
)

// SubagentConfig configures an isolated child agent loop.
type SubagentConfig struct {
	Model       Model
	Dispatcher  ToolDispatcher
	Permissions PermissionChecker
	Hooks       *HookBus
	Workspace   string
	MaxTurns    int
}

// FilteredDispatcher hides dropped tools from a child agent and rejects direct
// calls to them without forwarding to the inner dispatcher.
type FilteredDispatcher struct {
	Inner ToolDispatcher
	Drop  []string
}

// Tools returns inner tools without any dropped names.
func (d FilteredDispatcher) Tools() []ToolDef {
	if d.Inner == nil {
		return nil
	}
	dropped := make(map[string]struct{}, len(d.Drop))
	for _, name := range d.Drop {
		dropped[name] = struct{}{}
	}
	inner := d.Inner.Tools()
	out := make([]ToolDef, 0, len(inner))
	for _, def := range inner {
		if _, drop := dropped[def.Name]; drop {
			continue
		}
		out = append(out, def)
	}
	return out
}

// Dispatch rejects dropped tools and otherwise forwards to the inner dispatcher.
func (d FilteredDispatcher) Dispatch(ctx context.Context, call ToolCall) ToolResult {
	for _, name := range d.Drop {
		if name == call.Name {
			return ToolResult{
				CallID:  call.ID,
				Name:    call.Name,
				Content: fmt.Sprintf("error: tool %q is not available in subagent", call.Name),
				IsError: true,
			}
		}
	}
	if d.Inner == nil {
		return ToolResult{
			CallID:  call.ID,
			Name:    call.Name,
			Content: "error: subagent dispatcher is nil",
			IsError: true,
		}
	}
	return d.Inner.Dispatch(ctx, call)
}

// Subagent runs a fresh, bounded child conversation and returns only its final
// summary text to the parent.
type Subagent struct {
	cfg      SubagentConfig
	maxTurns int
}

// NewSubagent validates config and applies DefaultSubagentMaxTurns.
func NewSubagent(cfg SubagentConfig) (*Subagent, error) {
	if cfg.Model == nil {
		return nil, fmt.Errorf("harness: subagent model is required")
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("harness: subagent dispatcher is required")
	}
	maxTurns := cfg.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultSubagentMaxTurns
	}
	cfg.MaxTurns = maxTurns
	return &Subagent{cfg: cfg, maxTurns: maxTurns}, nil
}

// Run starts from a fresh transcript containing only prompt, drops the task
// tool to prevent recursion, and returns the child's final text only.
func (s *Subagent) Run(ctx context.Context, prompt string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("harness: subagent is nil")
	}
	messages := []Message{{Role: RoleUser, Content: prompt}}
	loop, err := NewLoop(LoopConfig{
		Model:       s.cfg.Model,
		Dispatcher:  FilteredDispatcher{Inner: s.cfg.Dispatcher, Drop: []string{"task"}},
		Permissions: s.cfg.Permissions,
		Hooks:       s.cfg.Hooks,
		Workspace:   s.cfg.Workspace,
		MaxTurns:    s.maxTurns,
	})
	if err != nil {
		return "", err
	}
	res, err := loop.Run(ctx, RunInput{Goal: prompt, Messages: messages, MaxTurns: s.maxTurns})
	if err != nil {
		return "", err
	}
	if !res.Done {
		if res.StopReason == "max_turns" {
			msg := fmt.Sprintf("Subagent stopped after %d turns without a final answer.", s.maxTurns)
			return msg, fmt.Errorf("harness: subagent: %s", msg)
		}
		msg := fmt.Sprintf("Subagent stopped without a final answer (%s).", res.StopReason)
		return msg, fmt.Errorf("harness: subagent: %s", msg)
	}
	return strings.TrimSpace(res.Final), nil
}
