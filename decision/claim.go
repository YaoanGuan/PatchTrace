// Package decision defines the judge-evaluate-verify (JEV) decision contract,
// the remote JEV/Facader client, and the fail-closed threshold policy.
//
// The package is intentionally offline-testable: it depends only on the
// standard library and never imports AIxVuln/Web or any Docker/LLM runtime.
package decision

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Judgment is the kind of typed question a claim asks the JEV service.
type Judgment int

const (
	// JudgeBool is a yes/no judgment (wire type "noul").
	JudgeBool Judgment = iota
	// JudgeChoice is an n-way single choice.
	JudgeChoice
	// JudgeRank orders a candidate set.
	JudgeRank
	// JudgeScore assigns a bounded score.
	JudgeScore
)

// String returns the canonical lowercase name of the judgment kind.
func (j Judgment) String() string {
	switch j {
	case JudgeBool:
		return "bool"
	case JudgeChoice:
		return "choice"
	case JudgeRank:
		return "rank"
	case JudgeScore:
		return "score"
	default:
		return "unknown"
	}
}

// Point identifies where in the harness a decision is requested.
type Point string

const (
	// PointPlan is the planner gate (explore vs reason vs defer).
	PointPlan Point = "plan"
	// PointBinding is the tool-call admission gate.
	PointBinding Point = "binding"
	// PointCompletion decides whether a task is complete.
	PointCompletion Point = "completion"
	// PointGuardrail classifies a command as safe/approval/forbidden.
	PointGuardrail Point = "guardrail"
	// PointPOC classifies a proof-of-concept artifact.
	PointPOC Point = "poc"
	// PointFingerprint routes a candidate component/version.
	PointFingerprint Point = "fingerprint"
)

// Claim is a closed question posed to a Decider. It deliberately carries no
// target secrets: Features must be structural and de-identified.
type Claim struct {
	ID        string
	ProjectID string
	TaskType  string // bootstrap | reason | explore | guardrail | poc | fingerprint
	Signature string
	Content   string // objective description of what is being judged
	Point     Point
	Options   []string       // closed options; routing points must include "defer"
	Features  map[string]any // structural features only
}

// knownTaskTypes is the closed set from the v3 contract.
var knownTaskTypes = map[string]struct{}{
	"bootstrap":   {},
	"reason":      {},
	"explore":     {},
	"guardrail":   {},
	"poc":         {},
	"fingerprint": {},
}

// Judgment infers the wire question type. A claim may override the point
// default with Features["judgment"], e.g. a bool question at the completion
// point.
func (c Claim) Judgment() Judgment {
	if raw, ok := c.Features["judgment"]; ok {
		switch strings.ToLower(strings.TrimSpace(fmt.Sprint(raw))) {
		case "bool", "noul", "yesno":
			return JudgeBool
		case "choice", "choose":
			return JudgeChoice
		case "rank", "ranking":
			return JudgeRank
		case "score":
			return JudgeScore
		}
	}

	switch c.Point {
	case PointPlan:
		return JudgeScore
	case PointCompletion:
		return JudgeBool
	case PointFingerprint:
		return JudgeRank
	case PointBinding, PointGuardrail, PointPOC:
		return JudgeChoice
	}
	if len(c.Options) > 0 {
		return JudgeChoice
	}
	return JudgeBool
}

// Validate rejects claims that do not satisfy the closed contract. It is
// fail-closed: an unrecognized task type, point, or option set is ErrInvalid.
func (c Claim) Validate() error {
	if strings.TrimSpace(c.ID) == "" ||
		strings.TrimSpace(c.TaskType) == "" ||
		strings.TrimSpace(c.Content) == "" {
		return ErrInvalid
	}
	if _, ok := knownTaskTypes[c.TaskType]; !ok {
		return ErrInvalid
	}

	switch c.Point {
	case PointPlan, PointBinding, PointCompletion:
		if !containsString(c.Options, "defer") {
			return ErrInvalid
		}
	case PointGuardrail:
		if !sameStringSet(c.Options, []string{"safe", "approval", "forbidden"}) {
			return ErrInvalid
		}
	case PointPOC:
		if !sameStringSet(c.Options, []string{"validation_only", "exploit_capable", "unknown"}) {
			return ErrInvalid
		}
	case PointFingerprint:
		if len(c.Options) == 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

// state flattens a claim into the JEV request state object.
func (c Claim) state() map[string]any {
	state := map[string]any{
		"engagement": c.ProjectID,
		"context":    c.Content,
		"point":      string(c.Point),
		"task_type":  c.TaskType,
		"signature":  c.Signature,
	}
	for _, key := range []string{"target", "action"} {
		if v, ok := c.Features[key]; ok {
			state[key] = v
		}
	}
	if len(c.Features) > 0 {
		state["features"] = c.Features
	}
	return state
}

// scoreRange reads optional min/max bounds from Features, defaulting to [0,1].
func (c Claim) scoreRange() (min, max float64) {
	min, max = 0, 1
	if v, ok := toFloat(c.Features["min"]); ok {
		min = v
	}
	if v, ok := toFloat(c.Features["max"]); ok {
		max = v
	}
	if max <= min {
		max = min + 1
	}
	return min, max
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func sameStringSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(got))
	for _, v := range got {
		seen[v]++
	}
	for _, v := range want {
		seen[v]--
		if seen[v] < 0 {
			return false
		}
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

// toFloat accepts the numeric shapes that can arrive from JSON or callers.
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		var f float64
		if err := json.Unmarshal([]byte(n), &f); err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}
