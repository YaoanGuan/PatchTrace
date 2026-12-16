// Package dispatch implements the Cairn-style scheduler: it reads the
// provenance graph, decides which task a project needs next, selects a healthy
// worker for that task type, and owns all writes back to the graph protocol.
package dispatch

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"AIxVuln/decision"
	"AIxVuln/reflex"
	"AIxVuln/reflexopt"
	"AIxVuln/safety"

	yaml "github.com/goccy/go-yaml"
)

// Config is the validated form of dispatch.yaml.
//
// Required keys (LoadConfig rejects the file when any is absent or
// non-positive):
//
//	server                          — graph protocol base URL
//	runtime.max_workers             — total concurrent task cap
//	runtime.max_running_projects    — active project cap
//	runtime.max_project_workers     — per-project concurrent task cap
//	runtime.interval                — scheduler tick / heartbeat period
//	runtime.healthcheck_timeout     — worker health probe timeout
//	runtime.prompt_group            — prompt directory name
//	tasks.bootstrap.timeout
//	tasks.bootstrap.conclude_timeout
//	tasks.reason.timeout
//	tasks.explore.timeout
//	tasks.explore.conclude_timeout
type Config struct {
	ServerURL string

	MaxWorkers         int
	MaxRunningProjects int
	MaxProjectWorkers  int

	Interval           time.Duration
	HealthcheckTimeout time.Duration

	BootstrapTimeout         time.Duration
	BootstrapConcludeTimeout time.Duration
	ReasonTimeout            time.Duration
	ExploreTimeout           time.Duration
	ExploreConcludeTimeout   time.Duration

	PromptGroup string

	// The decision gate is opt-in and additive. A nil Decider (the default,
	// including decision_mode=off) keeps the planner on its pure rules; nothing
	// below reads the other decision fields unless Decider is set.
	//
	// Decider may defer an explore decision for a low-value or high-risk
	// intent. It never changes bootstrap or reason.
	Decider decision.Decider
	// ClaimStore is optional audit storage for plan decisions. A nil store
	// disables recording; it never affects planning.
	ClaimStore decision.ClaimStore
	// Policy maps a decision Result onto allow/review/deny. The zero value uses
	// the production defaults (allow >= 0.9, review >= 0.8).
	Policy decision.Policy
	// Reflex is the optional short-circuit runner. A nil value (the default)
	// keeps every explore decision on the LLM path; when set, a matching active
	// reflex may satisfy an explore decision without a worker or a model call.
	Reflex *ReflexRunner

	// Guardrail is the optional fail-closed command classifier. A nil value
	// (the default) leaves the explore and reflex execution paths unchanged.
	// When set, the lane wraps the sandbox runtime with the guardrail and gives
	// the reflex runtime a pre-exec guard.
	Guardrail safety.Guardrail
	// Auditor records guardrail decisions. It is only consulted when Guardrail
	// is set; a nil Auditor disables recording without affecting control flow
	// beyond the Checker's own fail-closed rules.
	Auditor safety.Auditor
	// Approver answers ClassApproval commands on the explore path. A nil value
	// means every command needing approval is rejected.
	Approver Approver
	// POCGate is the optional POC safety grade. When set, sandbox commands on
	// the explore and reflex paths are classified before execution and an
	// exploit-capable command is refused under validation mode. Nil leaves both
	// paths unchanged.
	POCGate *safety.POCGate
	// POCMode is the engagement mode passed to POCGate (validation|full). An
	// unrecognized or empty mode fails closed for exploit-capable commands.
	POCMode string
	// ReflexOptimizer is the optional bypass optimizer. When set, every
	// successful reflex run is offered to it with the recorded samples; the
	// optimizer's own sampling gate decides whether a completion is attempted.
	// Nil leaves the reflex path unchanged.
	ReflexOptimizer *reflexopt.Optimizer
	// ReflexOptimizerJudge, when set, rebuilds the optimizer judge against the
	// lane's final reflex runtime inside StartLane, after the guardrail and POC
	// filters have wrapped that runtime. Nil keeps the optimizer's judge as is.
	ReflexOptimizerJudge func(rt *reflex.Runtime) reflexopt.JudgeFunc
	// ReflexGeneration is the optional reflex generation pipeline. When set, a
	// successful explore with enough eligible claims for its signature triggers
	// generation, replays candidates through Runtime, promotes only clean
	// parity, and charges generation tokens to the project ledger. Nil leaves
	// generation off.
	ReflexGeneration *ReflexGeneration

	// Logf receives the scheduler's structured single-line decision and reflex
	// logs. A nil value (the default) falls back to the standard library
	// log.Printf. Logging is observational only: it never changes control flow
	// and never consumes an error.
	Logf func(format string, args ...any)
}

// ReflexGeneration connects the reflex generator (reflex.Generator) to the
// lane: ClaimStore supplies the repeated claims, Runtime executes candidate
// replay, and Store receives a promoted candidate only after a clean replay.
type ReflexGeneration struct {
	Generator  *reflex.Generator
	ClaimStore decision.ClaimStore
	Store      *reflex.Store
	// Runtime is rebound by StartLane to the reflex runtime that already
	// carries the guardrail and POC filters.
	Runtime *reflex.Runtime
}

// logf emits one structured log line through Config.Logf, or through the
// standard library logger when Logf is nil. Callers pass key=value pairs in
// format; the helper deliberately does not inspect or rewrite the message.
func (c Config) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// rawConfig mirrors dispatch.yaml. Pointer fields distinguish "key absent"
// from "key present with the zero value" so LoadConfig can name the missing
// key instead of silently accepting a zero timeout or limit.
type rawConfig struct {
	Server  string     `yaml:"server"`
	Runtime rawRuntime `yaml:"runtime"`
	Tasks   rawTasks   `yaml:"tasks"`
}

type rawRuntime struct {
	MaxWorkers         *int           `yaml:"max_workers"`
	MaxRunningProjects *int           `yaml:"max_running_projects"`
	MaxProjectWorkers  *int           `yaml:"max_project_workers"`
	Interval           *time.Duration `yaml:"interval"`
	HealthcheckTimeout *time.Duration `yaml:"healthcheck_timeout"`
	PromptGroup        string         `yaml:"prompt_group"`
}

type rawTasks struct {
	Bootstrap rawStage `yaml:"bootstrap"`
	Reason    rawStage `yaml:"reason"`
	Explore   rawStage `yaml:"explore"`
}

type rawStage struct {
	Timeout         *time.Duration `yaml:"timeout"`
	ConcludeTimeout *time.Duration `yaml:"conclude_timeout"`
}

// LoadConfig reads and validates the dispatch configuration at path.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("dispatch: read config %s: %w", path, err)
	}
	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return Config{}, fmt.Errorf("dispatch: parse config %s: %w", path, err)
	}
	return buildConfig(raw)
}

func buildConfig(raw rawConfig) (Config, error) {
	serverURL := strings.TrimSpace(raw.Server)
	if serverURL == "" {
		return Config{}, configKeyError("server")
	}
	promptGroup := strings.TrimSpace(raw.Runtime.PromptGroup)
	if promptGroup == "" {
		return Config{}, configKeyError("runtime.prompt_group")
	}

	var cfg Config
	cfg.ServerURL = serverURL
	cfg.PromptGroup = promptGroup

	var err error
	if cfg.MaxWorkers, err = requiredPositiveInt("runtime.max_workers", raw.Runtime.MaxWorkers); err != nil {
		return Config{}, err
	}
	if cfg.MaxRunningProjects, err = requiredPositiveInt("runtime.max_running_projects", raw.Runtime.MaxRunningProjects); err != nil {
		return Config{}, err
	}
	if cfg.MaxProjectWorkers, err = requiredPositiveInt("runtime.max_project_workers", raw.Runtime.MaxProjectWorkers); err != nil {
		return Config{}, err
	}
	if cfg.Interval, err = requiredPositiveDuration("runtime.interval", raw.Runtime.Interval); err != nil {
		return Config{}, err
	}
	if cfg.HealthcheckTimeout, err = requiredPositiveDuration("runtime.healthcheck_timeout", raw.Runtime.HealthcheckTimeout); err != nil {
		return Config{}, err
	}
	if cfg.BootstrapTimeout, err = requiredPositiveDuration("tasks.bootstrap.timeout", raw.Tasks.Bootstrap.Timeout); err != nil {
		return Config{}, err
	}
	if cfg.BootstrapConcludeTimeout, err = requiredPositiveDuration("tasks.bootstrap.conclude_timeout", raw.Tasks.Bootstrap.ConcludeTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ReasonTimeout, err = requiredPositiveDuration("tasks.reason.timeout", raw.Tasks.Reason.Timeout); err != nil {
		return Config{}, err
	}
	if cfg.ExploreTimeout, err = requiredPositiveDuration("tasks.explore.timeout", raw.Tasks.Explore.Timeout); err != nil {
		return Config{}, err
	}
	if cfg.ExploreConcludeTimeout, err = requiredPositiveDuration("tasks.explore.conclude_timeout", raw.Tasks.Explore.ConcludeTimeout); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func configKeyError(key string) error {
	return fmt.Errorf("dispatch: config: %s is required", key)
}

func requiredPositiveInt(key string, v *int) (int, error) {
	if v == nil {
		return 0, configKeyError(key)
	}
	if *v <= 0 {
		return 0, fmt.Errorf("dispatch: config: %s must be positive", key)
	}
	return *v, nil
}

func requiredPositiveDuration(key string, v *time.Duration) (time.Duration, error) {
	if v == nil {
		return 0, configKeyError(key)
	}
	if *v <= 0 {
		return 0, fmt.Errorf("dispatch: config: %s must be positive", key)
	}
	return *v, nil
}
