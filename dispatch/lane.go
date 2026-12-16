package dispatch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/dockerManager"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/misc"
	"AIxVuln/patchintel"
	"AIxVuln/safety"
)

// LaneOptions configures the production graph lane.
//
// The lane is an opt-in alternative to the existing hub-and-spoke closed loop:
// graph.Store -> graphserver.Client -> worker.Driver -> SandboxRuntime ->
// Executor. Callers run the returned Dispatcher themselves.
type LaneOptions struct {
	Config Config

	// GraphDBPath is the SQLite graph database. Empty defaults to
	// <misc.DATA_DIR>/graph.db. It is ignored when Store is supplied.
	GraphDBPath string

	// Store lets an embedder reuse an already-open graph store (e.g. the eval
	// harness). Ownership stays with the caller; Dispatcher.Close will not
	// close it.
	Store *graph.Store

	// RuleBasePath is the SQLite PatchOracle rule base that explore verdicts
	// feed through CE4. Empty defaults to <misc.DATA_DIR>/patchintel/rules.db,
	// the same file patchintel.DefaultRuleBase uses, so feedback is visible to
	// bootstrap's rule search. Ignored when RuleBase is supplied.
	RuleBasePath string

	// RuleBase lets an embedder reuse an already-open rule base (e.g. the eval
	// harness). Ownership stays with the caller; Dispatcher.Close will not
	// close it.
	RuleBase *patchintel.RuleBase

	// TokenDBPath is the SQLite file that receives per-project LLM token
	// usage. Empty defaults to <misc.DATA_DIR>/tokens.db. The store is
	// observational: when it cannot be opened the lane logs and keeps
	// scheduling, and the in-memory llm tracker still accumulates totals.
	TokenDBPath string

	// Drivers overrides the native driver. When empty, Complete is required
	// and the lane builds worker.NewNative.
	Drivers []worker.Driver

	// Runtime overrides the Docker-backed sandbox runtime. Tests inject a fake
	// so explore verification never touches a Docker daemon.
	Runtime runtime.SandboxRuntime

	// Native driver settings; ignored when Drivers is non-empty.
	WorkerName string
	Section    string
	PromptDir  string
	Complete   func(ctx context.Context, prompt string) (string, error)

	// GraphOnly opens the graph store and rule base but builds no drivers and
	// no executor, so the caller can mount the read-only graph API when no LLM
	// is configured. The caller must not call Run; Wait and Close remain safe.
	GraphOnly bool

	// Reflex is the optional executor short-circuit runner. StartLane fills in
	// SandboxID from the lane's container resolver and the graph-writing apply
	// binder when they are unset. A nil value keeps the lane LLM-only.
	Reflex *ReflexRunner
}

// defaultRuleBasePath mirrors patchintel.DefaultRuleBase. Keeping the lane on
// the same file is what lets CE4 feedback influence later bootstrap prompts.
func defaultRuleBasePath() string {
	return filepath.Join(misc.GetDataDir(), "patchintel", "rules.db")
}

// StartLane wires the production graph lane: graph store, in-process graph
// protocol client, worker driver, Docker-backed sandbox runtime and bounded
// executor. It does not start the scheduler loop; the caller runs
// Dispatcher.Run with the desired context.
//
// Explore verdicts are fed back into the rule base (CE4) through the executor's
// OnVerdict hook, so an accepted verdict grows the rule base and writes a
// rule_hit fact. The hook derives the confirmation from the support/refute edge
// AddVerdict wrote.
//
// A cancelled context is reported before any store is opened. StartLane never
// touches the Docker daemon or the LLM; those happen only when tasks execute.
func StartLane(ctx context.Context, opts LaneOptions) (*Dispatcher, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("dispatch: start lane: %w", err)
	}

	store := opts.Store
	ownsStore := false
	if store == nil {
		path := strings.TrimSpace(opts.GraphDBPath)
		if path == "" {
			path = filepath.Join(misc.GetDataDir(), "graph.db")
		}
		opened, err := graph.Open(path)
		if err != nil {
			return nil, fmt.Errorf("dispatch: open graph store: %w", err)
		}
		store = opened
		ownsStore = true
	}
	cleanupStore := func() {
		if ownsStore {
			_ = store.Close()
		}
	}

	ruleBase := opts.RuleBase
	ownsRuleBase := false
	if ruleBase == nil {
		path := strings.TrimSpace(opts.RuleBasePath)
		if path == "" {
			path = defaultRuleBasePath()
		}
		opened, err := patchintel.OpenRuleBase(path)
		if err != nil {
			cleanupStore()
			return nil, fmt.Errorf("dispatch: open rule base: %w", err)
		}
		ruleBase = opened
		ownsRuleBase = true
	}
	cleanupStores := func() {
		if ownsRuleBase {
			_ = ruleBase.Close()
		}
		cleanupStore()
	}

	if err := ctx.Err(); err != nil {
		cleanupStores()
		return nil, fmt.Errorf("dispatch: start lane: %w", err)
	}

	client := graphserver.NewLocalClient(store)

	if opts.GraphOnly {
		// API-only mode: no drivers, no executor, nothing scheduled. The store
		// and rule base are still owned and released by Close.
		d := New(opts.Config, client, nil)
		d.store = store
		d.ownsStore = ownsStore
		d.ruleBase = ruleBase
		d.ownsRuleBase = ownsRuleBase
		return d, nil
	}

	drivers := append([]worker.Driver(nil), opts.Drivers...)
	if len(drivers) == 0 {
		if opts.Complete == nil {
			cleanupStores()
			return nil, errors.New("dispatch: start lane requires a completion function or pre-built drivers")
		}
		drivers = append(drivers, worker.NewNative(worker.NativeConfig{
			Name:      opts.WorkerName,
			Section:   opts.Section,
			PromptDir: opts.PromptDir,
			Context:   NativeContext(client),
			Complete:  opts.Complete,
		}))
	}

	rt := opts.Runtime
	if rt == nil {
		rt = runtime.NewDockerSandboxRuntime(dockerManager.NewDockerManager().ExecCapture, NewTaskManagerResolver())
	}
	cfg := opts.Config
	// A configured guardrail wraps the explore runtime. Nil keeps the runtime
	// exactly as supplied, so the default lane behaviour is unchanged.
	var checker *safety.Checker
	if cfg.Guardrail != nil {
		checker = &safety.Checker{Guardrail: cfg.Guardrail, Auditor: cfg.Auditor}
		rt = &guardedRuntime{inner: rt, checker: checker, approve: cfg.Approver}
	}
	if opts.Reflex != nil {
		runner := *opts.Reflex
		if runner.SandboxID == nil {
			runner.SandboxID = NewTaskManagerResolver()
		}
		if runner.ApplyBinder == nil && runner.Apply == nil {
			runner.ApplyBinder = NewReflexApply(client)
		}
		if runner.RuleSource == nil {
			// The lane already owns the rule base used by bootstrap and CE4;
			// reuse it so a fingerprint miss falls back to the same search.
			runner.RuleSource = ruleBase
		}
		cfg.Reflex = &runner
	}
	// Copy the runner and its runtime before adding the pre-exec guard so
	// concurrent users of a caller-supplied runner never see the mutation.
	// This also covers Config.Reflex supplied directly instead of via
	// LaneOptions.Reflex.
	if checker != nil && cfg.Reflex != nil && cfg.Reflex.Runtime != nil {
		runner := *cfg.Reflex
		guarded := *runner.Runtime
		guarded.Guard = checker.Guard
		runner.Runtime = &guarded
		cfg.Reflex = &runner
	}
	// Apply the POC grade to both sandbox execution paths after the guardrail
	// wrapper so a command refused by either layer never reaches the sandbox.
	if cfg.POCGate != nil {
		pocGate := cfg.POCGate
		pocMode := cfg.POCMode
		rt = &pocGuardedRuntime{inner: rt, gate: pocGate, mode: pocMode}
		if cfg.Reflex != nil && cfg.Reflex.Runtime != nil {
			runner := *cfg.Reflex
			runtimeCopy := *runner.Runtime
			innerExec := runtimeCopy.Exec
			if innerExec != nil {
				runtimeCopy.Exec = func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
					if _, err := pocGate.Admit(ctx, command, command, pocMode, false); err != nil {
						return "", "", -1, err
					}
					return innerExec(ctx, projectID, command, workdir, timeout)
				}
			}
			runner.Runtime = &runtimeCopy
			cfg.Reflex = &runner
		}
	}
	// Rebind the bypass optimizer's judge to the reflex runtime that now carries
	// the guardrail and POC filters. Replay through the earlier composition-time
	// runtime would execute candidate commands around both safety layers.
	if cfg.ReflexOptimizer != nil && cfg.ReflexOptimizerJudge != nil && cfg.Reflex != nil && cfg.Reflex.Runtime != nil {
		judge := cfg.ReflexOptimizerJudge(cfg.Reflex.Runtime)
		if judge == nil {
			cfg.ReflexOptimizer = nil
		} else {
			optimizer := *cfg.ReflexOptimizer
			optimizer.Judge = judge
			cfg.ReflexOptimizer = &optimizer
		}
	}
	if cfg.ReflexGeneration != nil && cfg.Reflex != nil && cfg.Reflex.Runtime != nil {
		generation := *cfg.ReflexGeneration
		generation.Runtime = cfg.Reflex.Runtime
		cfg.ReflexGeneration = &generation
	}
	d := New(cfg, client, drivers)
	executor := NewExecutor(cfg, client, d.registry, rt)
	usagePath := strings.TrimSpace(opts.TokenDBPath)
	if usagePath == "" {
		usagePath = filepath.Join(misc.GetDataDir(), "tokens.db")
	}
	if usageStore, err := OpenUsageStore(usagePath); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("token usage store unavailable (%s): %v", usagePath, err), nil)
	} else {
		executor.SetUsageStore(usageStore)
		d.usage = usageStore
	}
	executor.SetExploreOptions(tasks.ExploreOptions{
		OnVerdict: func(ctx context.Context, projectID, verdictFactID string) error {
			return applyVerdictOutcome(ctx, store, ruleBase, projectID, verdictFactID)
		},
	})
	// Bootstrap must search and record hits in the same rule base CE4 writes
	// into, otherwise injected rules and grown rules live in different SQLite
	// files (R11).
	executor.SetBootstrapOptions(tasks.BootstrapOptions{
		SearchRules: func(query string) []patchintel.Rule {
			rules, err := ruleBase.Search(query, tasks.BootstrapRuleTopK)
			if err != nil {
				misc.Warn("dispatch", fmt.Sprintf("lane: search rule base: %v", err), nil)
				return nil
			}
			return rules
		},
		RecordHits: ruleBase.RecordHits,
	})
	d.SetExecutor(executor)
	d.store = store
	d.ownsStore = ownsStore
	d.ruleBase = ruleBase
	d.ownsRuleBase = ownsRuleBase
	return d, nil
}

// applyVerdictOutcome turns one written verdict fact into CE4 rule feedback.
// AddVerdict links the verdict to its target with a support or refute edge, so
// the edge kind is the authoritative confirmation signal.
func applyVerdictOutcome(ctx context.Context, store *graph.Store, rb *patchintel.RuleBase, projectID, verdictID string) error {
	confirmed, err := verdictConfirmed(ctx, store, projectID, verdictID)
	if err != nil {
		return err
	}
	return tasks.ApplyOutcome(ctx, rb, store, projectID, verdictID, confirmed, "")
}

// verdictConfirmed reads the verdict's support/refute edge. A verdict fact
// without either edge is invalid: CE4 must not guess.
func verdictConfirmed(ctx context.Context, store *graph.Store, projectID, verdictID string) (bool, error) {
	edges, err := store.Edges(ctx, projectID)
	if err != nil {
		return false, fmt.Errorf("dispatch: read verdict edges: %w", err)
	}
	for _, e := range edges {
		if e.From != verdictID {
			continue
		}
		switch e.Kind {
		case "support":
			return true, nil
		case "refute":
			return false, nil
		}
	}
	return false, fmt.Errorf("%w: verdict %s has no support/refute edge", graph.ErrInvalid, verdictID)
}
