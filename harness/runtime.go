package harness

import (
	"context"
	"fmt"
	"strings"
)

// RuntimeConfig assembles the opt-in harness mechanisms around a base loop.
// Every mechanism is off unless its explicit switch is set.
type RuntimeConfig struct {
	LoopConfig
	TodoEnabled       bool
	SkillsEnabled     bool
	CompactionEnabled bool
	BackgroundEnabled bool
	Skills            *SkillLoader
	Background        *BackgroundManager
}

// Runtime is an assembled harness run loop.
type Runtime struct {
	cfg  RuntimeConfig
	loop *Loop
}

// NewRuntime validates and assembles the configured harness mechanisms.
// Disabled mechanisms are stripped from the loop configuration.
func NewRuntime(cfg RuntimeConfig) (*Runtime, error) {
	loopCfg := cfg.LoopConfig
	if !cfg.TodoEnabled {
		loopCfg.Todo = nil
	}
	if !cfg.CompactionEnabled {
		loopCfg.Compactor = nil
		loopCfg.IsContextLimit = nil
	}
	if cfg.SkillsEnabled && cfg.Skills != nil {
		if err := cfg.Skills.Scan(); err != nil {
			return nil, fmt.Errorf("harness: initialize skills: %w", err)
		}
	}
	loop, err := NewLoop(loopCfg)
	if err != nil {
		return nil, err
	}
	return &Runtime{cfg: cfg, loop: loop}, nil
}

// Run executes one harness run with the enabled mechanisms active.
func (r *Runtime) Run(ctx context.Context, in RunInput) (RunResult, error) {
	if r == nil || r.loop == nil {
		return RunResult{}, fmt.Errorf("harness: runtime is not initialized")
	}
	input := in
	input.Messages = cloneMessages(in.Messages)
	if r.cfg.SkillsEnabled && r.cfg.Skills != nil {
		if prompt := strings.TrimSpace(r.cfg.Skills.SystemPrompt("")); prompt != "" {
			input.Messages = append([]Message{{Role: RoleSystem, Content: prompt}}, input.Messages...)
		}
	}
	if r.cfg.BackgroundEnabled && r.cfg.Background != nil {
		notes, err := r.cfg.Background.PendingNotifications(ctx)
		if err != nil {
			return RunResult{}, err
		}
		for _, note := range notes {
			input.Messages = append(input.Messages, Message{Role: RoleUser, Content: note})
		}
	}
	return r.loop.Run(ctx, input)
}

// Close releases runtime-owned resources such as background tasks.
func (r *Runtime) Close(ctx context.Context) error {
	if r == nil || !r.cfg.BackgroundEnabled || r.cfg.Background == nil {
		return nil
	}
	return r.cfg.Background.Close(ctx)
}
