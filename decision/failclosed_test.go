package decision

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// judgeBody runs a claim against a one-shot JEV stub returning body.
func judgeBody(t *testing.T, claim Claim, body string) (Result, error) {
	t.Helper()
	d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
		decodeJudgeRequest(t, r)
		writeJSON(t, w, body)
	})
	return d.Judge(context.Background(), claim)
}

func assertUnavailable(t *testing.T, res Result, err error) {
	t.Helper()
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if got := (Policy{}).Decide(res); got == VerdictAllow {
		t.Fatal("unavailable/fail-closed answer must never become allow")
	}
}

// TestJudgeBoolContradictoryChoice pins Critical 1: a noul answer carrying a
// choice must not let bool=false reach Policy's choice-first switch.
func TestJudgeBoolContradictoryChoice(t *testing.T) {
	claim := testClaim(PointCompletion, []string{"complete", "defer"})
	bodies := []string{
		`{"results":[{"id":"completion","bool":false,"choice":"accept","confidence":0.95}]}`,
		`{"results":[{"id":"completion","bool":false,"choice":"deny","confidence":0.95}]}`,
		`{"results":[{"id":"completion","bool":true,"choice":"deny","confidence":0.95}]}`,
	}
	for _, body := range bodies {
		res, err := judgeBody(t, claim, body)
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("body %s: err = %v, want ErrUnavailable", body, err)
		}
		if got := (Policy{}).Decide(res); got == VerdictAllow && !res.Bool {
			t.Errorf("body %s: bool=false became %q", body, got)
		}
	}
}

// TestJudgeChoiceRequiresExplicitChoice pins Critical 2 for choice answers.
func TestJudgeChoiceRequiresExplicitChoice(t *testing.T) {
	claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
	bodies := []string{
		`{"results":[{"id":"binding","confidence":0.99}]}`,
		`{"results":[{"id":"binding","confidence":0.99,"probabilities":{"accept":0,"defer":0,"deny":0}}]}`,
		`{"results":[{"id":"binding","choice":"exploit","confidence":0.99,"probabilities":{"exploit":0.99}}]}`,
	}
	for _, body := range bodies {
		res, err := judgeBody(t, claim, body)
		assertUnavailable(t, res, err)
	}
}

// TestJudgeRankRequiresPositiveCandidate pins Critical 2 for rank answers.
func TestJudgeRankRequiresPositiveCandidate(t *testing.T) {
	claim := testClaim(PointFingerprint, []string{"nginx 1.18", "openssl 3.0", "apache 2.4"})
	claim.TaskType = "fingerprint"
	bodies := []string{
		`{"results":[{"id":"fingerprint","confidence":0.8,"probabilities":{"nginx 1.18":0,"openssl 3.0":0,"apache 2.4":0}}]}`,
		`{"results":[{"id":"fingerprint","confidence":0.8,"probabilities":{"unknown 9.9":0.9,"nginx 1.18":0.1}}]}`,
		`{"results":[{"id":"fingerprint","confidence":0.8,"probabilities":{}}]}`,
	}
	for _, body := range bodies {
		res, err := judgeBody(t, claim, body)
		assertUnavailable(t, res, err)
	}
}

// TestJudgeRejectsOutOfRangeConfidence pins Important 4.
func TestJudgeRejectsOutOfRangeConfidence(t *testing.T) {
	claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
	bodies := []string{
		`{"results":[{"id":"binding","choice":"accept","confidence":1.5}]}`,
		`{"results":[{"id":"binding","choice":"accept","confidence":-0.1}]}`,
	}
	for _, body := range bodies {
		res, err := judgeBody(t, claim, body)
		assertUnavailable(t, res, err)
	}

	boolClaim := testClaim(PointCompletion, []string{"complete", "defer"})
	boolBody := `{"results":[{"id":"completion","bool":true,"confidence":1.2}]}`
	res, err := judgeBody(t, boolClaim, boolBody)
	assertUnavailable(t, res, err)
}

// TestJudgePlanRejectsOutOfRangeScore pins Important 4 for plan scores.
func TestJudgePlanRejectsOutOfRangeScore(t *testing.T) {
	claim := testClaim(PointPlan, []string{"accept", "defer"})
	bodies := []string{
		`{"results":[{"id":"plan","score":1.5,"confidence":0.9}]}`,
		`{"results":[{"id":"plan","score":-0.2,"confidence":0.9}]}`,
	}
	for _, body := range bodies {
		res, err := judgeBody(t, claim, body)
		assertUnavailable(t, res, err)
	}
}

// TestJudgeIgnoresJudgmentOverride pins Important 3: Features must not move a
// point off its required judgment/option set.
func TestJudgeIgnoresJudgmentOverride(t *testing.T) {
	claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
	claim.Features["judgment"] = "bool"

	d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
		req := decodeJudgeRequest(t, r)
		if len(req.Questions) != 1 {
			t.Errorf("questions = %d, want 1", len(req.Questions))
			return
		}
		if req.Questions[0].Type != "choice" {
			t.Errorf("question type = %q, want choice; Features must not override the point", req.Questions[0].Type)
		}
		if len(req.Questions[0].Options) != 3 {
			t.Errorf("options = %v, want the binding option set", req.Questions[0].Options)
		}
		writeJSON(t, w, `{"results":[{"id":"binding","choice":"accept","confidence":0.95}]}`)
	})

	res, err := d.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if res.Choice != "accept" {
		t.Errorf("Choice = %q, want accept", res.Choice)
	}
}

// TestClaimOptionSetValidation pins the POC option-set and fingerprint
// empty-options rejections (Important 5).
func TestClaimOptionSetValidation(t *testing.T) {
	h := HeuristicDecider{}
	cases := []struct {
		name  string
		claim Claim
	}{
		{
			name: "poc missing unknown",
			claim: func() Claim {
				c := testClaim(PointPOC, []string{"validation_only", "exploit_capable"})
				c.TaskType = "poc"
				return c
			}(),
		},
		{
			name: "poc with defer",
			claim: func() Claim {
				c := testClaim(PointPOC, []string{"validation_only", "exploit_capable", "unknown", "defer"})
				c.TaskType = "poc"
				return c
			}(),
		},
		{
			name: "fingerprint empty options",
			claim: func() Claim {
				c := testClaim(PointFingerprint, nil)
				c.TaskType = "fingerprint"
				return c
			}(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := h.Judge(context.Background(), tc.claim); !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}

	validPOC := testClaim(PointPOC, []string{"validation_only", "exploit_capable", "unknown"})
	validPOC.TaskType = "poc"
	if _, err := h.Judge(context.Background(), validPOC); err != nil {
		t.Errorf("valid POC claim rejected: %v", err)
	}
}

// TestJevDefaultTimeout pins the documented 1s default timeout path.
func TestJevDefaultTimeout(t *testing.T) {
	if defaultHTTPClient.Timeout != time.Second {
		t.Fatalf("default HTTP timeout = %v, want 1s", defaultHTTPClient.Timeout)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	client := &JevClient{BaseURL: srv.URL} // HTTP nil -> default client
	start := time.Now()
	_, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, []Question{{ID: "scope", Type: "noul"}})
	elapsed := time.Since(start)

	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if elapsed < 800*time.Millisecond {
		t.Errorf("returned after %v, default timeout did not engage", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Errorf("returned after %v, default timeout was not bounded", elapsed)
	}
}
