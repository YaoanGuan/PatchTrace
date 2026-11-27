package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Question is one typed question in a JEV request.
type Question struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
}

// Answer is one typed answer in a JEV response.
type Answer struct {
	ID            string             `json:"id"`
	Choice        string             `json:"choice,omitempty"`
	Bool          bool               `json:"bool,omitempty"`
	Score         float64            `json:"score,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

// JevClient is the low-level HTTP client for the remote JEV/Facader service.
// When HTTP is nil a client with the default 1s timeout is used.
type JevClient struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

var defaultHTTPClient = &http.Client{Timeout: time.Second}

type judgePayload struct {
	State     map[string]any `json:"state"`
	Questions []Question     `json:"questions"`
}

type judgeResponse struct {
	Results []Answer `json:"results"`
}

// Judge posts state + questions to POST {BaseURL}/v1/judge. Any transport
// error, non-2xx status, or malformed body returns ErrUnavailable so callers
// fail closed.
func (c *JevClient) Judge(ctx context.Context, state map[string]any, questions []Question) ([]Answer, error) {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return nil, ErrUnavailable
	}

	body, err := json.Marshal(judgePayload{State: state, Questions: questions})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal request: %v", ErrUnavailable, err)
	}

	url := strings.TrimRight(c.BaseURL, "/") + "/v1/judge"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %v", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	client := c.HTTP
	if client == nil {
		client = defaultHTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}

	var payload judgeResponse
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: decode response: %v", ErrUnavailable, err)
	}
	if payload.Results == nil {
		return nil, fmt.Errorf("%w: missing results", ErrUnavailable)
	}
	return payload.Results, nil
}
