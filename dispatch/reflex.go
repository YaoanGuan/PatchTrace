package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/fingerprint"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/misc"
	"AIxVuln/reflex"
	"AIxVuln/safety"
)

const (
	// reflexQuarantineThreshold is the number of consecutive failures after
	// which a reflex is retired from matching (V3-R5).
	reflexQuarantineThreshold = 3
	// reflexIntentLease mirrors tasks.exploreIntentLease (5 minutes), which is
	// duplicated here rather than imported so dispatch/reflex.go stays free of
	// an upward dependency on the task implementations. A reflex must hold the
	// graph claim for as long as an explore worker would.
	reflexIntentLease = 5 * time.Minute
	// reflexReleaseTimeout bounds the detached release so a cancelled executor
	// context cannot leave an intent claimed for the full lease.
	reflexReleaseTimeout = 10 * time.Second
	// reflexSummaryRunes bounds the human text copied into a judgement claim.
	reflexSummaryRunes = 160
)

// ReflexRunner is the executor-side reflex wiring. A nil Config.Reflex disables
// the whole path and leaves Executor.run byte-for-byte identical to the LLM
// only behaviour.
type ReflexRunner struct {
	Runtime  *reflex.Runtime
	Matcher  reflex.Matcher
	Apply    reflex.ApplyFunc
	Complete reflex.CompletionFunc
	// SandboxID resolves the project's sandbox container id. It is required for
	// any reflex that calls execute().
	SandboxID func(ctx context.Context, projectID string) (string, error)
	// Workdir is the base directory passed to readFile and execute; empty
	// defaults to "/".
	Workdir string

	// ApplyBinder, when set, binds a fresh ApplyFunc to the matched reflex and
	// intent at call time. It exists because Apply needs both ids, which are
	// only known after matching; Apply is used directly when this is nil.
	ApplyBinder ReflexApplyBinder

	// LookupBuiltin resolves a seeded builtin by name; nil disables builtins.
	// The composition root binds it to reflex.Store.Get("builtin:"+name).
	LookupBuiltin func(ctx context.Context, name string) (*reflex.Reflex, error)
	// SelectBuiltin chooses a builtin for this intent and derived args. It is
	// tried before the learned-reflex matcher so a seeded builtin is reachable
	// even when no learned reflex matches. nil disables builtin selection.
	SelectBuiltin func(intent openIntent, args map[string]any) (name string, ok bool)
	// Router is the optional fingerprint router. It is set by the composition
	// root when fingerprint_router is enabled so reflex-produced evidence can be
	// routed by the same table as the LLM path.
	Router *fingerprint.KeywordRouter
	// RuleSource is the existing rule-base search used when Router misses. A nil
	// source records the fallback as unavailable rather than fabricating a hit.
	RuleSource fingerprint.RuleSource
	// RouteRecorder persists the final routing basis. When nil and the matcher
	// owns a reflex store, the basis is written to that store's fingerprints
	// table instead.
	RouteRecorder fingerprint.RouteRecorder
}

// ReflexApplyBinder binds the held reflex worker and intent ids an ApplyFunc
// needs. The executor passes the worker name that owns the graph claim, so a
// built-in Apply concludes under that claim instead of claiming again.
type ReflexApplyBinder func(worker, reflexID, intentID string) reflex.ApplyFunc

func (r *ReflexRunner) statsStore() *reflex.Store {
	if r == nil {
		return nil
	}
	if provider, ok := r.Matcher.(interface{ Store() *reflex.Store }); ok {
		return provider.Store()
	}
	return nil
}

func (r *ReflexRunner) boundApply(worker, reflexID, intentID string) reflex.ApplyFunc {
	if r == nil {
		return nil
	}
	if r.ApplyBinder != nil {
		return r.ApplyBinder(worker, reflexID, intentID)
	}
	return r.Apply
}

// tryReflex attempts the short-circuit. It reports true when the executor must
// stop (success or a partially applied write) and false when control should
// fall through to the normal explore worker.
func (e *Executor) tryReflex(ctx context.Context, dec Decision, p graph.Project) bool {
	runner := e.reflex
	if runner == nil || dec.TaskType != worker.TaskExplore {
		return false
	}
	projectID := decisionProjectID(dec, p)

	// Reserve the intent before matching or running anything. Two explore
	// decisions can race for the same open intent within one executor tick
	// window; the loser must back off entirely rather than duplicate the sandbox
	// work and the graph write. The server protocol is single-dispatcher, so an
	// in-process reservation is the correct local scope.
	release, reserved := e.reserveReflex(projectID, dec.IntentID)
	if !reserved {
		return true
	}
	defer release()

	intent, ok := findOpenIntent(dec.stats.OpenIntentsList, dec.IntentID)
	if !ok {
		return false
	}
	signature := reflexSignature(dec.stats, intent)
	if runner.Runtime == nil || runner.SandboxID == nil {
		misc.Warn("dispatch", "executor: reflex runner is incomplete; falling back to explore", nil)
		return false
	}

	args := reflexArgs(intent)

	// A seeded builtin is tried first. Selection is deterministic and never
	// fabricates: it only names a builtin on an explicit directive or an
	// unambiguous keyword + single-URL intent.
	var matched *reflex.Reflex
	if runner.SelectBuiltin != nil {
		if name, ok := runner.SelectBuiltin(intent, args); ok {
			switch {
			case runner.LookupBuiltin == nil:
				misc.Warn("dispatch", fmt.Sprintf("executor: builtin %q selected but no lookup is wired", name), nil)
			default:
				builtinReflex, lookupErr := runner.LookupBuiltin(ctx, name)
				if lookupErr != nil {
					// A lookup error is a miss, not a reflex failure; fall through
					// to the learned matcher.
					misc.Warn("dispatch", fmt.Sprintf("executor: builtin %q lookup for project %s: %v", name, projectID, lookupErr), nil)
				} else if builtinReflex != nil {
					matched = builtinReflex
					e.cfg.logf("dispatch: reflex outcome=builtin_select name=%s signature=%s intent_id=%s project_id=%s",
						name, matched.Signature, dec.IntentID, projectID)
				}
			}
		}
	}

	if matched == nil {
		if runner.Matcher == nil {
			misc.Warn("dispatch", "executor: reflex runner is incomplete; falling back to explore", nil)
			return false
		}
		var err error
		matched, err = runner.Matcher.Match(ctx, projectID, signature)
		if err != nil {
			// A matcher failure is a miss: never a failure of the project.
			misc.Warn("dispatch", fmt.Sprintf("executor: reflex match for project %s: %v", projectID, err), nil)
			return false
		}
		if matched == nil {
			return false
		}
	}
	workerName := reflexWorkerName(matched.ID)
	apply := runner.boundApply(workerName, matched.ID, dec.IntentID)
	if apply == nil {
		misc.Warn("dispatch", "executor: reflex runner has no apply function; falling back to explore", nil)
		return false
	}

	// Claim the intent in the graph before any sandbox work. The local
	// reservation only guards this executor; the graph claim stops an explore
	// decision on the next dispatcher tick from probing the same open intent
	// while Runtime.Run is still in flight. A conflict means another worker
	// (or a reflex in another process) owns it, so this attempt backs off.
	if _, err := e.client.ClaimIntent(ctx, projectID, dec.IntentID, workerName, reflexIntentLease); err != nil {
		if errors.Is(err, graph.ErrConflict) {
			return true
		}
		misc.Warn("dispatch", fmt.Sprintf("executor: claim reflex intent %s: %v", dec.IntentID, err), nil)
		return false
	}

	sandboxID, err := runner.SandboxID(ctx, projectID)
	if err != nil {
		// A missing sandbox is an environment problem, not a reflex failure:
		// release the claim and fall back without poisoning the failure counter.
		e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
		misc.Warn("dispatch", fmt.Sprintf("executor: resolve reflex sandbox for project %s: %v", projectID, err), nil)
		return false
	}
	workdir := strings.TrimSpace(runner.Workdir)
	if workdir == "" {
		workdir = "/"
	}

	// Copy the runtime so injecting this run's binding judge cannot race a
	// concurrent reflex invocation sharing the runner.
	rt := *runner.Runtime
	rt.Bind = e.bindingJudge(projectID, intent, signature)
	// The runtime converts a guard rejection into a JavaScript TypeError, which
	// erases the error chain. Capture the original error so an approval-gated
	// command can be distinguished from a genuine reflex failure.
	var guardErr error
	if rt.Guard != nil {
		guard := rt.Guard
		rt.Guard = func(ctx context.Context, projectID, command string) error {
			err := guard(ctx, projectID, command)
			if err != nil {
				guardErr = err
			}
			return err
		}
	}
	out, runErr := rt.Run(ctx, matched.Source, reflex.Input{
		ProjectID: projectID,
		SandboxID: sandboxID,
		Workdir:   workdir,
		Timeout:   e.cfg.ExploreTimeout,
		Args:      args,
	})
	// Defer wins over a simultaneous error: the binding judge's error path
	// interrupts the VM but still marks the run as deferred, which is not a
	// reflex failure.
	if out.Defer {
		// A deferred binding is not a failure: record the run, release the claim
		// so the LLM runner can take it, and hand the state back.
		e.recordReflexRun(ctx, runner, matched, dec, p, reflex.Run{Error: "defer"})
		e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
		return false
	}
	if runErr != nil {
		if errors.Is(guardErr, safety.ErrNeedsApproval) {
			// A command that needs human approval is not a reflex failure: record
			// it distinctly, release the claim, and let the LLM path handle it
			// (which routes the action through the normal approval flow).
			e.recordReflexRun(ctx, runner, matched, dec, p, reflex.Run{Error: "approval"})
			e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
			return false
		}
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{Error: runErr.Error()})
		e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
		return false
	}

	if runner.Router != nil {
		e.routeReflexEvidence(ctx, runner, matched, dec, projectID, out)
	}

	complete := runner.Complete
	completionClaimID := ""
	if complete == nil {
		completionClaimID = reflexDecisionClaimID(projectID, intent.ID, "completion")
		complete = e.completionJudge(projectID, intent, signature)
	}
	done, completeErr := complete(ctx, out)
	if completeErr != nil || !done {
		message := "completion rejected"
		if completeErr != nil {
			message += ": " + completeErr.Error()
		}
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{Error: message, ClaimID: completionClaimID})
		e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
		return false
	}

	if applyErr := apply(ctx, p, out); applyErr != nil {
		// Nothing was written: release the claim before returning so a later
		// tick can retry even though this tick does not fall back.
		e.releaseReflexIntent(ctx, projectID, dec.IntentID, workerName)
		if errors.Is(applyErr, reflex.ErrAlreadyClaimed) {
			// Another worker owns the intent. This executor lost the race; it
			// must not count a hit, quarantine the reflex, or fall back (the
			// explore runner would only conflict on the same claim too).
			e.recordReflexRun(ctx, runner, matched, dec, p, reflex.Run{Error: "claim conflict", ClaimID: completionClaimID})
			return true
		}
		parity := ""
		if errors.Is(applyErr, reflex.ErrParityMismatch) {
			parity = "mismatch"
		}
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{
			Error:   applyErr.Error(),
			Parity:  parity,
			ClaimID: completionClaimID,
		})
		if parity != "" {
			e.quarantineReflex(ctx, runner, matched, dec, p, "parity")
		}
		// Never fall back after an apply attempt: a partially written fact must
		// not be duplicated by the LLM path.
		return true
	}

	// A reflex hit skips the LLM explore cycle entirely. Record an estimate of
	// the prompt that cycle would have cost so the saving is observable.
	out.TokensUsed = estimateAvoidedTokens(intent)

	if store := runner.statsStore(); store != nil {
		if err := store.MarkHit(ctx, matched.ID); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: mark reflex %s hit: %v", matched.ID, err), nil)
		}
		if err := store.RecordRun(ctx, reflex.Run{
			ReflexID:     matched.ID,
			ProjectID:    projectID,
			IntentID:     dec.IntentID,
			ClaimID:      completionClaimID,
			Success:      true,
			TokensSaved:  out.TokensUsed,
			EvidenceHash: out.Evidence.OutputHash,
		}); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: record reflex %s run: %v", matched.ID, err), nil)
		} else {
			e.optimizeReflex(ctx, store, matched, dec, projectID)
		}
	}
	e.cfg.logf("dispatch: reflex outcome=hit reflex_id=%s version=%d signature=%s intent_id=%s project_id=%s tokens_saved=%d",
		matched.ID, matched.Version, matched.Signature, dec.IntentID, projectID, out.TokensUsed)
	return true
}

// optimizeReflex offers the latest samples of a matching reflex to the optional
// bypass optimizer. It runs only after a successful run was recorded so the
// sample gate sees it. Failures are logged and never undo the recorded hit.
func (e *Executor) optimizeReflex(ctx context.Context, store *reflex.Store, matched *reflex.Reflex, dec Decision, projectID string) {
	optimizer := e.cfg.ReflexOptimizer
	if optimizer == nil || optimizer.Complete == nil || optimizer.Judge == nil {
		return
	}
	samples, err := store.ListRuns(ctx, matched.ID)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: list reflex %s runs for optimizer: %v", matched.ID, err), nil)
		return
	}
	opt := *optimizer
	if opt.Store == nil {
		opt.Store = store
	}
	baseSpend := opt.Spend
	opt.Spend = func(spendCtx context.Context, tokens int64) {
		if baseSpend != nil {
			baseSpend(spendCtx, tokens)
		}
		if tokens <= 0 || e.usage == nil {
			return
		}
		total, totalErr := e.usage.ProjectTotal(projectID)
		if totalErr != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: read project %s token total: %v", projectID, totalErr), nil)
		}
		if err := e.usage.Record(TaskUsage{
			ProjectID:   projectID,
			TaskType:    "reflex_optimize",
			IntentID:    dec.IntentID,
			DeltaTokens: tokens,
			TotalTokens: total + tokens,
		}); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: record reflex optimize tokens for project %s: %v", projectID, err), nil)
		}
	}
	candidate, err := opt.MaybeOptimize(ctx, *matched, samples)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: optimize reflex %s: %v", matched.ID, err), nil)
		return
	}
	if candidate != nil {
		e.cfg.logf("dispatch: reflex outcome=optimized reflex_id=%s signature=%s intent_id=%s project_id=%s",
			matched.ID, matched.Signature, dec.IntentID, projectID)
	}
}

// routeReflexEvidence routes a successful reflex's observed text through the
// configured fingerprint router, recording the final basis. Routing is
// auxiliary: an error or an audit-write failure is logged and never turns a
// successful run into a reflex failure.
func (e *Executor) routeReflexEvidence(ctx context.Context, runner *ReflexRunner, matched *reflex.Reflex, dec Decision, projectID string, out reflex.Outcome) {
	response := strings.TrimSpace(out.Fact)
	if stdout := strings.TrimSpace(out.Evidence.Stdout); stdout != "" {
		response = response + "\n" + stdout
	}
	record := runner.RouteRecorder
	if record == nil {
		if store := runner.statsStore(); store != nil {
			record = storeRouteRecorder(store, projectID, matched.ID, dec.IntentID)
		}
	}
	result, err := fingerprint.Route(ctx, runner.Router, response, runner.RuleSource, record)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: fingerprint route for reflex %s project %s: %v", matched.ID, projectID, err), nil)
		return
	}
	e.cfg.logf("dispatch: reflex fingerprint route reflex_id=%s intent_id=%s project_id=%s matches=%d fallback=%t basis=%q",
		matched.ID, dec.IntentID, projectID, len(result.Matches), result.Fallback, result.Basis)
}

// storeRouteRecorder persists one RouteResult into the reflex store's
// fingerprints table. Matches become one row each; a miss or fallback becomes a
// single row with empty product/version/keyword so the basis is auditable
// without fabricating a fingerprint.
func storeRouteRecorder(store *reflex.Store, projectID, reflexID, intentID string) fingerprint.RouteRecorder {
	return func(ctx context.Context, rec fingerprint.RouteResult) error {
		evidence := fmt.Sprintf("project=%s reflex=%s intent=%s fallback=%t rules=%d basis=%s",
			projectID, reflexID, intentID, rec.Fallback, len(rec.Rules), rec.Basis)
		entries := make([]reflex.Fingerprint, 0, len(rec.Matches)+1)
		for _, match := range rec.Matches {
			entries = append(entries, reflex.Fingerprint{
				Product:       match.Product,
				Version:       match.Version,
				SourceKeyword: match.SourceKeyword,
				Evidence:      evidence,
				Confidence:    match.Confidence,
			})
		}
		if len(entries) == 0 {
			entries = append(entries, reflex.Fingerprint{Evidence: evidence})
		}
		return store.RecordFingerprints(ctx, entries)
	}
}

func (e *Executor) recordReflexFailure(ctx context.Context, runner *ReflexRunner, matched *reflex.Reflex, dec Decision, p graph.Project, run reflex.Run) {
	run.Success = false
	e.cfg.logf("dispatch: reflex outcome=fail reflex_id=%s version=%d signature=%s intent_id=%s project_id=%s error=%q",
		matched.ID, matched.Version, matched.Signature, dec.IntentID, decisionProjectID(dec, p), run.Error)
	e.recordReflexRun(ctx, runner, matched, dec, p, run)

	store := runner.statsStore()
	if store == nil {
		return
	}
	count, err := store.MarkFail(ctx, matched.ID)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: mark reflex %s fail: %v", matched.ID, err), nil)
		return
	}
	if count >= reflexQuarantineThreshold {
		e.quarantineReflex(ctx, runner, matched, dec, p, "consecutive_failures")
	}
}

func (e *Executor) recordReflexRun(ctx context.Context, runner *ReflexRunner, matched *reflex.Reflex, dec Decision, p graph.Project, run reflex.Run) {
	store := runner.statsStore()
	if store == nil {
		return
	}
	run.ReflexID = matched.ID
	run.ProjectID = decisionProjectID(dec, p)
	run.IntentID = dec.IntentID
	if err := store.RecordRun(ctx, run); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: record reflex %s run: %v", matched.ID, err), nil)
	}
}

func (e *Executor) quarantineReflex(ctx context.Context, runner *ReflexRunner, matched *reflex.Reflex, dec Decision, p graph.Project, reason string) {
	if store := runner.statsStore(); store != nil {
		if err := store.Quarantine(ctx, matched.ID, reason); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: quarantine reflex %s: %v", matched.ID, err), nil)
		}
	}
	e.cfg.logf("dispatch: reflex outcome=quarantine reflex_id=%s version=%d signature=%s intent_id=%s project_id=%s status_reason=%s",
		matched.ID, matched.Version, matched.Signature, dec.IntentID, decisionProjectID(dec, p), reason)
}

// reflexWorkerName is the graph worker identity for one reflex attempt.
func reflexWorkerName(reflexID string) string {
	return "reflex:" + reflexID
}

// releaseReflexIntent returns a claim to the open pool so the next tick's LLM
// explore task can take it. A release failure is logged and never fatal: lease
// expiry is the backstop. The detached, bounded context keeps a cancelled
// dispatcher context from stranding the claim for the whole lease.
func (e *Executor) releaseReflexIntent(ctx context.Context, projectID, intentID, worker string) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reflexReleaseTimeout)
	defer cancel()
	if _, err := e.client.ReleaseIntent(releaseCtx, projectID, intentID, worker); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: release reflex intent %s: %v", intentID, err), nil)
	}
}

// bindingJudge is the executor-built tool-call admission gate. A nil decider or
// a decider error fails closed to review, which the runtime turns into Defer.
func (e *Executor) bindingJudge(projectID string, intent openIntent, signature string) reflex.BindingJudge {
	return func(ctx context.Context, call reflex.ToolCall) (decision.Verdict, error) {
		claim := decision.Claim{
			ID:        reflexDecisionClaimID(projectID, intent.ID, "binding"),
			ProjectID: projectID,
			TaskType:  "explore",
			Signature: signature,
			Content:   "binding: " + call.Name + " " + commandSummary(call.Arguments),
			Point:     decision.PointBinding,
			Options:   []string{"allow", "deny", "defer"},
			Features: map[string]any{
				"intent_class": intent.Type,
				"tool":         call.Name,
			},
			// Args is a local-only audit copy of the tool arguments; JEV sees
			// only the structural Features.
			Args: copyArgs(call.Arguments),
		}
		if e.cfg.Decider == nil {
			return decision.VerdictReview, nil
		}
		result, err := e.cfg.Decider.Judge(ctx, claim)
		if err != nil {
			// Fail closed: an unavailable judge routes the action to review.
			e.recordClaimAudit(ctx, claim, result, decision.VerdictReview, "binding")
			return decision.VerdictReview, nil
		}
		verdict := e.cfg.Policy.Decide(result)
		e.recordClaimAudit(ctx, claim, result, verdict, "binding")
		return verdict, nil
	}
}

// completionJudge is the executor-built completion gate. Only an explicit
// Result.Bool == true holding a confident allow may write the outcome; a nil
// decider and every error fail closed.
func (e *Executor) completionJudge(projectID string, intent openIntent, signature string) reflex.CompletionFunc {
	return func(ctx context.Context, out reflex.Outcome) (bool, error) {
		claim := decision.Claim{
			ID:        reflexDecisionClaimID(projectID, intent.ID, "completion"),
			ProjectID: projectID,
			TaskType:  "explore",
			Signature: signature,
			Content: "completion: task=" + truncateReflexText(intent.Content, reflexSummaryRunes) +
				"; outcome=" + factSummary(out.Fact),
			Point:   decision.PointCompletion,
			Options: []string{"done", "continue", "defer"},
			Features: map[string]any{
				"intent_class": intent.Type,
			},
		}
		if e.cfg.Decider == nil {
			return false, nil
		}
		result, err := e.cfg.Decider.Judge(ctx, claim)
		if err != nil {
			// Fail closed: record the failed judgement, then surface the error so
			// the executor treats the run as a rejection.
			e.recordClaimAudit(ctx, claim, result, decision.VerdictReview, "rejected")
			return false, fmt.Errorf("completion judge: %w", err)
		}
		verdict := e.cfg.Policy.Decide(result)
		accepted := result.Bool && verdict == decision.VerdictAllow
		outcome := "rejected"
		if accepted {
			outcome = "done"
		}
		e.recordClaimAudit(ctx, claim, result, verdict, outcome)
		return accepted, nil
	}
}

// recordClaimAudit persists one binding/completion judgement for audit. It is
// best-effort: a storage failure is logged and never blocks the reflex path.
func (e *Executor) recordClaimAudit(ctx context.Context, claim decision.Claim, result decision.Result, verdict decision.Verdict, outcome string) {
	if e.cfg.ClaimStore == nil {
		return
	}
	meta := decision.Meta{
		LatencyMS: result.LatencyMS,
		Outcome:   outcome,
		Model:     result.Model,
		Threshold: allowThreshold(e.cfg.Policy),
		Decision:  string(verdict),
	}
	if err := e.cfg.ClaimStore.Save(ctx, claim, result, meta); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("reflex claim audit for project %s: %v", claim.ProjectID, err), nil)
	}
}

// reflexDecisionClaimID is the deterministic audit ID for one executor-built
// judgement point of an intent.
func reflexDecisionClaimID(projectID, intentID, point string) string {
	return projectID + ":" + intentID + ":" + point
}

// copyArgs returns a shallow copy of tool arguments so a claim audit row cannot
// be mutated after the judgement that produced it.
func copyArgs(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	out := make(map[string]any, len(args))
	for key, value := range args {
		out[key] = value
	}
	return out
}

// reflexSignature is the structural short-circuit key. It must match the
// planner's features plus the Hint digest, so a new hint always moves it.
func reflexSignature(stats graphStats, intent openIntent) string {
	return decision.Signature("explore", decision.Features{
		FactCount:   stats.FactCount,
		IntentCount: stats.OrdinaryIntents,
		OpenIntents: stats.OpenIntents,
		IntentClass: intent.Type,
		HintDigest:  fmt.Sprintf("hints=%d", stats.HintCount),
	})
}

func findOpenIntent(intents []openIntent, id string) (openIntent, bool) {
	for _, intent := range intents {
		if intent.ID == id {
			return intent, true
		}
	}
	return openIntent{}, false
}

func commandSummary(args map[string]any) string {
	command, _ := args["command"].(string)
	return truncateReflexText(command, reflexSummaryRunes)
}

func factSummary(fact string) string {
	return truncateReflexText(fact, reflexSummaryRunes)
}

func truncateReflexText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if limit > 0 && len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

// NewReflexApply returns a binder that produces the graph-writing ApplyFunc for
// one matched reflex and intent. The executor has already claimed the intent
// (worker is the held claim), so this second half only concludes it with a
// single fact whose description carries the human summary plus the parseable
// evidence block. A conclude conflict means the claim was lost or the intent
// was already resolved; it is reported as reflex.ErrAlreadyClaimed so the
// executor records a conflict instead of a hit.
func NewReflexApply(client graphserver.Client) ReflexApplyBinder {
	return func(worker, reflexID, intentID string) reflex.ApplyFunc {
		worker = strings.TrimSpace(worker)
		return func(ctx context.Context, p graph.Project, out reflex.Outcome) error {
			if client == nil {
				return fmt.Errorf("%w: reflex apply requires a graph client", reflex.ErrInvalid)
			}
			if worker == "" {
				return fmt.Errorf("%w: reflex apply requires the held worker name", reflex.ErrInvalid)
			}
			fact := strings.TrimSpace(out.Fact)
			if fact == "" {
				return fmt.Errorf("%w: reflex outcome has no fact", reflex.ErrInvalid)
			}
			if strings.TrimSpace(out.Evidence.SandboxID) == "" || strings.TrimSpace(out.Evidence.OutputHash) == "" {
				return fmt.Errorf("%w: reflex outcome has no sandbox evidence", reflex.ErrInvalid)
			}

			// One write: the conclusion fact carries both the human summary and
			// the evidence block. ConcludeIntent trims outer whitespace only, so
			// the block stays parseable. reflexID is carried only for diagnostics.
			description := fact + "\n\n" + out.Evidence.Encode()
			if _, _, err := client.ConcludeIntent(ctx, p.ID, intentID, worker, description, "observation"); err != nil {
				if errors.Is(err, graph.ErrConflict) {
					return fmt.Errorf("%w: intent %s (reflex %s) is no longer held by %s",
						reflex.ErrAlreadyClaimed, intentID, reflexID, worker)
				}
				return fmt.Errorf("reflex apply: conclude intent %s: %w", intentID, err)
			}
			return nil
		}
	}
}

// estimateAvoidedTokens approximates the LLM explore prompt a reflex hit
// avoided. It is a monotone estimate of the intent-derived portion of that
// prompt, not an exact count: one token per four bytes plus a fixed instruction
// allowance, floored at 1 so a hit never records a zero saving.
func estimateAvoidedTokens(intent openIntent) int64 {
	bytes := len(intent.Content) + len(intent.Type) + 256
	tokens := int64(bytes / 4)
	if tokens < 1 {
		return 1
	}
	return tokens
}

// --- derived reflex args and builtin selection ------------------------------

var (
	// reflexURLRe matches one absolute http(s) URL. Printable ASCII is the URI
	// character range, so glued CJK prose or punctuation after a URL is not
	// absorbed into the request path; trailing ASCII punctuation in prose is
	// trimmed by trimReflexURL, not by the pattern.
	reflexURLRe = regexp.MustCompile(`https?://[!-~]+`)
	// reflexCommandRe matches a single backtick-fenced command.
	reflexCommandRe = regexp.MustCompile("`([^`]+)`")
	// reflexMarkerRe matches "marker: token" or "marker=token".
	reflexMarkerRe = regexp.MustCompile(`(?i)marker\s*[:=]\s*(\S+)`)
	// reflexDirectiveRe matches an explicit [builtin:NAME] / [reflex:NAME]
	// directive at the start of the content.
	reflexDirectiveRe = regexp.MustCompile(`^\s*\[(?:builtin|reflex):([A-Za-z0-9_]+)\]`)
)

// builtinNames is the closed set of seeded builtins a directive may name.
var builtinNames = map[string]struct{}{
	"http_probe":         {},
	"evidence_collect":   {},
	"stop_on_marker":     {},
	"fingerprint_lookup": {},
}

// reflexArgs derives the local invocation args for a reflex from the intent.
// It is the single source of truth shared by the planner claim, the executor,
// and replay, so the shape a generated candidate sees is the shape it receives
// at run time. It never invents keys: only values actually present are added.
func reflexArgs(intent openIntent) map[string]any {
	args := map[string]any{"intent_class": intent.Type}
	content := intent.Content

	if _, directiveArgs, ok := parseReflexDirective(content); ok {
		for key, value := range directiveArgs {
			args[key] = value
		}
	}
	if urls := reflexURLRe.FindAllString(content, -1); len(urls) == 1 {
		if _, exists := args["url"]; !exists {
			args["url"] = trimReflexURL(urls[0])
		}
	}
	if commands := reflexCommandRe.FindAllStringSubmatch(content, -1); len(commands) == 1 {
		if _, exists := args["command"]; !exists {
			args["command"] = strings.TrimSpace(commands[0][1])
		}
	}
	if markers := reflexMarkerRe.FindAllStringSubmatch(content, -1); len(markers) == 1 {
		if _, exists := args["marker"]; !exists {
			args["marker"] = strings.Trim(markers[0][1], `"'`)
		}
	}
	return args
}

// trimReflexURL strips trailing punctuation that prose commonly glues to a URL.
func trimReflexURL(url string) string {
	return strings.TrimRight(url, ".,;:!?)]}>\"'")
}

// parseReflexDirective finds an explicit [builtin:NAME] / [reflex:NAME]
// directive and its optional JSON argument object. The object may follow on the
// same line or the next non-empty line. A malformed object is ignored so the
// selector can still fall through to no selection.
func parseReflexDirective(content string) (name string, args map[string]any, ok bool) {
	match := reflexDirectiveRe.FindStringSubmatchIndex(content)
	if match == nil {
		return "", nil, false
	}
	name = strings.ToLower(content[match[2]:match[3]])
	if _, known := builtinNames[name]; !known {
		return "", nil, false
	}
	rest := content[match[1]:]
	args = map[string]any{}
	if obj := firstJSONObject(rest); obj != "" {
		if err := json.Unmarshal([]byte(obj), &args); err != nil {
			args = map[string]any{}
		}
	}
	return name, args, true
}

// firstJSONObject returns the first balanced brace-delimited object in s, or ""
// when none begins after optional whitespace. It scans for the matching close so
// trailing prose after the object is ignored.
func firstJSONObject(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		// Allow one or more blank lines before a next-line object.
		if i := strings.IndexByte(s, '{'); i >= 0 {
			// Only accept when everything before the brace is whitespace/newlines.
			if strings.TrimSpace(s[:i]) != "" {
				return ""
			}
			s = s[i:]
		} else {
			return ""
		}
	}
	depth := 0
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return ""
}

// fingerprintKeywords and probeKeywords are the deterministic keyword sets for
// defaultBuiltinSelector. Matching is case-insensitive on the raw content.
var fingerprintKeywords = []string{"fingerprint", "指纹", "version", "版本", "banner", "server"}

var probeKeywords = []string{"probe", "探测", "status", "状态码", "header", "响应头", "reachable", "可达"}

// defaultBuiltinSelector chooses a seeded builtin for an intent. The rules are
// deterministic and conservative: an explicit directive wins, then a single URL
// paired with fingerprint or probe keywords. Anything else selects nothing.
func defaultBuiltinSelector(intent openIntent, _ map[string]any) (string, bool) {
	if name, _, ok := parseReflexDirective(intent.Content); ok {
		return name, true
	}
	urls := reflexURLRe.FindAllString(intent.Content, -1)
	if len(urls) != 1 {
		return "", false
	}
	lower := strings.ToLower(intent.Content)
	if containsAnyKeyword(lower, fingerprintKeywords) {
		return "fingerprint_lookup", true
	}
	if containsAnyKeyword(lower, probeKeywords) {
		return "http_probe", true
	}
	return "", false
}

func containsAnyKeyword(lower string, keywords []string) bool {
	for _, keyword := range keywords {
		if strings.Contains(lower, keyword) {
			return true
		}
	}
	return false
}
