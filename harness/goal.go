package harness

import (
	"context"
	"fmt"
	"strings"
)

// GoalVerdict is one evaluator judgment about goal completion.
type GoalVerdict struct {
	Done   bool
	Reason string
}

// GoalEvaluator judges whether the goal is complete from the transcript only.
// It has no dispatcher/tool access and must not write the graph.
type GoalEvaluator interface {
	Evaluate(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error)
}

// GoalEvaluatorFunc adapts a function to GoalEvaluator.
type GoalEvaluatorFunc func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error)

// Evaluate calls f.
func (f GoalEvaluatorFunc) Evaluate(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
	return f(ctx, goal, transcript)
}

// GoalRunnerConfig configures an evaluator-driven goal loop.
type GoalRunnerConfig struct {
	Loop              LoopConfig
	Evaluator         GoalEvaluator
	Goal              string
	BackgroundRunning func() bool
	MaxStopBlocks     int
}

// GoalRunner wraps the base loop with a Stop hook that defers to an injected
// evaluator before allowing a final stop.
type GoalRunner struct {
	cfg GoalRunnerConfig
}

// NewGoalRunner validates config and creates a goal runner.
func NewGoalRunner(cfg GoalRunnerConfig) (*GoalRunner, error) {
	if cfg.Evaluator == nil {
		return nil, fmt.Errorf("harness: goal evaluator is required")
	}
	return &GoalRunner{cfg: cfg}, nil
}

func cloneHookBus(b *HookBus) *HookBus {
	cloned := NewHookBus()
	if b == nil {
		return cloned
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for event, hooks := range b.hooks {
		cloned.hooks[event] = append([]Hook(nil), hooks...)
	}
	return cloned
}

// Run executes the base loop under the goal Stop hook. Only an evaluator
// verdict with Done=true yields Done=true; deferred backgrounds, stop caps,
// max turns and evaluator errors all return errors without success.
func (r *GoalRunner) Run(ctx context.Context, in RunInput) (RunResult, error) {
	if r == nil {
		return RunResult{}, fmt.Errorf("harness: goal runner is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		goal = strings.TrimSpace(r.cfg.Goal)
	}
	if goal == "" {
		return RunResult{}, fmt.Errorf("harness: goal is required")
	}
	input := in
	input.Goal = goal
	input.Messages = cloneMessages(in.Messages)

	loopCfg := r.cfg.Loop
	hooks := cloneHookBus(loopCfg.Hooks)
	hooks.Register(Hook{
		Event: HookStop,
		Func: func(ctx context.Context, hookInput HookInput) (*HookDecision, error) {
			if r.cfg.BackgroundRunning != nil && r.cfg.BackgroundRunning() {
				return &HookDecision{
					Continue: true,
					Prompt:   "Background tasks are still running; wait for them to finish before declaring the goal complete.",
				}, nil
			}
			verdict, err := r.cfg.Evaluator.Evaluate(ctx, goal, cloneMessages(hookInput.Transcript))
			if err != nil {
				return nil, fmt.Errorf("goal evaluator: %w", err)
			}
			if verdict.Done {
				return nil, nil
			}
			reason := strings.TrimSpace(verdict.Reason)
			if reason == "" {
				reason = "goal is not complete yet"
			}
			return &HookDecision{
				Continue: true,
				Prompt:   "Goal not yet complete: " + reason,
			}, nil
		},
	})
	loopCfg.Hooks = hooks
	if r.cfg.MaxStopBlocks > 0 {
		loopCfg.MaxStopContinues = r.cfg.MaxStopBlocks
	}
	loop, err := NewLoop(loopCfg)
	if err != nil {
		return RunResult{}, err
	}
	res, err := loop.Run(ctx, input)
	if err != nil {
		return res, err
	}
	if res.StopReason == "stop_hook_cap" {
		return res, fmt.Errorf("harness: goal stop block cap reached")
	}
	if res.StopReason == "max_turns" {
		return res, fmt.Errorf("harness: goal max turns reached")
	}
	if !res.Done {
		return res, fmt.Errorf("harness: goal run stopped without completion (%s)", res.StopReason)
	}
	return res, nil
}
