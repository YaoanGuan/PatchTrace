package decision

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type recordedSystemOneQuestion struct {
	Type         string          `json:"type"`
	Instructions string          `json:"instructions"`
	Criteria     json.RawMessage `json:"criteria"`
}

type recordedSystemOneRequest struct {
	Model     string                               `json:"model"`
	State     map[string]any                       `json:"state"`
	Questions map[string]recordedSystemOneQuestion `json:"questions"`
}

func newSystemOneServer(t *testing.T, wantAuthorization string, body string, check func(recordedSystemOneRequest, *testing.T)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/systemone" {
			t.Errorf("path = %s, want /v1/systemone", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != wantAuthorization {
			t.Errorf("Authorization = %q, want %q", got, wantAuthorization)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		var req recordedSystemOneRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if check != nil {
			check(req, t)
		}
		writeJSON(t, w, body)
	}))
}

func TestSystemOneClientMapsTypedAnswers(t *testing.T) {
	response := `{"model":"jev-1.14.0","answers":{
		"bind":{"type":"choice","choice":"allow","confidence":0.93,"probabilities":{"allow":0.93,"deny":0.04,"defer":0.03}},
		"done":{"type":"noul","noul":0.96},
		"risk":{"type":"score","score":4.5,"confidence":0.84},
		"fp":{"type":"choice","choice":"b","confidence":0.7,"probabilities":{"a":0.2,"b":0.8}}
	}}`
	srv := newSystemOneServer(t, "Bearer top-secret", response, func(req recordedSystemOneRequest, t *testing.T) {
		if req.Model != "jev-latest" {
			t.Errorf("model = %q, want jev-latest", req.Model)
		}
		if got := req.State["point"]; got != "binding" {
			t.Errorf("state.point = %v, want binding", got)
		}
		if len(req.Questions) != 4 {
			t.Fatalf("questions = %d, want 4", len(req.Questions))
		}
		wantTypes := map[string]string{"bind": "choice", "done": "noul", "risk": "score", "fp": "choice"}
		for id, want := range wantTypes {
			q, ok := req.Questions[id]
			if !ok {
				t.Errorf("missing question %q", id)
				continue
			}
			if q.Type != want {
				t.Errorf("%s type = %q, want %q", id, q.Type, want)
			}
			if q.Instructions == "" {
				t.Errorf("%s instructions are empty", id)
			}
		}
		var bindCriteria map[string]any
		if err := json.Unmarshal(req.Questions["bind"].Criteria, &bindCriteria); err != nil {
			t.Errorf("bind criteria: %v", err)
		}
		if len(bindCriteria) != 3 {
			t.Errorf("bind criteria = %v, want 3 options", bindCriteria)
		}
		var fpCriteria map[string]any
		if err := json.Unmarshal(req.Questions["fp"].Criteria, &fpCriteria); err != nil {
			t.Errorf("fp criteria: %v", err)
		}
		if len(fpCriteria) != 2 {
			t.Errorf("fp criteria = %v, want 2 candidates", fpCriteria)
		}
	})
	defer srv.Close()

	client := &SystemOneClient{BaseURL: srv.URL, APIKey: "top-secret"}
	answers, err := client.Judge(context.Background(), map[string]any{"point": "binding"}, []Question{
		{ID: "bind", Type: "choice", Options: []string{"allow", "deny", "defer"}},
		{ID: "done", Type: "noul"},
		{ID: "risk", Type: "score", Min: 0, Max: 1},
		{ID: "fp", Type: "rank", Options: []string{"a", "b"}},
	})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if len(answers) != 4 {
		t.Fatalf("answers = %d, want 4", len(answers))
	}
	if answers[0].ID != "bind" || answers[0].Choice != "allow" || !almostEqual(answers[0].Confidence, 0.93) {
		t.Errorf("bind = %+v", answers[0])
	}
	if !almostEqual(answers[0].Probabilities["deny"], 0.04) {
		t.Errorf("bind P(deny) = %v", answers[0].Probabilities["deny"])
	}
	if answers[1].ID != "done" || !answers[1].Bool || !almostEqual(answers[1].Confidence, 0.96) {
		t.Errorf("done = %+v, want bool=true confidence=0.96", answers[1])
	}
	if answers[1].Choice != "" {
		t.Errorf("done choice = %q, want empty", answers[1].Choice)
	}
	if answers[2].ID != "risk" || !almostEqual(answers[2].Score, 0.5) || !almostEqual(answers[2].Confidence, 0.84) {
		t.Errorf("risk = %+v, want score=0.5 confidence=0.84", answers[2])
	}
	if answers[3].ID != "fp" || answers[3].Choice != "b" || !almostEqual(answers[3].Probabilities["b"], 0.8) {
		t.Errorf("fp = %+v", answers[3])
	}
	// Confidence is the option's calibrated probability, not the answer's
	// concentration: fp was reported at confidence 0.7 but P(b) is 0.8.
	if !almostEqual(answers[3].Confidence, 0.8) {
		t.Errorf("fp confidence = %v, want P(b)=0.8", answers[3].Confidence)
	}
}

func TestSystemOneChoiceConfidenceUsesOptionProbability(t *testing.T) {
	body := `{"answers":{"binding":{"type":"choice","choice":"allow","confidence":0.3,"probabilities":{"allow":0.53,"defer":0.21,"deny":0.26}}}}`
	srv := newSystemOneServer(t, "", body, nil)
	defer srv.Close()
	client := &SystemOneClient{BaseURL: srv.URL}
	answers, err := client.Judge(context.Background(), nil, []Question{
		{ID: "binding", Type: "choice", Options: []string{"allow", "deny", "defer"}},
	})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !almostEqual(answers[0].Confidence, 0.53) {
		t.Fatalf("confidence = %v, want P(allow)=0.53", answers[0].Confidence)
	}
}

func TestSystemOneChoiceConfidenceFallsBackWithoutProbabilities(t *testing.T) {
	body := `{"answers":{"binding":{"type":"choice","choice":"allow","confidence":0.9}}}`
	srv := newSystemOneServer(t, "", body, nil)
	defer srv.Close()
	client := &SystemOneClient{BaseURL: srv.URL}
	answers, err := client.Judge(context.Background(), nil, []Question{
		{ID: "binding", Type: "choice", Options: []string{"allow", "deny", "defer"}},
	})
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !almostEqual(answers[0].Confidence, 0.9) {
		t.Fatalf("confidence = %v, want raw 0.9", answers[0].Confidence)
	}
}

func TestSystemOneNoulThreshold(t *testing.T) {
	cases := []struct {
		noul float64
		want bool
	}{
		{0.49, false},
		{0.5, true},
		{0.96, true},
	}
	for _, tc := range cases {
		body := `{"answers":{"q":{"type":"noul","noul":` + jsonNumber(tc.noul) + `}}}`
		srv := newSystemOneServer(t, "", body, nil)
		client := &SystemOneClient{BaseURL: srv.URL}
		answers, err := client.Judge(context.Background(), nil, []Question{{ID: "q", Type: "noul"}})
		srv.Close()
		if err != nil {
			t.Fatalf("noul=%v: %v", tc.noul, err)
		}
		if answers[0].Bool != tc.want || !almostEqual(answers[0].Confidence, tc.noul) {
			t.Errorf("noul=%v: answer = %+v, want bool=%v confidence=%v", tc.noul, answers[0], tc.want, tc.noul)
		}
	}
}

func TestSystemOneEndpointNormalizesBase(t *testing.T) {
	cases := map[string]string{
		"https://api.typesafe.ai":              "https://api.typesafe.ai/v1/systemone",
		"https://api.typesafe.ai/":             "https://api.typesafe.ai/v1/systemone",
		"https://api.typesafe.ai/v1":           "https://api.typesafe.ai/v1/systemone",
		"https://api.typesafe.ai/v1/":          "https://api.typesafe.ai/v1/systemone",
		"https://api.typesafe.ai/v1/systemone": "https://api.typesafe.ai/v1/systemone",
	}
	for base, want := range cases {
		if got := systemOneEndpoint(base); got != want {
			t.Errorf("systemOneEndpoint(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestSystemOneClientFailsClosed(t *testing.T) {
	t.Run("non-2xx", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnavailableForLegalReasons)
			_, _ = io.WriteString(w, `{"title":"Typesafe is not available in your region.","status":451}`)
		}))
		defer srv.Close()
		client := &SystemOneClient{BaseURL: srv.URL}
		if _, err := client.Judge(context.Background(), nil, []Question{{ID: "q", Type: "noul"}}); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})

	cases := []struct {
		name     string
		question Question
		body     string
	}{
		{
			name:     "missing answer",
			question: Question{ID: "q", Type: "noul"},
			body:     `{"answers":{}}`,
		},
		{
			name:     "noul out of range",
			question: Question{ID: "q", Type: "noul"},
			body:     `{"answers":{"q":{"type":"noul","noul":1.2}}}`,
		},
		{
			name:     "noul answered as choice",
			question: Question{ID: "q", Type: "noul"},
			body:     `{"answers":{"q":{"type":"choice","choice":"allow","confidence":0.9,"probabilities":{"allow":1}}}}`,
		},
		{
			name:     "unknown question type",
			question: Question{ID: "q", Type: "box"},
			body:     `{"answers":{}}`,
		},
		{
			name:     "score out of range",
			question: Question{ID: "q", Type: "score", Min: 0, Max: 1},
			body:     `{"answers":{"q":{"type":"score","score":12,"confidence":0.9}}}`,
		},
		{
			name:     "choice missing confidence",
			question: Question{ID: "q", Type: "choice", Options: []string{"allow", "defer"}},
			body:     `{"answers":{"q":{"type":"choice","choice":"allow","probabilities":{"allow":1}}}}`,
		},
		{
			name:     "unknown probability key",
			question: Question{ID: "q", Type: "choice", Options: []string{"allow", "defer"}},
			body:     `{"answers":{"q":{"type":"choice","choice":"allow","confidence":0.9,"probabilities":{"allow":0.9,"other":0.1}}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newSystemOneServer(t, "", tc.body, nil)
			defer srv.Close()
			client := &SystemOneClient{BaseURL: srv.URL}
			if _, err := client.Judge(context.Background(), nil, []Question{tc.question}); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestRemoteDeciderSystemOneCompletion(t *testing.T) {
	srv := newSystemOneServer(t, "", `{"answers":{"completion":{"type":"noul","noul":0.95}}}`, nil)
	defer srv.Close()
	decider := RemoteDecider{Client: &SystemOneClient{BaseURL: srv.URL}}
	claim := Claim{
		ID:        "c1",
		ProjectID: "p1",
		TaskType:  "explore",
		Signature: "sig",
		Content:   "completion: the health endpoint returned 200",
		Point:     PointCompletion,
		Options:   []string{"done", "continue", "defer"},
	}
	result, err := decider.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !result.Bool || !almostEqual(result.Confidence, 0.95) {
		t.Fatalf("result = %+v, want bool=true confidence=0.95", result)
	}
	if got := (Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}).Decide(result); got != VerdictAllow {
		t.Fatalf("verdict = %s, want allow", got)
	}
}

func TestRemoteDeciderSystemOneBinding(t *testing.T) {
	srv := newSystemOneServer(t, "", `{"answers":{"binding":{"type":"choice","choice":"allow","confidence":0.97,"probabilities":{"allow":0.97,"deny":0.02,"defer":0.01}}}}`, nil)
	defer srv.Close()
	decider := RemoteDecider{Client: &SystemOneClient{BaseURL: srv.URL}}
	claim := Claim{
		ID:        "c2",
		ProjectID: "p1",
		TaskType:  "explore",
		Signature: "sig",
		Content:   "binding: http_probe http://127.0.0.1:7860/health_check",
		Point:     PointBinding,
		Options:   []string{"allow", "deny", "defer"},
	}
	result, err := decider.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if result.Choice != "allow" || !almostEqual(result.Confidence, 0.97) {
		t.Fatalf("result = %+v", result)
	}
	if got := (Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}).Decide(result); got != VerdictAllow {
		t.Fatalf("verdict = %s, want allow", got)
	}
}

func TestRemoteDeciderSystemOnePlanScore(t *testing.T) {
	srv := newSystemOneServer(t, "", `{"answers":{"plan":{"type":"score","score":8.1,"confidence":0.95}}}`, nil)
	defer srv.Close()
	decider := RemoteDecider{Client: &SystemOneClient{BaseURL: srv.URL}}
	claim := Claim{
		ID:        "c3",
		ProjectID: "p1",
		TaskType:  "explore",
		Signature: "sig",
		Content:   "decide whether to explore intent: check the decorator endpoint",
		Point:     PointPlan,
		Options:   []string{"accept", "defer"},
		Features:  map[string]any{"defer_below": 0.8},
	}
	result, err := decider.Judge(context.Background(), claim)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if !almostEqual(result.Score, 0.9) {
		t.Fatalf("score = %v, want 0.9", result.Score)
	}
	if !result.Scored {
		t.Fatal("score answer must be marked Scored so Policy gates on the score")
	}
	if result.Choice != "accept" {
		t.Fatalf("choice = %q, want accept", result.Choice)
	}
	if got := (Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}).Decide(result); got != VerdictAllow {
		t.Fatalf("verdict = %s, want allow", got)
	}
}

func jsonNumber(v float64) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func TestSystemOneCompletionQuestionDescribesOutcomeAgainstTask(t *testing.T) {
	srv := newSystemOneServer(t, "", `{"answers":{"completion":{"type":"noul","noul":0.9}}}`, func(req recordedSystemOneRequest, t *testing.T) {
		q, ok := req.Questions["completion"]
		if !ok {
			t.Fatal("completion question missing")
		}
		if q.Type != "noul" {
			t.Fatalf("completion type = %q, want noul", q.Type)
		}
		const wantInstructions = "Does the outcome in `context` report concrete observations that answer what the task asked for?"
		if q.Instructions != wantInstructions {
			t.Errorf("instructions = %q, want %q", q.Instructions, wantInstructions)
		}
		var criteria map[string]string
		if err := json.Unmarshal(q.Criteria, &criteria); err != nil {
			t.Fatalf("completion criteria: %v", err)
		}
		if criteria["true"] != "The outcome reports specific observations that directly address the task." {
			t.Errorf("true criteria = %q", criteria["true"])
		}
		if criteria["false"] != "The outcome is empty, an error, restates the task, or omits part of what the task asked for." {
			t.Errorf("false criteria = %q", criteria["false"])
		}
	})
	defer srv.Close()

	client := &SystemOneClient{BaseURL: srv.URL}
	if _, err := client.Judge(context.Background(), map[string]any{"point": "completion"}, []Question{{ID: "completion", Type: "noul"}}); err != nil {
		t.Fatalf("Judge: %v", err)
	}
}
