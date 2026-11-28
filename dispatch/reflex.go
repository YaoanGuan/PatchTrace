package dispatch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/misc"
	"AIxVuln/reflex"
)

const (
	// reflexQuarantineThreshold is the number of consecutive failures after
	// which a reflex is retired from matching (V3-R5).
	reflexQuarantineThreshold = 3
	// reflexIntentLease mirrors the explore runner's intent lease.
	reflexIntentLease = 5 * time.Minute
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
}

// ReflexApplyBinder binds the reflex and intent ids an ApplyFunc needs.
type ReflexApplyBinder func(reflexID, intentID string) reflex.ApplyFunc

func (r *ReflexRunner) statsStore() *reflex.Store {
	if r == nil {
		return nil
	}
	if provider, ok := r.Matcher.(interface{ Store() *reflex.Store }); ok {
		return provider.Store()
	}
	return nil
}

func (r *ReflexRunner) boundApply(reflexID, intentID string) reflex.ApplyFunc {
	if r == nil {
		return nil
	}
	if r.ApplyBinder != nil {
		return r.ApplyBinder(reflexID, intentID)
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
	if runner.Matcher == nil || runner.Runtime == nil || runner.SandboxID == nil {
		misc.Warn("dispatch", "executor: reflex runner is incomplete; falling back to explore", nil)
		return false
	}

	matched, err := runner.Matcher.Match(ctx, projectID, signature)
	if err != nil {
		// A matcher failure is a miss: never a failure of the project.
		misc.Warn("dispatch", fmt.Sprintf("executor: reflex match for project %s: %v", projectID, err), nil)
		return false
	}
	if matched == nil {
		return false
	}
	apply := runner.boundApply(matched.ID, dec.IntentID)
	if apply == nil {
		misc.Warn("dispatch", "executor: reflex runner has no apply function; falling back to explore", nil)
		return false
	}

	sandboxID, err := runner.SandboxID(ctx, projectID)
	if err != nil {
		// A missing sandbox is an environment problem, not a reflex failure:
		// fall back without poisoning the reflex's failure counter.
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
	out, runErr := rt.Run(ctx, matched.Source, reflex.Input{
		ProjectID: projectID,
		SandboxID: sandboxID,
		Workdir:   workdir,
		Timeout:   e.cfg.ExploreTimeout,
	})
	// Defer wins over a simultaneous error: the binding judge's error path
	// interrupts the VM but still marks the run as deferred, which is not a
	// reflex failure.
	if out.Defer {
		// A deferred binding is not a failure: record the run, reset nothing,
		// and hand the state back to the normal explore runner.
		e.recordReflexRun(ctx, runner, matched, dec, p, reflex.Run{Error: "defer"})
		return false
	}
	if runErr != nil {
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{Error: runErr.Error()})
		return false
	}

	complete := runner.Complete
	if complete == nil {
		complete = e.completionJudge(projectID, intent, signature)
	}
	done, completeErr := complete(ctx, out)
	if completeErr != nil || !done {
		message := "completion rejected"
		if completeErr != nil {
			message += ": " + completeErr.Error()
		}
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{Error: message})
		return false
	}

	if applyErr := apply(ctx, p, out); applyErr != nil {
		if errors.Is(applyErr, reflex.ErrAlreadyClaimed) {
			// Another worker owns the intent. This executor lost the race; it
			// must not count a hit, quarantine the reflex, or fall back (the
			// explore runner would only conflict on the same claim too).
			e.recordReflexRun(ctx, runner, matched, dec, p, reflex.Run{Error: "claim conflict"})
			return true
		}
		parity := ""
		if errors.Is(applyErr, reflex.ErrParityMismatch) {
			parity = "mismatch"
		}
		e.recordReflexFailure(ctx, runner, matched, dec, p, reflex.Run{
			Error:  applyErr.Error(),
			Parity: parity,
		})
		if parity != "" {
			e.quarantineReflex(ctx, runner, matched.ID)
		}
		// Never fall back after an apply attempt: a partially written fact must
		// not be duplicated by the LLM path.
		return true
	}

	if store := runner.statsStore(); store != nil {
		if err := store.MarkHit(ctx, matched.ID); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: mark reflex %s hit: %v", matched.ID, err), nil)
		}
		if err := store.RecordRun(ctx, reflex.Run{
			ReflexID:     matched.ID,
			ProjectID:    projectID,
			IntentID:     dec.IntentID,
			Success:      true,
			TokensSaved:  out.TokensUsed,
			EvidenceHash: out.Evidence.OutputHash,
		}); err != nil {
			misc.Warn("dispatch", fmt.Sprintf("executor: record reflex %s run: %v", matched.ID, err), nil)
		}
	}
	return true
}

func (e *Executor) recordReflexFailure(ctx context.Context, runner *ReflexRunner, matched *reflex.Reflex, dec Decision, p graph.Project, run reflex.Run) {
	run.Success = false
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
		e.quarantineReflex(ctx, runner, matched.ID)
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

func (e *Executor) quarantineReflex(ctx context.Context, runner *ReflexRunner, reflexID string) {
	store := runner.statsStore()
	if store == nil {
		return
	}
	if err := store.Quarantine(ctx, reflexID); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: quarantine reflex %s: %v", reflexID, err), nil)
	}
}

// bindingJudge is the executor-built tool-call admission gate. A nil decider or
// a decider error fails closed to review, which the runtime turns into Defer.
func (e *Executor) bindingJudge(projectID string, intent openIntent, signature string) reflex.BindingJudge {
	return func(ctx context.Context, call reflex.ToolCall) (decision.Verdict, error) {
		claim := decision.Claim{
			ID:        projectID + ":" + intent.ID + ":binding",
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
		}
		return e.judgeVerdict(ctx, claim), nil
	}
}

// completionJudge is the executor-built completion gate. Only an explicit
// Result.Bool == true holding a confident allow may write the outcome; a nil
// decider and every error fail closed.
func (e *Executor) completionJudge(projectID string, intent openIntent, signature string) reflex.CompletionFunc {
	return func(ctx context.Context, out reflex.Outcome) (bool, error) {
		claim := decision.Claim{
			ID:        projectID + ":" + intent.ID + ":completion",
			ProjectID: projectID,
			TaskType:  "explore",
			Signature: signature,
			Content:   "completion: " + factSummary(out.Fact),
			Point:     decision.PointCompletion,
			Options:   []string{"done", "continue", "defer"},
			Features: map[string]any{
				"intent_class": intent.Type,
			},
		}
		if e.cfg.Decider == nil {
			return false, nil
		}
		result, err := e.cfg.Decider.Judge(ctx, claim)
		if err != nil {
			return false, fmt.Errorf("completion judge: %w", err)
		}
		return result.Bool && e.cfg.Policy.Decide(result) == decision.VerdictAllow, nil
	}
}

func (e *Executor) judgeVerdict(ctx context.Context, claim decision.Claim) decision.Verdict {
	if e.cfg.Decider == nil {
		return decision.VerdictReview
	}
	result, err := e.cfg.Decider.Judge(ctx, claim)
	if err != nil {
		// Fail closed: an unavailable judge routes the action to review.
		return decision.VerdictReview
	}
	return e.cfg.Policy.Decide(result)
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
// one matched reflex and intent. It claims the intent with a reflex-scoped
// worker and concludes the intent with a single fact whose description carries
// the human summary plus the parseable evidence block. A claim conflict means
// another worker owns the intent (or already wrote the conclusion) and returns
// reflex.ErrAlreadyClaimed rather than silently succeeding.
func NewReflexApply(client graphserver.Client) ReflexApplyBinder {
	return func(reflexID, intentID string) reflex.ApplyFunc {
		return func(ctx context.Context, p graph.Project, out reflex.Outcome) error {
			if client == nil {
				return fmt.Errorf("%w: reflex apply requires a graph client", reflex.ErrInvalid)
			}
			fact := strings.TrimSpace(out.Fact)
			if fact == "" {
				return fmt.Errorf("%w: reflex outcome has no fact", reflex.ErrInvalid)
			}
			if strings.TrimSpace(out.Evidence.SandboxID) == "" || strings.TrimSpace(out.Evidence.OutputHash) == "" {
				return fmt.Errorf("%w: reflex outcome has no sandbox evidence", reflex.ErrInvalid)
			}

			workerName := "reflex:" + reflexID
			if _, err := client.ClaimIntent(ctx, p.ID, intentID, workerName, reflexIntentLease); err != nil {
				if errors.Is(err, graph.ErrConflict) {
					return fmt.Errorf("%w: intent %s is held by another worker", reflex.ErrAlreadyClaimed, intentID)
				}
				return fmt.Errorf("reflex apply: claim intent %s: %w", intentID, err)
			}

			// One write: the conclusion fact carries both the human summary and
			// the evidence block. ConcludeIntent trims outer whitespace only, so
			// the block stays parseable.
			description := fact + "\n\n" + out.Evidence.Encode()
			if _, _, err := client.ConcludeIntent(ctx, p.ID, intentID, workerName, description, "observation"); err != nil {
				return fmt.Errorf("reflex apply: conclude intent %s: %w", intentID, err)
			}
			return nil
		}
	}
}
