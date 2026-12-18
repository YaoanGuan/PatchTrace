package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Registry is a concurrency-safe tool registry with structured error results.
type Registry struct {
	mu                 sync.RWMutex
	defs               map[string]ToolDef
	funcs              map[string]ToolFunc
	MaxToolOutputChars int
}

// NewRegistry returns an empty registry using DefaultMaxToolOutputChars.
func NewRegistry() *Registry {
	return &Registry{
		defs:               make(map[string]ToolDef),
		funcs:              make(map[string]ToolFunc),
		MaxToolOutputChars: DefaultMaxToolOutputChars,
	}
}

// Register adds a tool. Empty names, duplicate names and nil handlers are
// rejected without mutating the registry.
func (r *Registry) Register(def ToolDef, fn ToolFunc) error {
	if r == nil {
		return fmt.Errorf("harness: nil registry")
	}
	def.Name = strings.TrimSpace(def.Name)
	if def.Name == "" {
		return fmt.Errorf("harness: tool name is required")
	}
	if fn == nil {
		return fmt.Errorf("harness: tool %q handler is required", def.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registerLocked(def, fn)
}

// registerLocked inserts def/fn while r.mu is held by the caller.
func (r *Registry) registerLocked(def ToolDef, fn ToolFunc) error {
	if r.defs == nil {
		r.defs = make(map[string]ToolDef)
	}
	if r.funcs == nil {
		r.funcs = make(map[string]ToolFunc)
	}
	if _, exists := r.defs[def.Name]; exists {
		return fmt.Errorf("harness: tool %q already registered", def.Name)
	}
	r.defs[def.Name] = def
	r.funcs[def.Name] = fn
	return nil
}

// Tools returns a deterministic snapshot of registered tool definitions.
func (r *Registry) Tools() []ToolDef {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.defs))
	for name := range r.defs {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ToolDef, 0, len(names))
	for _, name := range names {
		out = append(out, r.defs[name])
	}
	r.mu.RUnlock()
	return out
}

// Dispatch validates and executes one tool call. Unknown tools, invalid
// arguments, validation errors, handler errors and panics all become
// structured IsError tool results.
func (r *Registry) Dispatch(ctx context.Context, call ToolCall) ToolResult {
	res := ToolResult{CallID: call.ID, Name: call.Name}
	if r == nil {
		res.Content = "error: tool registry is nil"
		res.IsError = true
		return res
	}
	r.mu.RLock()
	fn, ok := r.funcs[call.Name]
	def := r.defs[call.Name]
	maxChars := r.MaxToolOutputChars
	r.mu.RUnlock()
	if !ok || fn == nil {
		res.Content = fmt.Sprintf("error: unknown tool %q", call.Name)
		res.IsError = true
		return res
	}
	args := call.Args
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) {
		res.Content = fmt.Sprintf("error: invalid arguments for tool %q: not valid JSON", call.Name)
		res.IsError = true
		return res
	}
	if def.Validate != nil {
		if err := invokeToolValidate(def, args); err != nil {
			res.Content = fmt.Sprintf("error: invalid arguments for tool %q: %v", call.Name, err)
			res.IsError = true
			return res
		}
	}
	output, err := invokeTool(ctx, fn, args)
	if err != nil {
		res.Content = fmt.Sprintf("error: %v", err)
		res.IsError = true
		return res
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxToolOutputChars
	}
	res.Content = truncateToolOutput(output, maxChars)
	return res
}

func invokeToolValidate(def ToolDef, args json.RawMessage) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool %s validate panicked: %v", def.Name, r)
		}
	}()
	return def.Validate(args)
}

func invokeTool(ctx context.Context, fn ToolFunc, args json.RawMessage) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			out = ""
			err = fmt.Errorf("tool panicked: %v", r)
		}
	}()
	return fn(ctx, args)
}

func truncateToolOutput(s string, maxChars int) string {
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars]) + fmt.Sprintf("\n...[truncated %d chars]", len(runes)-maxChars)
}
