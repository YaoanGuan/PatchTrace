package dispatch

import (
	"context"
	"errors"
	"fmt"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/worker"
	"AIxVuln/harness"
	"AIxVuln/misc"
)

// HarnessSettings is the parsed, validated form of the C3 Harness config keys.
type HarnessSettings struct {
	Enabled           bool
	DriverEnabled     bool
	SkillsEnabled     bool
	CompactionEnabled bool
	BackgroundEnabled bool
	WorkflowEnabled   bool
	GoalLoopEnabled   bool
	MaxTurns          int
	MaxStopBlocks     int
	Warnings          []string
}

// HarnessDeps are the injectable seams used by ComposeHarness.
type HarnessDeps struct {
	Model      harness.Model
	PromptDir  string
	Context    func(worker.Task) map[string]string
	Runtime    runtime.SandboxRuntime
	Logf       func(format string, args ...any)
	Fallback   worker.Driver
	Background *harness.BackgroundManager
}

// HarnessComponents is one composed optional harness driver stack.
type HarnessComponents struct {
	Settings HarnessSettings
	Driver   worker.Driver

	background *harness.BackgroundManager
}

// LoadHarnessSettings reads and validates the Harness keys. The master switch
// gates everything: a driver flag set while the master is off is forced off and
// recorded as a warning. Workflow/goal/skills/compaction/background flags stay
// independently off unless explicitly enabled.
func LoadHarnessSettings() HarnessSettings {
	settings := HarnessSettings{
		Enabled:           getV3Bool("harness_enabled", false),
		DriverEnabled:     getV3Bool("harness_driver_enabled", false),
		SkillsEnabled:     getV3Bool("harness_skills_enabled", false),
		CompactionEnabled: getV3Bool("harness_compaction_enabled", false),
		BackgroundEnabled: getV3Bool("harness_background_enabled", false),
		WorkflowEnabled:   getV3Bool("harness_workflow_enabled", false),
		GoalLoopEnabled:   getV3Bool("harness_goal_loop_enabled", false),
		MaxTurns:          getV3Int("harness_max_turns", harness.DefaultMaxTurns),
		MaxStopBlocks:     getV3Int("harness_max_stop_blocks", harness.DefaultMaxStopContinues),
	}
	if settings.MaxTurns <= 0 {
		v3Warn("invalid harness_max_turns; using %d", harness.DefaultMaxTurns)
		settings.MaxTurns = harness.DefaultMaxTurns
	}
	if settings.MaxStopBlocks <= 0 {
		v3Warn("invalid harness_max_stop_blocks; using %d", harness.DefaultMaxStopContinues)
		settings.MaxStopBlocks = harness.DefaultMaxStopContinues
	}
	if !settings.Enabled && settings.DriverEnabled {
		message := "harness_driver_enabled=true ignored because harness_enabled=false"
		settings.DriverEnabled = false
		settings.Warnings = append(settings.Warnings, message)
		misc.Warn("dispatch", message, nil)
	}
	return settings
}

// ComposeHarness builds the optional harness driver stack. It returns (nil,nil)
// unless both the master and driver switches are on, so callers can leave the
// existing native lane untouched by default.
func ComposeHarness(settings HarnessSettings, deps HarnessDeps) (*HarnessComponents, error) {
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	for _, warning := range settings.Warnings {
		logf("%s", warning)
	}
	if !settings.Enabled || !settings.DriverEnabled {
		return nil, nil
	}
	if deps.Model == nil {
		return nil, errors.New("dispatch: harness requires a model when enabled")
	}
	if deps.Runtime == nil {
		return nil, errors.New("dispatch: harness requires a sandbox runtime when enabled")
	}
	driver := NewHarnessDriver(HarnessDriverConfig{
		Name:      defaultHarnessName,
		PromptDir: deps.PromptDir,
		Context:   deps.Context,
		Model:     deps.Model,
		DispatcherFactory: func(task worker.Task) (harness.ToolDispatcher, error) {
			return NewSandboxToolDispatcher(deps.Runtime, task.ProjectID)
		},
		Fallback:          deps.Fallback,
		Background:        deps.Background,
		Logf:              logf,
		maxTurns:          settings.MaxTurns,
		maxStopBlocks:     settings.MaxStopBlocks,
		skillsEnabled:     settings.SkillsEnabled,
		compactionEnabled: settings.CompactionEnabled,
		backgroundEnabled: settings.BackgroundEnabled,
		goalLoopEnabled:   settings.GoalLoopEnabled,
	})
	return &HarnessComponents{Settings: settings, Driver: driver, background: deps.Background}, nil
}

// Apply replaces LaneOptions.Drivers with the harness driver only when both the
// master and driver switches are on. Any other configuration leaves drivers
// untouched.
func (c *HarnessComponents) Apply(opts *LaneOptions) {
	if c == nil || opts == nil || c.Driver == nil {
		return
	}
	if !c.Settings.Enabled || !c.Settings.DriverEnabled {
		return
	}
	opts.Drivers = []worker.Driver{c.Driver}
}

// Close releases any resources owned by the composed harness stack.
func (c *HarnessComponents) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c.background != nil {
		if err := c.background.Close(ctx); err != nil {
			return fmt.Errorf("dispatch: close harness background: %w", err)
		}
	}
	return nil
}
