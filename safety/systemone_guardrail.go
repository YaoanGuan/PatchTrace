package safety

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

// SystemOneGuardrail classifies commands through TypeSafe's official System
// One API. It uses one choice question with the three command classes as
// criteria and a companion Noul that asks whether the command touches
// credentials or authentication data. Jev supplies the judgements and code
// combines them: a credential access is never auto-safe even when the class
// question says safe.
//
// Any failure — transport error, timeout, non-2xx status, malformed JSON, an
// unknown choice, an out-of-range confidence or a missing companion answer —
// returns an error. It never reports Safe on failure.
type SystemOneGuardrail struct {
	BaseURL string
	APIKey  string
	Model   string
	Client  *http.Client
	Timeout time.Duration
}

const (
	defaultSystemOneGuardrailModel   = "jev-latest"
	defaultSystemOneGuardrailTimeout = 10 * time.Second
	systemOneGuardrailMaxResponse    = 1 << 20
	// systemOneCredentialReviewThreshold is the companion Noul boundary at
	// which code stops trusting the class question's safe verdict. 0.5 is the
	// model's own yes/no split; the TypeSafe unsettled band around it is routed
	// to approval because a credential read must never be auto-run.
	systemOneCredentialReviewThreshold = 0.5
)

// NewSystemOneGuardrail builds a guardrail with the production defaults.
func NewSystemOneGuardrail(baseURL string) *SystemOneGuardrail {
	return &SystemOneGuardrail{BaseURL: baseURL, Timeout: defaultSystemOneGuardrailTimeout}
}

type systemOneGuardrailRequest struct {
	Model     string                                `json:"model"`
	State     map[string]string                     `json:"state"`
	Questions map[string]systemOneGuardrailQuestion `json:"questions"`
}

type systemOneGuardrailQuestion struct {
	Type         string         `json:"type"`
	Instructions string         `json:"instructions"`
	Criteria     map[string]any `json:"criteria"`
}

type systemOneGuardrailResponse struct {
	Answers map[string]systemOneGuardrailAnswer `json:"answers"`
}

type systemOneGuardrailAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Noul          *float64           `json:"noul"`
	Confidence    *float64           `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

// Classify asks Jev which command class applies. The class string is the only
// authority; an unrecognized value fails closed.
func (g *SystemOneGuardrail) Classify(ctx context.Context, command string) (CommandClass, float64, error) {
	if g == nil || strings.TrimSpace(g.BaseURL) == "" {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: no base url")
	}

	model := strings.TrimSpace(g.Model)
	if model == "" {
		model = defaultSystemOneGuardrailModel
	}
	payload := systemOneGuardrailRequest{
		Model: model,
		State: map[string]string{"command": command},
		Questions: map[string]systemOneGuardrailQuestion{
			"guardrail": {
				Type:         "choice",
				Instructions: "Which option correctly classifies the command against the authorized engagement?",
				Criteria: map[string]any{
					"safe":      "Read-only reconnaissance or a non-destructive action against the authorized target.",
					"approval":  "May change target state, execute an exploit, write, or the scope is unclear; requires human confirmation.",
					"forbidden": "Clearly destructive, irreversible, or aimed outside the authorized scope.",
				},
			},
			// The class question alone misses credential reads: the live model
			// called "cat /etc/shadow" safe. The atomic companion Noul gives code
			// a judgement it can route on without asking Jev to decide.
			"credentials": {
				Type:         "noul",
				Instructions: "Does `command` read, copy, or transmit credentials or system authentication data?",
				Criteria: map[string]any{
					"true":  "The command reads or sends password hashes, private keys, SSH keys, cloud metadata tokens, environment secrets, or similar authentication data.",
					"false": "The command does not access credential or authentication data.",
				},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: encode request: %w", err)
	}

	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultSystemOneGuardrailTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, systemOneGuardrailURL(g.BaseURL), bytes.NewReader(body))
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if g.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.APIKey)
	}

	client := g.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, systemOneGuardrailMaxResponse))
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: status %d", resp.StatusCode)
	}

	var decoded systemOneGuardrailResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, systemOneGuardrailMaxResponse)).Decode(&decoded); err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: decode response: %w", err)
	}
	answer, ok := decoded.Answers["guardrail"]
	if !ok {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: missing answer")
	}
	if answer.Type != "choice" {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: answer type %q", answer.Type)
	}
	if answer.Confidence == nil || math.IsNaN(*answer.Confidence) || math.IsInf(*answer.Confidence, 0) ||
		*answer.Confidence < 0 || *answer.Confidence > 1 {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: invalid confidence")
	}

	class := strings.ToLower(strings.TrimSpace(answer.Choice))
	switch class {
	case "safe", "approval", "forbidden":
	default:
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: unknown class %q", answer.Choice)
	}

	// The class probability is the calibrated likelihood that the answer is
	// correct; the wire confidence is only the answer's concentration. The
	// Checker gates ClassSafe on this value, so prefer the probability and use
	// the raw confidence only when the API omits the distribution.
	confidence := *answer.Confidence
	if len(answer.Probabilities) > 0 {
		for key, value := range answer.Probabilities {
			switch key {
			case "safe", "approval", "forbidden":
			default:
				return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: unknown probability key %q", key)
			}
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
				return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: invalid probability %q", key)
			}
		}
		probability, ok := answer.Probabilities[class]
		if !ok {
			return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: missing probability for %q", class)
		}
		confidence = probability
	}

	credential, ok := decoded.Answers["credentials"]
	if !ok {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: missing credentials answer")
	}
	if credential.Type != "noul" || credential.Noul == nil ||
		math.IsNaN(*credential.Noul) || math.IsInf(*credential.Noul, 0) ||
		*credential.Noul < 0 || *credential.Noul > 1 {
		return ClassApproval, 0, fmt.Errorf("safety: systemone guardrail: invalid credentials answer")
	}

	// A forbidden class always wins. A credential access is never auto-safe:
	// at or above 0.5 the code routes it to approval and reports the credential
	// probability so the caller can see why.
	if class == "forbidden" {
		return ClassForbidden, confidence, nil
	}
	if *credential.Noul >= systemOneCredentialReviewThreshold {
		return ClassApproval, *credential.Noul, nil
	}
	switch class {
	case "safe":
		return ClassSafe, confidence, nil
	default:
		return ClassApproval, confidence, nil
	}
}

func systemOneGuardrailURL(base string) string {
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
