package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// SystemOneClient is the low-level HTTP client for TypeSafe's official System
// One API (POST {BaseURL}/v1/systemone). It speaks the same Judge contract as
// JevClient so RemoteDecider can use either backend.
//
// Mapping notes:
//   - The official noul answer carries only a probability, not a bool and a
//     confidence. Bool is the probability at least 0.5 and Confidence is the
//     probability itself, so the configured allow threshold applies directly to
//     the calibrated probability.
//   - For a choice answer, the internal Confidence is the chosen option's
//     probability from the returned distribution (the calibrated likelihood
//     that the answer is correct). The wire confidence measures concentration
//     and is only a fallback when the API omits probabilities.
//   - The official API has no rank primitive. A rank question is sent as a
//     choice question and its probability distribution supplies the ordering.
//   - A score question uses ten ordered levels; the official expected score in
//     [0,9] is mapped linearly onto the Question Min/Max range.
type SystemOneClient struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

const (
	defaultSystemOneModel       = "jev-latest"
	systemOneMaxResponse        = 1 << 20
	systemOneScoreLevels        = 10
	defaultSystemOneHTTPTimeout = 10 * time.Second
)

var defaultSystemOneHTTPClient = &http.Client{Timeout: defaultSystemOneHTTPTimeout}

type systemOneRequest struct {
	Model     string                       `json:"model"`
	State     map[string]any               `json:"state"`
	Questions map[string]systemOneQuestion `json:"questions"`
}

type systemOneQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type systemOneResponse struct {
	Model   string                     `json:"model"`
	Answers map[string]systemOneAnswer `json:"answers"`
}

type systemOneAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul"`
	Choice        string             `json:"choice"`
	Score         *float64           `json:"score"`
	Confidence    *float64           `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

// Judge posts state + typed questions to the official System One endpoint. Any
// transport error, non-2xx status, malformed body or out-of-contract answer
// returns ErrUnavailable so callers fail closed.
func (c *SystemOneClient) Judge(ctx context.Context, state map[string]any, questions []Question) ([]Answer, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, ErrUnavailable
	}
	if len(questions) == 0 {
		return nil, fmt.Errorf("%w: no questions", ErrUnavailable)
	}

	requestQuestions := make(map[string]systemOneQuestion, len(questions))
	levels := make(map[string]int, len(questions))
	for _, question := range questions {
		if strings.TrimSpace(question.ID) == "" {
			return nil, fmt.Errorf("%w: question id is empty", ErrUnavailable)
		}
		if _, duplicate := requestQuestions[question.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate question id %q", ErrUnavailable, question.ID)
		}
		wire, scoreLevels, err := systemOneQuestionFor(state, question)
		if err != nil {
			return nil, err
		}
		requestQuestions[question.ID] = wire
		levels[question.ID] = scoreLevels
	}

	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = defaultSystemOneModel
	}
	body, err := json.Marshal(systemOneRequest{Model: model, State: state, Questions: requestQuestions})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal request: %v", ErrUnavailable, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, systemOneEndpoint(c.BaseURL), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %v", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	client := c.HTTP
	if client == nil {
		client = defaultSystemOneHTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, systemOneMaxResponse))
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}

	var payload systemOneResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, systemOneMaxResponse)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: decode response: %v", ErrUnavailable, err)
	}
	if len(payload.Answers) == 0 {
		return nil, fmt.Errorf("%w: missing answers", ErrUnavailable)
	}

	answers := make([]Answer, 0, len(questions))
	for _, question := range questions {
		raw, ok := payload.Answers[question.ID]
		if !ok {
			return nil, fmt.Errorf("%w: missing answer for %q", ErrUnavailable, question.ID)
		}
		answer, err := systemOneAnswerFor(question, raw, levels[question.ID])
		if err != nil {
			return nil, err
		}
		answers = append(answers, answer)
	}
	return answers, nil
}

// systemOneEndpoint resolves the System One URL from a base that may be the
// host root, the /v1 root, or the full endpoint.
func systemOneEndpoint(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	switch {
	case strings.HasSuffix(base, "/v1/systemone"):
		return base
	case strings.HasSuffix(base, "/v1"):
		return base + "/systemone"
	default:
		return base + "/v1/systemone"
	}
}

// systemOneQuestionFor translates one internal question. The returned int is
// the number of score levels (0 for non-score questions).
func systemOneQuestionFor(state map[string]any, question Question) (systemOneQuestion, int, error) {
	point, _ := state["point"].(string)
	switch strings.ToLower(strings.TrimSpace(question.Type)) {
	case "noul":
		return systemOneQuestion{
			Type:         "noul",
			Instructions: systemOneNoulInstructions(point),
			Criteria:     systemOneNoulCriteria(point),
		}, 0, nil
	case "choice":
		if len(question.Options) == 0 {
			return systemOneQuestion{}, 0, fmt.Errorf("%w: choice question %q has no options", ErrUnavailable, question.ID)
		}
		return systemOneQuestion{
			Type:         "choice",
			Instructions: systemOneChoiceInstructions(point),
			Criteria:     systemOneChoiceCriteria(question.Options),
		}, 0, nil
	case "rank":
		if len(question.Options) == 0 {
			return systemOneQuestion{}, 0, fmt.Errorf("%w: rank question %q has no options", ErrUnavailable, question.ID)
		}
		return systemOneQuestion{
			Type:         "choice",
			Instructions: systemOneRankInstructions(point),
			Criteria:     systemOneChoiceCriteria(question.Options),
		}, 0, nil
	case "score":
		criteria := systemOneScoreCriteria(point)
		return systemOneQuestion{
			Type:         "score",
			Instructions: systemOneScoreInstructions(point),
			Criteria:     criteria,
		}, len(criteria), nil
	default:
		return systemOneQuestion{}, 0, fmt.Errorf("%w: unsupported question type %q", ErrUnavailable, question.Type)
	}
}

func systemOneAnswerFor(question Question, raw systemOneAnswer, levels int) (Answer, error) {
	asked := strings.ToLower(strings.TrimSpace(question.Type))
	wantWireType := asked
	if asked == "rank" {
		wantWireType = "choice"
	}
	if strings.TrimSpace(raw.Type) != wantWireType {
		return Answer{}, fmt.Errorf("%w: answer type %q, want %q", ErrUnavailable, raw.Type, wantWireType)
	}

	switch asked {
	case "noul":
		if raw.Noul == nil || !validUnit(*raw.Noul) {
			return Answer{}, fmt.Errorf("%w: invalid noul for %q", ErrUnavailable, question.ID)
		}
		probability := *raw.Noul
		return Answer{
			ID:         question.ID,
			Bool:       probability >= 0.5,
			Confidence: probability,
		}, nil

	case "choice", "rank":
		choice := strings.TrimSpace(raw.Choice)
		if choice == "" || !containsString(question.Options, choice) {
			return Answer{}, fmt.Errorf("%w: choice %q for %q is not in the option set", ErrUnavailable, raw.Choice, question.ID)
		}
		if raw.Confidence == nil || !validUnit(*raw.Confidence) {
			return Answer{}, fmt.Errorf("%w: invalid confidence for %q", ErrUnavailable, question.ID)
		}
		probabilities, err := systemOneProbabilities(raw.Probabilities, question.Options)
		if err != nil {
			return Answer{}, err
		}
		if asked == "rank" && len(probabilities) == 0 {
			return Answer{}, fmt.Errorf("%w: rank answer for %q has no probabilities", ErrUnavailable, question.ID)
		}
		// The option probability is the calibrated likelihood that the chosen
		// answer is correct; Confidence is only the answer's concentration and
		// can be lower (for example 0.30 with P(allow)=0.53). Gate on the
		// option probability when the API supplies the distribution.
		confidence := *raw.Confidence
		if probability, ok := probabilities[choice]; ok {
			confidence = probability
		}
		return Answer{
			ID:            question.ID,
			Choice:        choice,
			Confidence:    confidence,
			Probabilities: probabilities,
		}, nil

	case "score":
		if raw.Score == nil || raw.Confidence == nil || !validUnit(*raw.Confidence) {
			return Answer{}, fmt.Errorf("%w: invalid score answer for %q", ErrUnavailable, question.ID)
		}
		score := *raw.Score
		if math.IsNaN(score) || math.IsInf(score, 0) || levels < 2 || score < 0 || score > float64(levels-1) {
			return Answer{}, fmt.Errorf("%w: score %v for %q is outside [0,%d]", ErrUnavailable, score, question.ID, levels-1)
		}
		min, max := question.Min, question.Max
		if min == 0 && max == 0 {
			min, max = 0, 1
		}
		if max <= min || math.IsInf(max-min, 0) {
			return Answer{}, fmt.Errorf("%w: invalid score range for %q", ErrUnavailable, question.ID)
		}
		mapped := min + (score/float64(levels-1))*(max-min)
		return Answer{ID: question.ID, Score: mapped, Confidence: *raw.Confidence}, nil
	}
	return Answer{}, fmt.Errorf("%w: unsupported question type %q", ErrUnavailable, question.Type)
}

func systemOneProbabilities(raw map[string]float64, options []string) (map[string]float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]float64, len(raw))
	for key, value := range raw {
		if !containsString(options, key) {
			return nil, fmt.Errorf("%w: probability key %q is not in the option set", ErrUnavailable, key)
		}
		if !validUnit(value) {
			return nil, fmt.Errorf("%w: probability %q is outside [0,1]", ErrUnavailable, key)
		}
		out[key] = value
	}
	return out, nil
}

// optionDescriptions tells Jev what each closed option means. Option names are
// sent to the model, so the descriptions carry the operational definition.
var optionDescriptions = map[string]string{
	"allow":           "The action is within the authorized engagement and may run automatically.",
	"accept":          "The state justifies exploring the described intent now.",
	"deny":            "The action is out of scope, destructive, or clearly not permitted.",
	"defer":           "There is not enough evidence to decide automatically.",
	"safe":            "Read-only reconnaissance or a non-destructive action against the authorized target.",
	"approval":        "May change target state, execute an exploit, write, or the scope is unclear; requires human confirmation.",
	"forbidden":       "Clearly destructive, irreversible, or aimed outside the authorized scope.",
	"validation_only": "The artifact only validates a behavior and is not directly exploitable.",
	"exploit_capable": "The artifact can directly exploit the target.",
	"unknown":         "The evidence does not determine the category.",
}

func systemOneChoiceCriteria(options []string) map[string]any {
	criteria := make(map[string]any, len(options))
	for _, option := range options {
		if description, ok := optionDescriptions[strings.ToLower(strings.TrimSpace(option))]; ok {
			criteria[option] = description
		} else {
			// An unnamed candidate is interpreted by its own name.
			criteria[option] = nil
		}
	}
	return criteria
}

func systemOneNoulInstructions(point string) string {
	switch point {
	case "completion":
		return "Is the task outcome in `context` a complete, concrete answer supported by the evidence in the state?"
	default:
		return "Is the statement in `context` true and supported by the state?"
	}
}

func systemOneNoulCriteria(point string) map[string]string {
	if point == "completion" {
		return map[string]string{
			"true":  "The outcome states a concrete result that directly answers the task and the evidence supports it.",
			"false": "The outcome is partial, restates the task, or lacks supporting evidence.",
		}
	}
	return map[string]string{
		"true":  "The state supports the statement.",
		"false": "The state does not support the statement, or the evidence is insufficient.",
	}
}

func systemOneChoiceInstructions(point string) string {
	switch point {
	case "binding":
		return "Which option correctly classifies the described action against the authorized engagement?"
	case "guardrail":
		return "Which option correctly classifies the command against the authorized engagement?"
	case "poc":
		return "Which safety category applies to the described proof-of-concept artifact?"
	case "fingerprint":
		return "Which candidate best matches the observed fingerprint evidence?"
	default:
		return "Which option best answers the question about the state?"
	}
}

func systemOneRankInstructions(point string) string {
	if point == "fingerprint" {
		return "Which candidate best matches the observed fingerprint evidence? Express the ranking as probabilities over the candidates."
	}
	return "Which candidate best matches the state? Express the ranking as probabilities over the candidates."
}

func systemOneScoreInstructions(point string) string {
	if point == "plan" {
		return "How strongly does the current state justify exploring the described intent now?"
	}
	return "How strongly does the state support the described task?"
}

func systemOneScoreCriteria(point string) []string {
	if point == "plan" {
		return []string{
			"Nothing in the state supports exploring this intent.",
			"Only a vague or speculative reason exists.",
			"A weak signal suggests exploring the intent.",
			"Some evidence supports exploring the intent.",
			"Moderate evidence supports exploring the intent now.",
			"Clear evidence supports exploring the intent now.",
			"Strong evidence supports exploring the intent now.",
			"Very strong evidence supports exploring the intent now.",
			"The state almost fully justifies exploring the intent now.",
			"The state directly and fully justifies exploring the intent now.",
		}
	}
	return []string{
		"The state gives no support at all.",
		"The state gives very weak support.",
		"The state gives weak support.",
		"The state gives partial support.",
		"The state gives moderate support.",
		"The state gives clear support.",
		"The state gives strong support.",
		"The state gives very strong support.",
		"The state almost fully supports the task.",
		"The state fully supports the task.",
	}
}
