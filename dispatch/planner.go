package dispatch

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/misc"

	yaml "github.com/goccy/go-yaml"
)

// Reason trigger values recorded on the project reason lease. They describe
// which "new situation" rule fired; the set is intentionally small.
const (
	triggerInitial        = "initial"
	triggerNewFacts       = "new_facts"
	triggerNewHints       = "new_hints"
	triggerOpenDrained    = "open_intents_drained"
	triggerIntentDeferred = "intent_deferred"
)

// reservedBootstrapIntentContent is the fixed description of the single
// bootstrap intent the dispatcher may reserve on an initial project.
const reservedBootstrapIntentContent = "bootstrap"

// reservedBootstrapIntentCreator is the fixed creator of every reserved
// intent written by the bootstrap runner. The creator alone marks an intent as
// reserved: the bootstrap fact and the inverted exploit idea share it, and
// neither is ordinary claimable work.
const reservedBootstrapIntentCreator = "dispatcher.bootstrap"

// Decision is the planner's verdict for one project. WorkerName is filled by
// the dispatcher loop after worker selection; PlanProject only decides the
// task type, intent and trigger.
type Decision struct {
	ProjectID  string
	TaskType   worker.TaskType
	IntentID   string
	WorkerName string
	Trigger    string

	// stats is the graph projection captured when this decision was planned.
	// The executor hands it back through the reason success hook so the
	// baseline records what the successful run observed.
	stats graphStats
}

// PlanProject decides what the project needs next. It is a pure read of the
// graph and dispatcher-local state: it never claims a lease or writes the
// protocol. ok is false when no task is currently warranted.
func (d *Dispatcher) PlanProject(ctx context.Context, p graph.Project) (Decision, bool, error) {
	dec, _, ok, err := d.planProject(ctx, p)
	return dec, ok, err
}

// planProject is the internal form that also returns the parsed graph counts so
// the loop can record the reason snapshot without exporting the graph twice.
func (d *Dispatcher) planProject(ctx context.Context, p graph.Project) (Decision, graphStats, bool, error) {
	if p.Status != "" && p.Status != "active" {
		return Decision{}, graphStats{}, false, nil
	}

	export, err := d.client.ExportYAML(ctx, p.ID)
	if err != nil {
		return Decision{}, graphStats{}, false, fmt.Errorf("dispatch: plan project %s: %w", p.ID, err)
	}
	stats, err := parseGraphStats(export)
	if err != nil {
		return Decision{}, graphStats{}, false, fmt.Errorf("dispatch: plan project %s: %w", p.ID, err)
	}
	// No deferred intent is open any more: the cached all-deferred state is
	// stale even if a later tick sees a different graph shape.
	if len(stats.OpenIntentsList) == 0 {
		d.clearDeferral(p.ID)
	}

	// A claimed reserved bootstrap intent means a bootstrap task is already
	// running for this project; it owns the project until it concludes.
	if stats.ReservedClaimed {
		return Decision{}, stats, false, nil
	}

	// 1. Initial state: only the origin/goal facts and no ordinary intents.
	// An existing open reserved bootstrap intent is reused.
	if p.BootstrapEnabled && stats.Initial && stats.OrdinaryIntents == 0 {
		return Decision{
			ProjectID: p.ID,
			TaskType:  worker.TaskBootstrap,
			IntentID:  stats.ReservedOpenIntentID,
		}, stats, true, nil
	}

	// 2. New situation: reason runs only when no intent is claimable and the
	// project-level reason lease is free.
	if stats.OpenIntents == 0 && !reasonLeaseHeld(p) {
		d.stateMu.Lock()
		prev, seen := d.lastReason[p.ID]
		d.stateMu.Unlock()
		if trigger, ok := newSituationTrigger(prev, stats, seen); ok {
			return Decision{
				ProjectID: p.ID,
				TaskType:  worker.TaskReason,
				Trigger:   trigger,
			}, stats, true, nil
		}
	}

	// 3. Explore a claimable (open) ordinary intent. With no decision layer the
	// original rule applies unchanged: explore the first open intent in export
	// order. With a decider, every open intent is judged in order and the first
	// allowed one is dispatched; deferred intents stay open.
	if len(stats.OpenIntentsList) > 0 {
		if d.cfg.Decider == nil {
			return exploreDecision(p, stats.OpenIntentsList[0]), stats, true, nil
		}
		if d.deferralUnchanged(p.ID, stats) {
			// This exact all-deferred graph was already handed to Reason; do not
			// spend another JEV call or another Reason task on it.
			return Decision{}, stats, false, nil
		}
		for _, intent := range stats.OpenIntentsList {
			claim := d.planClaim(p, stats, intent)
			if d.decideExplore(ctx, p, claim, intent) {
				d.clearDeferral(p.ID)
				return exploreDecision(p, intent), stats, true, nil
			}
		}

		// Every open intent was deferred or reviewed. Hand the state to Reason
		// only when nobody else holds the reason lease. The deferral state is not
		// cached here: the dispatcher caches it only after the executor confirms
		// the Reason task actually started, so a refused or failed start is
		// retried rather than suppressed.
		if reasonLeaseHeld(p) {
			return Decision{}, stats, false, nil
		}
		return Decision{
			ProjectID: p.ID,
			TaskType:  worker.TaskReason,
			Trigger:   triggerIntentDeferred,
		}, stats, true, nil
	}

	return Decision{}, stats, false, nil
}

func exploreDecision(p graph.Project, intent openIntent) Decision {
	return Decision{
		ProjectID: p.ID,
		TaskType:  worker.TaskExplore,
		IntentID:  intent.ID,
	}
}

// decideExplore runs the optional decision gate for one open ordinary intent
// and reports whether it may be explored.
//
// The gate is additive and fail-safe by construction:
//   - a decider error on an ordinary intent falls back to the original rules;
//   - a decider error on a high-risk intent fails closed to review (defer);
//   - a defer choice, deny, or any non-allow verdict defers the intent, which
//     stays open (state unchanged). When every open intent is deferred, the
//     planner hands the state to Reason with trigger intent_deferred; Reason
//     then runs at most once per unchanged deferred state;
//   - a high-risk intent is never auto-allowed, whatever the result says.
//
// A claim is recorded at most once per judged intent, and only when the decider
// actually returned a result.
func (d *Dispatcher) decideExplore(ctx context.Context, p graph.Project, claim decision.Claim, intent openIntent) bool {
	highRisk := isHighRiskIntent(intent.Type, intent.Content)

	result, err := d.cfg.Decider.Judge(ctx, claim)
	if err != nil {
		// JEV unavailable: the original rules still apply to ordinary work,
		// but a high-risk intent must never be auto-allowed.
		fallback := decision.VerdictAllow
		if highRisk {
			fallback = decision.VerdictReview
		}
		d.cfg.logf("dispatch: plan decision task_type=%s claim_id=%s signature=%s model=%s threshold=%v decision=%s error=%q",
			claim.TaskType, claim.ID, claim.Signature, result.Model,
			allowThreshold(d.cfg.Policy), fallback, err.Error())
		return !highRisk
	}

	policyVerdict := d.cfg.Policy.Decide(result)
	verdict := policyVerdict
	if highRisk {
		// Review, never auto-allow. At the planner point review means the
		// intent is deferred; once all open intents are deferred, Reason is
		// invoked with trigger intent_deferred.
		verdict = decision.VerdictReview
	}
	// Log the policy verdict and the effective verdict separately so a forced
	// review is distinguishable from a policy review in the audit trail.
	d.cfg.logf("dispatch: plan decision task_type=%s claim_id=%s signature=%s model=%s threshold=%v decision=%s effective=%s confidence=%.3f",
		claim.TaskType, claim.ID, claim.Signature, result.Model,
		allowThreshold(d.cfg.Policy), policyVerdict, verdict, result.Confidence)

	if d.cfg.ClaimStore != nil {
		meta := decision.Meta{
			LatencyMS: result.LatencyMS,
			Model:     result.Model,
			Threshold: allowThreshold(d.cfg.Policy),
			Decision:  string(verdict),
			Outcome:   "plan",
		}
		if saveErr := d.cfg.ClaimStore.Save(ctx, claim, result, meta); saveErr != nil {
			// Audit storage must never block scheduling.
			misc.Warn("dispatch", fmt.Sprintf("plan claim audit for project %s: %v", p.ID, saveErr), nil)
		}
	}
	return verdict == decision.VerdictAllow
}

// planClaim builds the closed plan-point claim for one open intent. Content and
// features are structural; the signature ignores the human text.
func (d *Dispatcher) planClaim(p graph.Project, stats graphStats, intent openIntent) decision.Claim {
	content := intent.Content
	if content == "" {
		content = intent.ID
	}
	features := decision.Features{
		FactCount:   stats.FactCount,
		IntentCount: stats.OrdinaryIntents,
		OpenIntents: stats.OpenIntents,
		IntentClass: intent.Type,
		HintDigest:  fmt.Sprintf("hints=%d", stats.HintCount),
	}
	return decision.Claim{
		ID:        fmt.Sprintf("%s:plan:%s", p.ID, intent.ID),
		ProjectID: p.ID,
		TaskType:  "explore",
		Signature: decision.Signature("explore", features),
		Content:   "decide whether to explore intent: " + content,
		Point:     decision.PointPlan,
		// A routing point must always keep "defer": it means "hand back to
		// Reason", never human approval.
		Options: []string{"accept", "defer"},
		// Args is local invocation input for a later reflex; it is persisted for
		// replay and never sent to JEV (I2).
		Args: reflexArgs(intent),
		Features: map[string]any{
			"intent_class": intent.Type,
			"risk":         riskClass(intent.Type, intent.Content),
			// RemoteDecider maps a plan score below this bound to "defer", so a
			// score in [review, allow) can never be silently accepted.
			"defer_below": reviewThreshold(d.cfg.Policy),
		},
	}
}

// high-risk intent types and content markers are a best-effort classification
// at the plan point. Enforcement of dangerous actions stays with the binding
// and guardrail points; here a high-risk intent is simply never auto-allowed.
var highRiskIntentTypes = []string{"exploit_idea", "exploit", "poc", "attack"}

// highRiskContentWord matches English exploit markers and their common
// inflections on word boundaries so benign words such as "exploitation",
// "pocket" or "attacker" do not trip the gate.
var highRiskContentWord = regexp.MustCompile(`(?i)\b(exploit(?:s|ed|ing)?|poc|attack(?:s|ed|ing)?)\b`)

// highRiskContentSubstrings are the Chinese exploit markers. They are matched
// as substrings because CJK text has no whitespace word boundaries. Common
// benign terms such as 验证 (verify) are deliberately not matched.
var highRiskContentSubstrings = []string{"利用", "攻击"}

// isHighRiskIntent reports whether an intent asks for an exploit-like action
// that must always be reviewed rather than auto-allowed. Planner-generated
// intents usually default to type "gap", so the content is checked as well;
// this is a heuristic, not a security boundary.
func isHighRiskIntent(intentType, content string) bool {
	typ := strings.ToLower(strings.TrimSpace(intentType))
	for _, marker := range highRiskIntentTypes {
		if typ == marker {
			return true
		}
	}
	if highRiskContentWord.MatchString(content) {
		return true
	}
	for _, marker := range highRiskContentSubstrings {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

func riskClass(intentType, content string) string {
	if isHighRiskIntent(intentType, content) {
		return "high"
	}
	return "normal"
}

// allowThreshold mirrors decision.Policy's default without changing that
// package: the zero value means the production 0.9 allow threshold.
func allowThreshold(p decision.Policy) float64 {
	if p.AllowThreshold > 0 {
		return p.AllowThreshold
	}
	return 0.9
}

// reviewThreshold mirrors decision.Policy's default: the zero value means the
// production 0.8 review threshold.
func reviewThreshold(p decision.Policy) float64 {
	if p.ReviewThreshold > 0 {
		return p.ReviewThreshold
	}
	return 0.8
}

// deferredReasonState identifies the exact graph state already handed to Reason
// after every open intent was deferred. A repeat tick with the same facts,
// hints and deferred signatures must not re-judge or re-run Reason.
type deferredReasonState struct {
	FactCount  int
	HintCount  int
	Signatures []string
}

// deferralUnchanged reports whether this graph already produced a Reason task
// for the same all-deferred state. A mismatch drops the stale cache.
func (d *Dispatcher) deferralUnchanged(projectID string, stats graphStats) bool {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()

	prev, ok := d.deferredReason[projectID]
	if !ok {
		return false
	}
	if prev.FactCount != stats.FactCount || prev.HintCount != stats.HintCount {
		delete(d.deferredReason, projectID)
		return false
	}
	signatures := openIntentSignatures(stats)
	if !sameStrings(prev.Signatures, signatures) {
		delete(d.deferredReason, projectID)
		return false
	}
	return true
}

// deferralEpoch snapshots the invalidation counter. A caller captures it
// before starting a Reason task and passes it to rememberDeferralAt so a
// failure that clears the cache in the meantime is not overwritten.
func (d *Dispatcher) deferralEpoch() uint64 {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	return d.deferredEpoch
}

// rememberDeferralAt caches the state just handed to Reason, but only when no
// invalidation happened since epoch was captured. This is called after the
// executor confirmed the task started; a refused start or an immediate failure
// bumps the epoch and prevents a stale "already handed to Reason" marker.
func (d *Dispatcher) rememberDeferralAt(projectID string, stats graphStats, signatures []string, epoch uint64) {
	sorted := append([]string(nil), signatures...)
	sort.Strings(sorted)

	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	if d.deferredEpoch != epoch {
		return
	}
	if d.deferredReason == nil {
		d.deferredReason = make(map[string]deferredReasonState)
	}
	d.deferredReason[projectID] = deferredReasonState{
		FactCount:  stats.FactCount,
		HintCount:  stats.HintCount,
		Signatures: sorted,
	}
}

// clearDeferral drops the cached all-deferred state for a project, e.g. after an
// intent was dispatched, a task failed, or the graph changed. It also bumps the
// epoch so an in-flight rememberDeferralAt cannot resurrect the stale state.
func (d *Dispatcher) clearDeferral(projectID string) {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	delete(d.deferredReason, projectID)
	d.deferredEpoch++
}

// openIntentSignatures returns the sorted plan signatures of every open
// ordinary intent. It is used only to compare deferral state, never to judge.
func openIntentSignatures(stats graphStats) []string {
	signatures := make([]string, 0, len(stats.OpenIntentsList))
	for _, intent := range stats.OpenIntentsList {
		signatures = append(signatures, planSignature(stats, intent))
	}
	sort.Strings(signatures)
	return signatures
}

func planSignature(stats graphStats, intent openIntent) string {
	return decision.Signature("explore", decision.Features{
		FactCount:   stats.FactCount,
		IntentCount: stats.OrdinaryIntents,
		OpenIntents: stats.OpenIntents,
		IntentClass: intent.Type,
		HintDigest:  fmt.Sprintf("hints=%d", stats.HintCount),
	})
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// openIntent is the planner's view of one claimable ordinary intent.
type openIntent struct {
	ID      string
	Type    string
	Content string
}

// graphStats is the small projection of the YAML export used by the decision
// rules. Keeping it behind parseGraphStats lets a future protocol Stats method
// replace the YAML round-trip without touching the rules.
type graphStats struct {
	FactCount int
	HintCount int

	// OpenIntents counts claimable ordinary intents (state=open). Reserved
	// bootstrap intents are excluded: they are handled by the bootstrap task.
	OpenIntents int
	// OpenIntentsList lists every open ordinary intent in export order. The
	// pure rule explores the first; the decision gate walks all of them so a
	// deferred head intent cannot block later work.
	OpenIntentsList []openIntent

	// OrdinaryIntents counts every non-reserved intent regardless of state.
	OrdinaryIntents int
	// Initial is true when the only facts are origin and goal.
	Initial bool
	// ReservedOpenIntentID is the open reserved bootstrap intent, if any.
	ReservedOpenIntentID string
	// ReservedClaimed is true when the reserved bootstrap intent is claimed,
	// which means a bootstrap task is already running for this project.
	ReservedClaimed bool
}

type exportSnapshot struct {
	Facts   []exportFact   `yaml:"facts"`
	Hints   []struct{}     `yaml:"hints"`
	Intents []exportIntent `yaml:"intents"`
}

type exportFact struct {
	ID   string `yaml:"id"`
	Type string `yaml:"type"`
}

type exportIntent struct {
	ID      string   `yaml:"id"`
	Type    string   `yaml:"type"`
	Content string   `yaml:"content"`
	From    []string `yaml:"from"`
	State   string   `yaml:"state"`
	Creator string   `yaml:"creator"`
}

// parseGraphStats derives the decision counts from the fixed
// project/hints/facts/intents YAML export produced by graph.ExportYAML.
func parseGraphStats(export string) (graphStats, error) {
	var snapshot exportSnapshot
	if err := yaml.Unmarshal([]byte(export), &snapshot); err != nil {
		return graphStats{}, fmt.Errorf("parse graph export: %w", err)
	}

	stats := graphStats{
		FactCount: len(snapshot.Facts),
		HintCount: len(snapshot.Hints),
	}
	// The store seeds origin/goal with both those ids and those fact types.
	// Accept either marker so a minimal export fixture without types still
	// identifies the initial state.
	factIDs := make(map[string]struct{}, len(snapshot.Facts))
	factTypes := make(map[string]struct{}, len(snapshot.Facts))
	for _, f := range snapshot.Facts {
		factIDs[strings.TrimSpace(f.ID)] = struct{}{}
		factTypes[strings.TrimSpace(f.Type)] = struct{}{}
	}
	if len(snapshot.Facts) == 2 {
		stats.Initial = hasBoth(factIDs, "origin", "goal") || hasBoth(factTypes, "origin", "goal")
	}

	for _, in := range snapshot.Intents {
		if isReservedIntent(in) {
			// Only the bootstrap intent itself gates the initial bootstrap;
			// a leftover reserved exploit_idea intent must not be reused or
			// counted as ordinary work.
			if isBootstrapIntent(in) {
				switch in.State {
				case "open":
					if stats.ReservedOpenIntentID == "" {
						stats.ReservedOpenIntentID = in.ID
					}
				case "claimed":
					stats.ReservedClaimed = true
				}
			}
			continue
		}
		stats.OrdinaryIntents++
		if in.State == "open" {
			stats.OpenIntents++
			stats.OpenIntentsList = append(stats.OpenIntentsList, openIntent{
				ID:      in.ID,
				Type:    strings.TrimSpace(in.Type),
				Content: strings.TrimSpace(in.Content),
			})
		}
	}
	return stats, nil
}

func hasBoth(set map[string]struct{}, a, b string) bool {
	_, hasA := set[a]
	_, hasB := set[b]
	return hasA && hasB
}

// isReservedIntent reports whether the intent was written by the bootstrap
// runner. Reserved intents are excluded from ordinary counts and are never
// dispatched as explore work.
func isReservedIntent(in exportIntent) bool {
	return strings.TrimSpace(in.Creator) == reservedBootstrapIntentCreator
}

// isBootstrapIntent narrows a reserved intent to the bootstrap task itself
// (as opposed to the exploit_idea fact the same runner later writes).
func isBootstrapIntent(in exportIntent) bool {
	return strings.TrimSpace(in.Content) == reservedBootstrapIntentContent
}

// reasonLeaseHeld reports whether another worker currently owns the project
// reason lease. Expired leases are reclaimed by the graph server on every read
// path (ListProjects/GetProject), so a non-nil Reason already means "live".
func reasonLeaseHeld(p graph.Project) bool {
	return p.Reason != nil
}

// newSituationTrigger applies the "new situation" definition. seen is false
// the first time the planner observes a project.
func newSituationTrigger(prev lastReason, cur graphStats, seen bool) (string, bool) {
	if !seen {
		return triggerInitial, true
	}
	switch {
	case cur.FactCount > prev.FactCount:
		return triggerNewFacts, true
	case cur.HintCount > prev.HintCount:
		return triggerNewHints, true
	case prev.HadOpen && cur.OpenIntents == 0:
		return triggerOpenDrained, true
	default:
		return "", false
	}
}
