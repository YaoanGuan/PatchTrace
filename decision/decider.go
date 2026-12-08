package decision

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

var (
	// ErrInvalid is returned when a claim does not satisfy the closed contract.
	ErrInvalid = errors.New("decision: invalid claim")
	// ErrUnavailable is returned when the JEV service fails, times out, or
	// returns a malformed response. Callers must fail closed to review.
	ErrUnavailable = errors.New("decision: unavailable")
)

// Decider judges a Claim and returns a typed Result.
type Decider interface {
	Judge(ctx context.Context, claim Claim) (Result, error)
}

// JudgeClient is the wire-level judge contract shared by the local JEV bridge
// client and the official TypeSafe System One client.
type JudgeClient interface {
	Judge(ctx context.Context, state map[string]any, questions []Question) ([]Answer, error)
}

// RemoteDecider is the production decider. It translates a Claim into a JEV
// state + question request and normalizes the answer.
type RemoteDecider struct {
	Client JudgeClient
}

// Judge implements Decider.
func (d RemoteDecider) Judge(ctx context.Context, claim Claim) (Result, error) {
	if err := claim.Validate(); err != nil {
		return Result{}, err
	}
	if d.Client == nil {
		return Result{}, ErrUnavailable
	}

	judgment := claim.Judgment()
	question := Question{
		ID:   string(claim.Point),
		Type: questionType(judgment),
	}
	if judgment == JudgeChoice || judgment == JudgeRank {
		question.Options = claim.Options
	}
	if judgment == JudgeScore {
		question.Min, question.Max = claim.scoreRange()
	}

	start := time.Now()
	answers, err := d.Client.Judge(ctx, claim.state(), []Question{question})
	if err != nil {
		return Result{}, err
	}
	latency := time.Since(start).Milliseconds()

	answer, ok := findAnswer(answers, question.ID)
	if !ok {
		return Result{}, ErrUnavailable
	}

	result, err := resultFromAnswer(claim, judgment, answer)
	if err != nil {
		return Result{}, err
	}
	result.Model = "jev"
	result.LatencyMS = latency
	return result, nil
}

func questionType(j Judgment) string {
	switch j {
	case JudgeBool:
		return "noul"
	case JudgeRank:
		return "rank"
	case JudgeScore:
		return "score"
	default:
		return "choice"
	}
}

func findAnswer(answers []Answer, id string) (Answer, bool) {
	for _, answer := range answers {
		if answer.ID == id {
			return answer, true
		}
	}
	return Answer{}, false
}

func resultFromAnswer(claim Claim, judgment Judgment, answer Answer) (Result, error) {
	if !validUnit(answer.Confidence) {
		return Result{}, ErrUnavailable
	}

	switch judgment {
	case JudgeBool:
		// A noul answer must not smuggle a choice: Policy switches on a
		// non-empty Choice first, so a contradictory choice could otherwise
		// turn bool=false into an allow.
		if strings.TrimSpace(answer.Choice) != "" {
			return Result{}, ErrUnavailable
		}
		return Result{
			Bool:       answer.Bool,
			Confidence: answer.Confidence,
		}, nil

	case JudgeChoice:
		// Never fabricate a choice from the probability ordering. An answer
		// without an explicit, in-contract choice is unavailable.
		if len(claim.Options) == 0 {
			return Result{}, ErrUnavailable
		}
		choice := strings.TrimSpace(answer.Choice)
		if choice == "" || !containsString(claim.Options, choice) {
			return Result{}, ErrUnavailable
		}
		rank, probabilities := normalizeProbabilities(answer.Probabilities, claim.Options)
		if len(answer.Probabilities) > 0 && !hasPositive(probabilities) {
			return Result{}, ErrUnavailable
		}
		return Result{
			Choice:        choice,
			Rank:          rank,
			Probabilities: probabilities,
			Confidence:    answer.Confidence,
		}, nil

	case JudgeRank:
		if len(claim.Options) == 0 || len(answer.Probabilities) == 0 {
			return Result{}, ErrUnavailable
		}
		rank, probabilities := normalizeProbabilities(answer.Probabilities, claim.Options)
		if len(rank) == 0 {
			return Result{}, ErrUnavailable
		}
		top := rank[0]
		if probabilities[top] <= 0 || !containsString(claim.Options, top) {
			return Result{}, ErrUnavailable
		}
		return Result{
			Choice:        top,
			Rank:          rank,
			Probabilities: probabilities,
			Confidence:    answer.Confidence,
		}, nil

	case JudgeScore:
		if math.IsNaN(answer.Score) || math.IsInf(answer.Score, 0) {
			return Result{}, ErrUnavailable
		}
		min, max := claim.scoreRange()
		if answer.Score < min || answer.Score > max {
			return Result{}, ErrUnavailable
		}
		result := Result{
			Score:      answer.Score,
			Scored:     true,
			Confidence: answer.Confidence,
		}
		if claim.Point == PointPlan {
			result.Choice = planChoice(claim.Options, answer.Score, deferBelow(claim))
		}
		return result, nil
	}
	return Result{}, ErrInvalid
}

func validUnit(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

func hasPositive(probabilities map[string]float64) bool {
	for _, value := range probabilities {
		if value > 0 {
			return true
		}
	}
	return false
}

// planChoice maps a planner score to a routing choice. Low scores defer back to
// Reason; otherwise the first non-defer option is selected.
func planChoice(options []string, score, deferBelow float64) string {
	if score < deferBelow {
		return "defer"
	}
	for _, option := range options {
		if option != "defer" {
			return option
		}
	}
	return "defer"
}

func deferBelow(claim Claim) float64 {
	if v, ok := toFloat(claim.Features["defer_below"]); ok {
		return v
	}
	return 0.5
}
