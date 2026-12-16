package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/misc"
)

// executorDeps holds the task runners and the success hook. It is a struct (not
// package variables) so tests can drive every decision with fakes.
type executorDeps struct {
	bootstrap func(context.Context, graphserver.Client, worker.Driver, graph.Project) error
	// bootstrapWithOptions, when set, is preferred so the lane's rule base
	// reaches bootstrap's rule search and hit accounting.
	bootstrapWithOptions func(context.Context, graphserver.Client, worker.Driver, graph.Project, tasks.BootstrapOptions) error
	reason               func(context.Context, graphserver.Client, worker.Driver, graph.Project) error
	// explore is the plain runner signature; exploreWithOptions, when set, is
	// preferred so the configured conclude budget reaches RunExploreWithOptions.
	explore            func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string) error
	exploreWithOptions func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error
	// onReasonSuccess runs after a reason task returns without error. The
	// dispatcher records the new situation baseline through it, so a skipped or
	// failed reason never advances the trigger.
	onReasonSuccess func(graph.Project, graphStats)
	// onReasonFailure runs when a reason task is dropped, errors, or finds the
	// reason lease held. The dispatcher clears its intent_deferred cache through
	// it so an unstarted hand-off is retried on a later tick.
	onReasonFailure func(graph.Project, graphStats)
}

func defaultExecutorDeps() executorDeps {
	return executorDeps{
		bootstrap:            tasks.RunBootstrap,
		bootstrapWithOptions: tasks.RunBootstrapWithOptions,
		reason:               tasks.RunReason,
		explore:              tasks.RunExplore,
		exploreWithOptions:   tasks.RunExploreWithOptions,
	}
}

// Executor is the bounded execution layer for Dispatcher decisions. It owns
// in-flight counts and runs each decision in its own goroutine, with per-type
// deadlines and the dispatcher's concurrency caps checked atomically in Start.
type Executor struct {
	cfg      Config
	client   graphserver.Client
	registry *worker.Registry
	rt       runtime.SandboxRuntime
	deps     executorDeps
	// exploreOpts carries dispatcher-wide explore options (notably the CE4
	// verdict hook). The per-invocation conclude timeout is still applied from
	// cfg.
	exploreOpts tasks.ExploreOptions
	// bootstrapOpts carries the lane's rule-base closures into bootstrap.
	bootstrapOpts tasks.BootstrapOptions
	// reflex is the optional short-circuit runner. A nil value keeps run on the
	// original LLM-only path.
	reflex *ReflexRunner
	// usage persists per-project LLM token totals. A nil value keeps the
	// in-memory llm tracker only; it never changes scheduling.
	usage *UsageStore

	mu          sync.Mutex
	inFlight    int
	projectRuns map[string]int
	workerRuns  map[string]int
	// reflexRuns reserves an in-flight reflex for projectID+"\x00"+intentID so
	// duplicate explore decisions cannot run the same program twice. The server
	// protocol is single-dispatcher, so an in-process reservation is sufficient.
	reflexRuns map[string]struct{}
	// generateAttempts records, per signature, the eligible claim count at the
	// last generation attempt so a repeated explore success at the same count
	// does not pay for another round of completions.
	generateAttempts map[string]int
	wg               sync.WaitGroup
}

// NewExecutor builds the production executor: every decision runs through the
// tasks.Run* entry points.
func NewExecutor(cfg Config, client graphserver.Client, registry *worker.Registry, rt runtime.SandboxRuntime) *Executor {
	return newExecutor(cfg, client, registry, rt, executorDeps{})
}

// newExecutor is the injectable form used by tests. Missing runner fields fall
// back to the tasks.Run* functions; an explicitly injected explore runner wins
// over the default options-aware one.
func newExecutor(cfg Config, client graphserver.Client, registry *worker.Registry, rt runtime.SandboxRuntime, deps executorDeps) *Executor {
	defaults := defaultExecutorDeps()
	if deps.bootstrap == nil && deps.bootstrapWithOptions == nil {
		deps.bootstrap = defaults.bootstrap
		deps.bootstrapWithOptions = defaults.bootstrapWithOptions
	}
	if deps.reason == nil {
		deps.reason = defaults.reason
	}
	if deps.explore == nil && deps.exploreWithOptions == nil {
		deps.explore = defaults.explore
		deps.exploreWithOptions = defaults.exploreWithOptions
	}
	return &Executor{
		cfg:              cfg,
		client:           client,
		registry:         registry,
		rt:               rt,
		deps:             deps,
		reflex:           cfg.Reflex,
		projectRuns:      make(map[string]int),
		workerRuns:       make(map[string]int),
		reflexRuns:       make(map[string]struct{}),
		generateAttempts: make(map[string]int),
	}
}

// Start atomically checks the concurrency caps and, when they allow it, runs
// dec in a new goroutine. It returns false when a cap forbids starting; the
// next scheduler tick re-plans the decision.
func (e *Executor) Start(ctx context.Context, dec Decision, p graph.Project) bool {
	if e == nil {
		return false
	}
	projectID := decisionProjectID(dec, p)

	e.mu.Lock()
	if e.cfg.MaxWorkers > 0 && e.inFlight >= e.cfg.MaxWorkers {
		e.mu.Unlock()
		return false
	}
	if e.cfg.MaxProjectWorkers > 0 && e.projectRuns[projectID] >= e.cfg.MaxProjectWorkers {
		e.mu.Unlock()
		return false
	}
	if e.cfg.MaxRunningProjects > 0 && e.projectRuns[projectID] == 0 && len(e.projectRuns) >= e.cfg.MaxRunningProjects {
		e.mu.Unlock()
		return false
	}
	e.inFlight++
	e.projectRuns[projectID]++
	e.workerRuns[dec.WorkerName]++
	e.wg.Add(1)
	e.mu.Unlock()

	go e.run(ctx, dec, p)
	return true
}

// Running reports the in-flight task count for a project.
func (e *Executor) Running(projectID string) int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.projectRuns[projectID]
}

// RunningByWorker reports the in-flight task count for a worker name.
func (e *Executor) RunningByWorker(name string) int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.workerRuns[name]
}

// InFlight reports the total in-flight task count.
func (e *Executor) InFlight() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inFlight
}

// Wait blocks until every goroutine started so far has returned. It is meant
// for tests and clean shutdown; call it only after Run stopped starting work.
func (e *Executor) Wait() {
	if e == nil {
		return
	}
	e.wg.Wait()
}

// SetExploreOptions sets the options shared by every explore invocation. The
// configured conclude timeout is still applied per invocation, so a zero value
// here keeps the scheduler configuration authoritative.
func (e *Executor) SetExploreOptions(opts tasks.ExploreOptions) {
	if e == nil {
		return
	}
	e.exploreOpts = opts
}

// SetBootstrapOptions sets the bootstrap rule-base hooks. The lane calls this
// once during StartLane, before the dispatcher starts scheduling.
func (e *Executor) SetBootstrapOptions(opts tasks.BootstrapOptions) {
	if e == nil {
		return
	}
	e.bootstrapOpts = opts
}

// SetUsageStore installs the token usage store. A nil store leaves metering
// in memory only. The store is observational: recording failures are logged
// and never abort a task.
func (e *Executor) SetUsageStore(store *UsageStore) {
	if e == nil {
		return
	}
	e.usage = store
}

func (e *Executor) run(ctx context.Context, dec Decision, p graph.Project) {
	// Defers run LIFO: release the counts before Done so Wait returning means
	// the executor is fully quiescent.
	defer e.wg.Done()
	defer e.release(dec, p)

	// Reflex short-circuit: only explore decisions, only when configured. It
	// runs before the worker lookup so a hit needs no worker and no LLM call.
	// A miss or a recoverable failure falls through to the normal path.
	if e.reflex != nil && dec.TaskType == worker.TaskExplore {
		if e.tryReflex(ctx, dec, p) {
			return
		}
	}

	if e.registry == nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: no worker registry; dropping %s task for project %s", dec.TaskType, decisionProjectID(dec, p)), nil)
		e.reportReasonFailure(dec, p)
		return
	}
	driver, ok := e.registry.Find(dec.WorkerName)
	if !ok {
		misc.Warn("dispatch", fmt.Sprintf("executor: worker %q is no longer registered; dropping %s task for project %s",
			dec.WorkerName, dec.TaskType, decisionProjectID(dec, p)), nil)
		e.reportReasonFailure(dec, p)
		return
	}
	if e.registry.IsUnhealthy(dec.WorkerName) {
		misc.Warn("dispatch", fmt.Sprintf("executor: worker %q is unhealthy; dropping %s task for project %s",
			dec.WorkerName, dec.TaskType, decisionProjectID(dec, p)), nil)
		e.reportReasonFailure(dec, p)
		return
	}

	runCtx := ctx
	if timeout := e.timeoutFor(dec.TaskType); timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// Every driver call carries the project id and is metered against the
	// project's cumulative LLM usage. The wrapper is observational; a nil
	// usage store only loses persistence.
	if metered := newMeteredDriver(driver, e.usage, decisionProjectID(dec, p)); metered != nil {
		driver = metered
	}

	err := e.invoke(runCtx, dec, p, driver)
	if err != nil {
		if errors.Is(err, tasks.ErrReasonLeaseHeld) {
			// Another worker owns the reason lease. This is not a failure and
			// must not advance the baseline or enter the worker cooldown, but it
			// did not hand the deferred state to Reason either.
			e.reportReasonFailure(dec, p)
			return
		}
		// A failed task (including one killed by its per-type timeout) makes the
		// worker unavailable until the cooldown expires, so the next tick picks
		// another worker or retries later (R6).
		e.registry.MarkUnhealthy(dec.WorkerName)
		misc.Warn("dispatch", fmt.Sprintf("executor: %s task for project %s failed: %v",
			dec.TaskType, decisionProjectID(dec, p), err), nil)
		e.reportReasonFailure(dec, p)
		return
	}
	e.registry.MarkHealthy(dec.WorkerName)
	if dec.TaskType == worker.TaskReason && e.deps.onReasonSuccess != nil {
		e.deps.onReasonSuccess(p, dec.stats)
	}
	if dec.TaskType == worker.TaskExplore {
		e.generateReflex(ctx, dec, p)
	}
}

// reportReasonFailure notifies the dispatcher that a reason task did not run to
// success, so its intent_deferred cache is cleared and the state is retried.
func (e *Executor) reportReasonFailure(dec Decision, p graph.Project) {
	if dec.TaskType == worker.TaskReason && e.deps.onReasonFailure != nil {
		e.deps.onReasonFailure(p, dec.stats)
	}
}

func (e *Executor) invoke(ctx context.Context, dec Decision, p graph.Project, driver worker.Driver) error {
	switch dec.TaskType {
	case worker.TaskBootstrap:
		if e.deps.bootstrapWithOptions != nil {
			return e.deps.bootstrapWithOptions(ctx, e.client, driver, p, e.bootstrapOpts)
		}
		return e.deps.bootstrap(ctx, e.client, driver, p)
	case worker.TaskReason:
		return e.deps.reason(ctx, e.client, driver, p)
	case worker.TaskExplore:
		opts := e.exploreOpts
		opts.ConcludeTimeout = e.cfg.ExploreConcludeTimeout
		if e.deps.exploreWithOptions != nil {
			return e.deps.exploreWithOptions(ctx, e.client, driver, e.rt, p, dec.IntentID, opts)
		}
		return e.deps.explore(ctx, e.client, driver, e.rt, p, dec.IntentID)
	default:
		return fmt.Errorf("executor: unknown task type %q", dec.TaskType)
	}
}

func (e *Executor) timeoutFor(tt worker.TaskType) time.Duration {
	switch tt {
	case worker.TaskBootstrap:
		return e.cfg.BootstrapTimeout
	case worker.TaskReason:
		return e.cfg.ReasonTimeout
	case worker.TaskExplore:
		return e.cfg.ExploreTimeout
	default:
		return 0
	}
}

// reserveReflex claims the in-flight slot for one reflex attempt. The second
// return is false when another goroutine of this executor already owns the
// intent. The returned release must run on every path (callers defer it).
func (e *Executor) reserveReflex(projectID, intentID string) (func(), bool) {
	key := projectID + "\x00" + intentID
	e.mu.Lock()
	if _, held := e.reflexRuns[key]; held {
		e.mu.Unlock()
		return nil, false
	}
	e.reflexRuns[key] = struct{}{}
	e.mu.Unlock()

	return func() {
		e.mu.Lock()
		delete(e.reflexRuns, key)
		e.mu.Unlock()
	}, true
}

func (e *Executor) release(dec Decision, p graph.Project) {
	projectID := decisionProjectID(dec, p)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inFlight > 0 {
		e.inFlight--
	}
	if e.projectRuns[projectID] <= 1 {
		delete(e.projectRuns, projectID)
	} else {
		e.projectRuns[projectID]--
	}
	if e.workerRuns[dec.WorkerName] <= 1 {
		delete(e.workerRuns, dec.WorkerName)
	} else {
		e.workerRuns[dec.WorkerName]--
	}
}

func decisionProjectID(dec Decision, p graph.Project) string {
	if dec.ProjectID != "" {
		return dec.ProjectID
	}
	return p.ID
}
