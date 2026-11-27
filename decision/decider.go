package decision

import (
	"context"
	"errors"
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

// RemoteDecider is the production decider. It translates a Claim into a JEV
// state + question request and normalizes the answer.
type RemoteDecider struct {
	Client *JevClient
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
	switch judgment {
	case JudgeBool:
		return Result{
			Bool:       answer.Bool,
			Choice:     answer.Choice,
			Confidence: answer.Confidence,
		}, nil

	case JudgeChoice:
		rank, probabilities := normalizeProbabilities(answer.Probabilities, claim.Options)
		choice := answer.Choice
		if choice == "" && len(rank) > 0 {
			choice = rank[0]
		}
		if choice == "" {
			return Result{}, ErrUnavailable
		}
		if len(claim.Options) > 0 && !containsString(claim.Options, choice) {
			return Result{}, ErrUnavailable
		}
		return Result{
			Choice:        choice,
			Rank:          rank,
			Probabilities: probabilities,
			Confidence:    answer.Confidence,
		}, nil

	case JudgeRank:
		if len(answer.Probabilities) == 0 {
			return Result{}, ErrUnavailable
		}
		rank, probabilities := normalizeProbabilities(answer.Probabilities, claim.Options)
		if len(rank) == 0 {
			return Result{}, ErrUnavailable
		}
		return Result{
			Choice:        rank[0],
			Rank:          rank,
			Probabilities: probabilities,
			Confidence:    answer.Confidence,
		}, nil

	case JudgeScore:
		result := Result{
			Score:      answer.Score,
			Confidence: answer.Confidence,
		}
		if claim.Point == PointPlan {
			result.Choice = planChoice(claim.Options, answer.Score, deferBelow(claim))
		}
		return result, nil
	}
	return Result{}, ErrInvalid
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
