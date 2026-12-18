package harness

import (
	"context"
	"fmt"
	"sync"
)

// HookEvent identifies a harness lifecycle point.
type HookEvent string

const (
	HookUserPromptSubmit HookEvent = "UserPromptSubmit"
	HookPreToolUse       HookEvent = "PreToolUse"
	HookPostToolUse      HookEvent = "PostToolUse"
	HookStop             HookEvent = "Stop"
)

// HookInput carries the event payload delivered to hooks.
type HookInput struct {
	Event      HookEvent
	Prompt     string
	Goal       string
	Transcript []Message
	ToolCall   ToolCall
	ToolResult *ToolResult
	Reason     string
}

// HookDecision lets a hook block, continue or annotate a lifecycle event.
type HookDecision struct {
	Block    bool
	Reason   string
	Continue bool
	Prompt   string
}

// HookFunc handles one hook event. Returning nil means "pass through".
type HookFunc func(ctx context.Context, input HookInput) (*HookDecision, error)

// Hook binds a callback to one event.
type Hook struct {
	Event HookEvent
	Func  HookFunc
}

// HookBus triggers hooks in registration order with first-non-nil short circuit.
type HookBus struct {
	mu    sync.RWMutex
	hooks map[HookEvent][]Hook
}

// NewHookBus creates an empty hook bus.
func NewHookBus() *HookBus {
	return &HookBus{hooks: make(map[HookEvent][]Hook)}
}

// Register appends a hook for its event. Nil callbacks are ignored.
func (b *HookBus) Register(h Hook) {
	if b == nil || h.Func == nil {
		return
	}
	b.mu.Lock()
	if b.hooks == nil {
		b.hooks = make(map[HookEvent][]Hook)
	}
	b.hooks[h.Event] = append(b.hooks[h.Event], h)
	b.mu.Unlock()
}

// Trigger runs hooks for event in order. The first non-nil decision is
// returned immediately. Panics and errors are converted to errors.
func (b *HookBus) Trigger(ctx context.Context, event HookEvent, input HookInput) (*HookDecision, error) {
	if b == nil {
		return nil, nil
	}
	b.mu.RLock()
	hooks := append([]Hook(nil), b.hooks[event]...)
	b.mu.RUnlock()
	input.Event = event
	for _, h := range hooks {
		decision, err := invokeHook(ctx, event, h, input)
		if err != nil {
			return nil, err
		}
		if decision != nil {
			return decision, nil
		}
	}
	return nil, nil
}

func invokeHook(ctx context.Context, event HookEvent, h Hook, input HookInput) (decision *HookDecision, err error) {
	defer func() {
		if r := recover(); r != nil {
			decision = nil
			err = fmt.Errorf("hook %s panicked: %v", event, r)
		}
	}()
	decision, err = h.Func(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("hook %s: %w", event, err)
	}
	return decision, nil
}
