package dispatch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/misc"
	"AIxVuln/reflex"
)

// generateReflex turns repeated eligible claims for an explore signature into
// a reflex candidate. It is fail-soft: every failure is logged and leaves the
// explore result untouched. A candidate is promoted only after replaying it
// against the triggering claims with zero mismatches.
func (e *Executor) generateReflex(ctx context.Context, dec Decision, p graph.Project) {
	if e == nil || dec.TaskType != worker.TaskExplore {
		return
	}
	generation := e.cfg.ReflexGeneration
	if generation == nil || generation.Generator == nil || generation.ClaimStore == nil ||
		generation.Store == nil || generation.Runtime == nil {
		return
	}
	intent, ok := findOpenIntent(dec.stats.OpenIntentsList, dec.IntentID)
	if !ok {
		return
	}
	signature := reflexSignature(dec.stats, intent)
	active, err := generation.Store.Active(ctx, signature)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: read active reflex for %s: %v", signature, err), nil)
		return
	}
	if active != nil {
		return
	}
	claims, err := generation.ClaimStore.ListBySignature(ctx, signature)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: list claims for generation %s: %v", signature, err), nil)
		return
	}
	eligible := eligibleClaimCount(claims)
	if eligible < generation.Generator.Threshold {
		return
	}
	if !e.beginGenerateAttempt(signature, eligible) {
		return
	}

	candidate, err := generation.Generator.MaybeGenerate(ctx, signature, claims)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: generate reflex %s: %v", signature, err), nil)
		return
	}
	if candidate == nil {
		return
	}
	projectID := decisionProjectID(dec, p)
	if candidate.Tokens > 0 {
		e.chargeReflexGeneration(projectID, dec.IntentID, int64(candidate.Tokens))
	}
	replayClaims := filterClaims(candidate.Claims, claims)
	if len(replayClaims) == 0 {
		misc.Warn("dispatch", fmt.Sprintf("executor: generated reflex %s has no replayable claims", signature), nil)
		return
	}
	parity, err := reflex.Replay(ctx, generation.Runtime, candidate.Source, replayClaims)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: replay generated reflex %s: %v", signature, err), nil)
		return
	}
	if parity.Mismatched > 0 || parity.Matched <= 0 {
		reason := ""
		if len(parity.Reasons) > 0 {
			reason = ": " + parity.Reasons[0]
		}
		misc.Warn("dispatch", fmt.Sprintf("executor: generated reflex %s failed replay parity (%d matched, %d mismatched)%s",
			signature, parity.Matched, parity.Mismatched, reason), nil)
		return
	}
	candidate.Name = generatedReflexName(signature)
	promoted, err := generation.Store.Promote(ctx, *candidate, parity)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: promote generated reflex %s: %v", signature, err), nil)
		return
	}
	e.cfg.logf("dispatch: reflex outcome=generated reflex_id=%s signature=%s intent_id=%s project_id=%s version=%d tokens=%d matched=%d",
		promoted.ID, signature, dec.IntentID, projectID, promoted.Version, candidate.Tokens, parity.Matched)
}

func eligibleClaimCount(claims []decision.Record) int {
	seen := make(map[string]struct{}, len(claims))
	count := 0
	for _, record := range claims {
		id := strings.TrimSpace(record.Claim.ID)
		if id == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(record.Meta.Outcome)) {
		case "failed", "error":
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		count++
	}
	return count
}

func filterClaims(ids []string, claims []decision.Record) []decision.Record {
	if len(ids) == 0 || len(claims) == 0 {
		return nil
	}
	want := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			want[trimmed] = struct{}{}
		}
	}
	if len(want) == 0 {
		return nil
	}
	out := make([]decision.Record, 0, len(want))
	seen := make(map[string]struct{}, len(want))
	for _, record := range claims {
		id := strings.TrimSpace(record.Claim.ID)
		if _, ok := want[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, record)
	}
	return out
}

func generatedReflexName(signature string) string {
	sum := sha256.Sum256([]byte(signature))
	return "generated_" + hex.EncodeToString(sum[:6])
}

func (e *Executor) beginGenerateAttempt(signature string, eligible int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.generateAttempts == nil {
		e.generateAttempts = make(map[string]int)
	}
	if last, ok := e.generateAttempts[signature]; ok && eligible <= last {
		return false
	}
	e.generateAttempts[signature] = eligible
	return true
}

func (e *Executor) chargeReflexGeneration(projectID, intentID string, tokens int64) {
	store := e.usage
	if store == nil || tokens <= 0 {
		return
	}
	total, err := store.ProjectTotal(projectID)
	if err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: generation usage total for project %s: %v", projectID, err), nil)
	}
	if err := store.Record(TaskUsage{
		ProjectID:   projectID,
		TaskType:    "reflex_generate",
		IntentID:    intentID,
		DeltaTokens: tokens,
		TotalTokens: total + tokens,
	}); err != nil {
		misc.Warn("dispatch", fmt.Sprintf("executor: record generation usage for project %s: %v", projectID, err), nil)
	}
}
