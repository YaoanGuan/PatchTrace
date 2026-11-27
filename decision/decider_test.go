package decision

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// recordedRequest is the wire shape the decider sends to a JEV service.
type recordedRequest struct {
	State     map[string]any `json:"state"`
	Questions []Question     `json:"questions"`
}

// decodeJudgeRequest reads the request body and performs the transport-level
// assertions shared by every decider test.
func decodeJudgeRequest(t *testing.T, r *http.Request) recordedRequest {
	t.Helper()
	if r.Method != http.MethodPost {
		t.Errorf("method = %s, want POST", r.Method)
	}
	if r.URL.Path != "/v1/judge" {
		t.Errorf("path = %s, want /v1/judge", r.URL.Path)
	}
	var req recordedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return req
}

func writeJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if _, err := io.WriteString(w, body); err != nil {
		t.Errorf("write response: %v", err)
	}
}

func newTestDecider(t *testing.T, handler http.HandlerFunc) RemoteDecider {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return RemoteDecider{Client: &JevClient{BaseURL: srv.URL}}
}

func testClaim(point Point, options []string) Claim {
	return Claim{
		ID:        "claim-1",
		ProjectID: "proj-1",
		TaskType:  "reason",
		Signature: "sig-1",
		Content:   "decide the next step",
		Point:     point,
		Options:   options,
		Features:  map[string]any{},
	}
}

func almostEqual(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

func TestJudgeBool(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantBool   bool
		wantConfid float64
	}{
		{
			name:       "true",
			body:       `{"results":[{"id":"completion","bool":true,"confidence":0.97}]}`,
			wantBool:   true,
			wantConfid: 0.97,
		},
		{
			name:       "false",
			body:       `{"results":[{"id":"completion","bool":false,"confidence":0.55}]}`,
			wantBool:   false,
			wantConfid: 0.55,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
				req := decodeJudgeRequest(t, r)
				if len(req.Questions) != 1 {
					t.Errorf("questions = %d, want 1", len(req.Questions))
					return
				}
				if req.Questions[0].Type != "noul" {
					t.Errorf("question type = %q, want noul", req.Questions[0].Type)
				}
				if len(req.Questions[0].Options) != 0 {
					t.Errorf("noul question must not carry options, got %v", req.Questions[0].Options)
				}
				writeJSON(t, w, tc.body)
			})

			claim := testClaim(PointCompletion, []string{"complete", "defer"})
			res, err := d.Judge(context.Background(), claim)
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if res.Bool != tc.wantBool {
				t.Errorf("Bool = %v, want %v", res.Bool, tc.wantBool)
			}
			if !almostEqual(res.Confidence, tc.wantConfid) {
				t.Errorf("Confidence = %v, want %v", res.Confidence, tc.wantConfid)
			}
			if res.Model == "" {
				t.Error("Model must be recorded for auditability")
			}
		})
	}
}

func TestJudgeChoice(t *testing.T) {
	d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
		req := decodeJudgeRequest(t, r)
		if len(req.Questions) != 1 {
			t.Errorf("questions = %d, want 1", len(req.Questions))
			return
		}
		q := req.Questions[0]
		if q.Type != "choice" {
			t.Errorf("question type = %q, want choice", q.Type)
		}
		if !reflect.DeepEqual(q.Options, []string{"accept", "defer", "deny"}) {
			t.Errorf("options = %v, want accept/defer/deny", q.Options)
		}
		if got := req.State["engagement"]; got != "proj-1" {
			t.Errorf("state.engagement = %v, want proj-1", got)
		}
		if got := req.State["context"]; got != "decide the next step" {
			t.Errorf("state.context = %v, want claim content", got)
		}
		if got := req.State["point"]; got != "binding" {
			t.Errorf("state.point = %v, want binding", got)
		}
		writeJSON(t, w, `{"results":[{"id":"binding","choice":"defer","confidence":0.91,"probabilities":{"accept":0.2,"defer":0.7,"deny":0.1}}]}`)
	})

	claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
	res, err := d.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if res.Choice != "defer" {
		t.Errorf("Choice = %q, want defer", res.Choice)
	}
	if !almostEqual(res.Confidence, 0.91) {
		t.Errorf("Confidence = %v, want 0.91", res.Confidence)
	}
	if !almostEqual(res.Probabilities["defer"], 0.7) {
		t.Errorf("P(defer) = %v, want 0.7", res.Probabilities["defer"])
	}
	if len(res.Rank) != 3 || res.Rank[0] != "defer" {
		t.Errorf("Rank = %v, want defer first over 3 options", res.Rank)
	}
}

func TestJudgeRank(t *testing.T) {
	options := []string{"nginx 1.18", "openssl 3.0", "apache 2.4"}
	d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
		req := decodeJudgeRequest(t, r)
		if len(req.Questions) != 1 {
			t.Errorf("questions = %d, want 1", len(req.Questions))
			return
		}
		q := req.Questions[0]
		if q.Type != "rank" {
			t.Errorf("question type = %q, want rank", q.Type)
		}
		if !reflect.DeepEqual(q.Options, options) {
			t.Errorf("options = %v, want %v", q.Options, options)
		}
		writeJSON(t, w, `{"results":[{"id":"fingerprint","confidence":0.82,"probabilities":{"openssl 3.0":0.6,"nginx 1.18":0.3,"apache 2.4":0.1}}]}`)
	})

	claim := testClaim(PointFingerprint, options)
	claim.TaskType = "fingerprint"
	res, err := d.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	wantRank := []string{"openssl 3.0", "nginx 1.18", "apache 2.4"}
	if !reflect.DeepEqual(res.Rank, wantRank) {
		t.Errorf("Rank = %v, want %v", res.Rank, wantRank)
	}
	if res.Choice != "openssl 3.0" {
		t.Errorf("Choice = %q, want openssl 3.0", res.Choice)
	}
	if !almostEqual(res.Probabilities["openssl 3.0"], 0.6) {
		t.Errorf("P(openssl 3.0) = %v, want 0.6", res.Probabilities["openssl 3.0"])
	}
}

func TestJudgeScore(t *testing.T) {
	d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
		req := decodeJudgeRequest(t, r)
		if len(req.Questions) != 1 {
			t.Errorf("questions = %d, want 1", len(req.Questions))
			return
		}
		q := req.Questions[0]
		if q.Type != "score" {
			t.Errorf("question type = %q, want score", q.Type)
		}
		if !almostEqual(q.Min, 0) || !almostEqual(q.Max, 1) {
			t.Errorf("range = [%v,%v], want [0,1]", q.Min, q.Max)
		}
		writeJSON(t, w, `{"results":[{"id":"plan","score":0.42,"confidence":0.88}]}`)
	})

	claim := testClaim(PointPlan, []string{"accept", "defer"})
	claim.Features["min"] = 0.0
	claim.Features["max"] = 1.0
	res, err := d.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !almostEqual(res.Score, 0.42) {
		t.Errorf("Score = %v, want 0.42", res.Score)
	}
	if !almostEqual(res.Confidence, 0.88) {
		t.Errorf("Confidence = %v, want 0.88", res.Confidence)
	}
}

func TestJudgeBindingReturnsAcceptOrDefer(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "accept",
			body: `{"results":[{"id":"binding","choice":"accept","confidence":0.94,"probabilities":{"accept":0.94,"defer":0.04,"deny":0.02}}]}`,
			want: "accept",
		},
		{
			name: "defer",
			body: `{"results":[{"id":"binding","choice":"defer","confidence":0.61,"probabilities":{"accept":0.2,"defer":0.61,"deny":0.19}}]}`,
			want: "defer",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
				decodeJudgeRequest(t, r)
				writeJSON(t, w, tc.body)
			})
			claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
			res, err := d.Judge(context.Background(), claim)
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if res.Choice != tc.want {
				t.Errorf("Choice = %q, want %q", res.Choice, tc.want)
			}
			if res.Choice != "accept" && res.Choice != "defer" {
				t.Errorf("binding verdict = %q, must be accept or defer", res.Choice)
			}
		})
	}
}

func TestJudgeCompletionStopsOnGrounded(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantBool bool
		want     Verdict
	}{
		{
			name:     "grounded",
			body:     `{"results":[{"id":"completion","bool":true,"confidence":0.96}]}`,
			wantBool: true,
			want:     VerdictAllow,
		},
		{
			name:     "not grounded",
			body:     `{"results":[{"id":"completion","bool":false,"confidence":0.96}]}`,
			wantBool: false,
			want:     VerdictReview,
		},
	}

	p := Policy{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
				req := decodeJudgeRequest(t, r)
				if len(req.Questions) != 1 || req.Questions[0].Type != "noul" {
					t.Errorf("completion must ask a noul question, got %+v", req.Questions)
					return
				}
				writeJSON(t, w, tc.body)
			})
			claim := testClaim(PointCompletion, []string{"complete", "defer"})
			res, err := d.Judge(context.Background(), claim)
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if res.Bool != tc.wantBool {
				t.Errorf("Bool = %v, want %v", res.Bool, tc.wantBool)
			}
			if got := p.Decide(res); got != tc.want {
				t.Errorf("Policy.Decide = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestJudgePlanDefersLowScore(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantChoice string
		want       Verdict
	}{
		{
			name:       "low score defers",
			body:       `{"results":[{"id":"plan","score":0.2,"confidence":0.9}]}`,
			wantChoice: "defer",
			want:       VerdictReview,
		},
		{
			name:       "high score proceeds",
			body:       `{"results":[{"id":"plan","score":0.95,"confidence":0.9}]}`,
			wantChoice: "accept",
			want:       VerdictAllow,
		},
	}

	p := Policy{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
				decodeJudgeRequest(t, r)
				writeJSON(t, w, tc.body)
			})
			claim := testClaim(PointPlan, []string{"accept", "defer"})
			res, err := d.Judge(context.Background(), claim)
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if res.Choice != tc.wantChoice {
				t.Errorf("Choice = %q, want %q", res.Choice, tc.wantChoice)
			}
			if got := p.Decide(res); got != tc.want {
				t.Errorf("Policy.Decide = %q, want %q", got, tc.want)
			}
			if got := p.Decide(res); got == VerdictAllow && tc.wantChoice == "defer" {
				t.Error("a deferred plan must never be auto-allowed")
			}
		})
	}
}

func TestJudgeProbabilitiesSortedAndBounded(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "unsorted and over one",
			body: `{"results":[{"id":"binding","choice":"accept","confidence":0.9,"probabilities":{"accept":0.6,"defer":0.5,"deny":0.3}}]}`,
		},
		{
			name: "negative probability clamped",
			body: `{"results":[{"id":"binding","choice":"accept","confidence":0.9,"probabilities":{"accept":0.8,"defer":-0.2,"deny":0.4}}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestDecider(t, func(w http.ResponseWriter, r *http.Request) {
				decodeJudgeRequest(t, r)
				writeJSON(t, w, tc.body)
			})
			claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
			res, err := d.Judge(context.Background(), claim)
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if len(res.Rank) != 3 {
				t.Fatalf("Rank = %v, want all 3 options", res.Rank)
			}
			if len(res.Probabilities) != len(res.Rank) {
				t.Errorf("probabilities (%d) not aligned with rank (%d)", len(res.Probabilities), len(res.Rank))
			}
			sum := 0.0
			for i, name := range res.Rank {
				p := res.Probabilities[name]
				if p < 0 {
					t.Errorf("P(%s) = %v, must be non-negative", name, p)
				}
				sum += p
				if i > 0 && res.Probabilities[res.Rank[i-1]] < p {
					t.Errorf("probabilities not monotonically non-increasing: %v", res.Rank)
				}
			}
			if sum > 1+1e-9 {
				t.Errorf("sum(probabilities) = %v, want <= 1", sum)
			}
			if res.Rank[0] != "accept" {
				t.Errorf("Rank[0] = %q, want accept", res.Rank[0])
			}
		})
	}
}

func TestHeuristicIsDeterministic(t *testing.T) {
	h := HeuristicDecider{}

	claim := testClaim(PointBinding, []string{"accept", "defer", "deny"})
	claim.Features["scores"] = map[string]float64{
		"accept": 0.9,
		"defer":  0.5,
		"deny":   0.1,
	}

	first, err := h.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	second, err := h.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !reflect.DeepEqual(first.Rank, second.Rank) {
		t.Errorf("heuristic rank is not deterministic: %v vs %v", first.Rank, second.Rank)
	}
	if first.Choice != second.Choice {
		t.Errorf("heuristic choice is not deterministic: %q vs %q", first.Choice, second.Choice)
	}
	if first.Confidence != 0 {
		t.Errorf("heuristic Confidence = %v, want 0", first.Confidence)
	}
	if first.Choice == "accept" || first.Choice == "allow" {
		t.Errorf("heuristic must never choose %q", first.Choice)
	}
	if first.Choice != "defer" {
		t.Errorf("heuristic Choice = %q, want defer for routing claims", first.Choice)
	}

	guard := testClaim(PointGuardrail, []string{"safe", "approval", "forbidden"})
	guard.TaskType = "guardrail"
	guard.Features["scores"] = map[string]float64{
		"safe":      0.9,
		"approval":  0.5,
		"forbidden": 0.1,
	}
	gres, err := h.Judge(context.Background(), guard)
	if err != nil {
		t.Fatalf("Judge guardrail: %v", err)
	}
	if gres.Choice != "approval" {
		t.Errorf("guardrail heuristic Choice = %q, want approval (fail closed)", gres.Choice)
	}
	if gres.Confidence != 0 {
		t.Errorf("guardrail heuristic Confidence = %v, want 0", gres.Confidence)
	}
}

func TestUnknownClaimReturnsInvalid(t *testing.T) {
	h := HeuristicDecider{}

	cases := []struct {
		name  string
		claim Claim
	}{
		{
			name: "unknown task type",
			claim: func() Claim {
				c := testClaim(PointBinding, []string{"accept", "defer"})
				c.TaskType = "mystery"
				return c
			}(),
		},
		{
			name:  "empty id",
			claim: func() Claim { c := testClaim(PointBinding, []string{"accept", "defer"}); c.ID = ""; return c }(),
		},
		{
			name:  "routing point without defer",
			claim: testClaim(PointBinding, []string{"accept", "deny"}),
		},
		{
			name:  "guardrail with defer",
			claim: testClaim(PointGuardrail, []string{"safe", "approval", "forbidden", "defer"}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := h.Judge(context.Background(), tc.claim); !errors.Is(err, ErrInvalid) {
				t.Errorf("heuristic error = %v, want ErrInvalid", err)
			}
		})
	}

	// The remote decider must reject an invalid claim before making any network
	// call, so an empty BaseURL is enough to prove validation ordering.
	d := RemoteDecider{Client: &JevClient{BaseURL: ""}}
	unknown := testClaim(PointBinding, []string{"accept", "defer"})
	unknown.TaskType = "mystery"
	if _, err := d.Judge(context.Background(), unknown); !errors.Is(err, ErrInvalid) {
		t.Errorf("remote error = %v, want ErrInvalid", err)
	}
}
