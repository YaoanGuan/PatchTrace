package dispatch

import (
	"context"
	"fmt"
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
	triggerInitial     = "initial"
	triggerNewFacts    = "new_facts"
	triggerNewHints    = "new_hints"
	triggerOpenDrained = "open_intents_drained"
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

	// 3. Explore a claimable (open) ordinary intent. The optional decision gate
	// runs after the pure rules: bootstrap and reason above are never gated,
	// and a deferred intent is left open (not deleted) for a later tick.
	if stats.OpenIntentID != "" {
		if d.cfg.Decider != nil && !d.decideExplore(ctx, p, stats) {
			return Decision{}, stats, false, nil
		}
		return Decision{
			ProjectID: p.ID,
			TaskType:  worker.TaskExplore,
			IntentID:  stats.OpenIntentID,
		}, stats, true, nil
	}

	return Decision{}, stats, false, nil
}

// decideExplore runs the optional decision gate for the first open ordinary
// intent and reports whether the original explore rule may proceed.
//
// The gate is additive and fail-safe by construction:
//   - a decider error on an ordinary intent falls back to the original rules;
//   - a decider error on a high-risk intent fails closed to review (defer);
//   - a defer choice, deny, or any non-allow verdict defers the intent, which
//     stays open (state unchanged) for a later tick;
//   - a high-risk intent is never auto-allowed, whatever the result says.
//
// A claim is recorded at most once per call, and only when the decider actually
// returned a result.
func (d *Dispatcher) decideExplore(ctx context.Context, p graph.Project, stats graphStats) bool {
	claim := planClaim(p, stats)
	highRisk := isHighRiskIntent(stats.OpenIntentType)

	result, err := d.cfg.Decider.Judge(ctx, claim)
	if err != nil {
		// JEV unavailable: the original rules still apply to ordinary work,
		// but a high-risk intent must never be auto-allowed.
		return !highRisk
	}

	verdict := d.cfg.Policy.Decide(result)
	if highRisk {
		// Review, never auto-allow. At the planner point "review" means the
		// intent is deferred back to Reason on a later tick.
		verdict = decision.VerdictReview
	}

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
func planClaim(p graph.Project, stats graphStats) decision.Claim {
	content := stats.OpenIntentContent
	if content == "" {
		content = stats.OpenIntentID
	}
	features := decision.Features{
		FactCount:   stats.FactCount,
		IntentCount: stats.OrdinaryIntents,
		OpenIntents: stats.OpenIntents,
		IntentClass: stats.OpenIntentType,
	}
	return decision.Claim{
		ID:        fmt.Sprintf("%s:plan:%s", p.ID, stats.OpenIntentID),
		ProjectID: p.ID,
		TaskType:  "explore",
		Signature: decision.Signature("explore", features),
		Content:   "decide whether to explore intent: " + content,
		Point:     decision.PointPlan,
		// A routing point must always keep "defer": it means "hand back to
		// Reason", never human approval.
		Options: []string{"accept", "defer"},
		Features: map[string]any{
			"intent_class": stats.OpenIntentType,
			"risk":         riskClass(stats.OpenIntentType),
		},
	}
}

// isHighRiskIntent reports whether an ordinary intent asks for an exploit-like
// action that must always be reviewed rather than auto-allowed.
func isHighRiskIntent(intentType string) bool {
	switch strings.ToLower(strings.TrimSpace(intentType)) {
	case "exploit_idea", "exploit", "poc", "attack":
		return true
	default:
		return false
	}
}

func riskClass(intentType string) string {
	if isHighRiskIntent(intentType) {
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

// graphStats is the small projection of the YAML export used by the decision
// rules. Keeping it behind parseGraphStats lets a future protocol Stats method
// replace the YAML round-trip without touching the rules.
type graphStats struct {
	FactCount int
	HintCount int

	// OpenIntents counts claimable ordinary intents (state=open). Reserved
	// bootstrap intents are excluded: they are handled by the bootstrap task.
	OpenIntents int
	// OpenIntentID is the first open ordinary intent, in export order.
	OpenIntentID string
	// OpenIntentType and OpenIntentContent describe that intent; the decision
	// gate builds its claim from them.
	OpenIntentType    string
	OpenIntentContent string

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
			if stats.OpenIntentID == "" {
				stats.OpenIntentID = in.ID
				stats.OpenIntentType = strings.TrimSpace(in.Type)
				stats.OpenIntentContent = strings.TrimSpace(in.Content)
			}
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
