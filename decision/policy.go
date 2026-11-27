package decision

import "strings"

// Verdict is the only output of the decision layer.
type Verdict string

const (
	// VerdictAllow approves the action automatically.
	VerdictAllow Verdict = "allow"
	// VerdictReview routes the action to a human.
	VerdictReview Verdict = "review"
	// VerdictDeny rejects the action outright.
	VerdictDeny Verdict = "deny"
)

// Default thresholds from the v3 contract.
const (
	defaultAllowThreshold  = 0.9
	defaultReviewThreshold = 0.8
)

// Policy maps a Result onto allow/review/deny. The zero value uses the
// production defaults: allow >= 0.9, review >= 0.8.
type Policy struct {
	AllowThreshold  float64
	ReviewThreshold float64
}

func (p Policy) thresholds() (allow, review float64) {
	allow, review = p.AllowThreshold, p.ReviewThreshold
	if allow <= 0 {
		allow = defaultAllowThreshold
	}
	if review <= 0 {
		review = defaultReviewThreshold
	}
	return allow, review
}

// Decide is the generic routing policy. deny/forbidden always reject;
// accept/allow/safe may allow only at or above the allow threshold; defer,
// approval and unknown are always review. A noul result may allow only when
// Bool is true at or above the allow threshold, so Bool=false can never allow.
func (p Policy) Decide(r Result) Verdict {
	allow, _ := p.thresholds()
	choice := strings.ToLower(strings.TrimSpace(r.Choice))

	switch choice {
	case "deny", "forbidden":
		return VerdictDeny
	case "accept", "allow", "safe":
		if r.Confidence >= allow {
			return VerdictAllow
		}
		return VerdictReview
	case "defer", "approval", "unknown":
		return VerdictReview
	case "":
		// noul judgment: only an explicit true may allow; false fails closed.
		if r.Bool && r.Confidence >= allow {
			return VerdictAllow
		}
		return VerdictReview
	default:
		// An unrecognized label is not trustworthy; fail closed.
		return VerdictReview
	}
}

// DecideGuardrail is the command-guardrail variant. forbidden always denies;
// a confident explicit false denies; safe labels use the generic thresholds.
func (p Policy) DecideGuardrail(r Result) Verdict {
	_, review := p.thresholds()
	if strings.ToLower(strings.TrimSpace(r.Choice)) == "forbidden" {
		return VerdictDeny
	}
	if !r.Bool && strings.TrimSpace(r.Choice) == "" && r.Confidence >= review {
		return VerdictDeny
	}
	return p.Decide(r)
}
