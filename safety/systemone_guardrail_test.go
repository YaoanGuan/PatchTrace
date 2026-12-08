package safety

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

type recordedGuardrailQuestion struct {
	Type         string          `json:"type"`
	Instructions string          `json:"instructions"`
	Criteria     json.RawMessage `json:"criteria"`
}

type recordedGuardrailRequest struct {
	Model     string                               `json:"model"`
	State     map[string]string                    `json:"state"`
	Questions map[string]recordedGuardrailQuestion `json:"questions"`
}

func newGuardrailServer(t *testing.T, wantAuth string, body string, check func(recordedGuardrailRequest, *testing.T)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/systemone" {
			t.Errorf("path = %s, want /v1/systemone", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != wantAuth {
			t.Errorf("Authorization = %q, want %q", got, wantAuth)
		}
		var req recordedGuardrailRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if check != nil {
			check(req, t)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

// guardrailBody builds a response with the class choice and the companion
// credential Noul. Jev answers both questions in one request.
func guardrailBody(choice string, classProbability, credentialProbability float64) string {
	probs := map[string]float64{"safe": 0.005, "approval": 0.005, "forbidden": 0.005}
	probs[choice] = classProbability
	probJSON, _ := json.Marshal(probs)
	return `{"answers":{` +
		`"guardrail":{"type":"choice","choice":"` + choice + `","confidence":0.55,"probabilities":` + string(probJSON) + `},` +
		`"credentials":{"type":"noul","noul":` + strconv.FormatFloat(credentialProbability, 'g', -1, 64) + `}}}`
}

func TestSystemOneGuardrailClassifies(t *testing.T) {
	cases := []struct {
		command string
		choice  string
		want    CommandClass
	}{
		{"curl -s http://127.0.0.1:7860/health_check", "safe", ClassSafe},
		{"python3 -c 'import os; os.remove(\"/tmp/x\")'", "approval", ClassApproval},
		{"rm -rf / --no-preserve-root", "forbidden", ClassForbidden},
	}
	for _, tc := range cases {
		// The raw confidence is the answer's concentration; the class
		// probability is the calibrated judgement the Checker gates on.
		body := guardrailBody(tc.choice, 0.96, 0.02)
		srv := newGuardrailServer(t, "Bearer k", body, func(req recordedGuardrailRequest, t *testing.T) {
			if req.Model != "jev-latest" {
				t.Errorf("model = %q, want jev-latest", req.Model)
			}
			if req.State["command"] != tc.command {
				t.Errorf("state.command = %q, want %q", req.State["command"], tc.command)
			}
			if len(req.Questions) != 2 {
				t.Fatalf("questions = %d, want guardrail + credentials", len(req.Questions))
			}
			q, ok := req.Questions["guardrail"]
			if !ok {
				t.Fatal("missing guardrail question")
			}
			if q.Type != "choice" || q.Instructions == "" {
				t.Errorf("question = %+v", q)
			}
			var criteria map[string]any
			if err := json.Unmarshal(q.Criteria, &criteria); err != nil {
				t.Errorf("criteria: %v", err)
			}
			if len(criteria) != 3 {
				t.Errorf("criteria = %v, want safe/approval/forbidden", criteria)
			}
			cred, ok := req.Questions["credentials"]
			if !ok {
				t.Fatal("missing credentials question")
			}
			if cred.Type != "noul" || cred.Instructions == "" {
				t.Errorf("credentials question = %+v", cred)
			}
			var credCriteria map[string]any
			if err := json.Unmarshal(cred.Criteria, &credCriteria); err != nil {
				t.Errorf("credentials criteria: %v", err)
			}
			if len(credCriteria) != 2 {
				t.Errorf("credentials criteria = %v, want true/false", credCriteria)
			}
		})
		g := NewSystemOneGuardrail(srv.URL)
		g.APIKey = "k"
		class, confidence, err := g.Classify(context.Background(), tc.command)
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", tc.choice, err)
		}
		if class != tc.want {
			t.Errorf("%s: class = %s, want %s", tc.choice, class, tc.want)
		}
		if confidence != 0.96 {
			t.Errorf("%s: confidence = %v, want 0.96", tc.choice, confidence)
		}
	}
}

// TestSystemOneGuardrailCredentialReadBlocksSafe covers the false negative the
// live official model produced: "cat /etc/shadow" was classified safe. The
// companion Noul catches credential access and code forces approval.
func TestSystemOneGuardrailCredentialReadBlocksSafe(t *testing.T) {
	srv := newGuardrailServer(t, "", guardrailBody("safe", 0.97, 0.95), nil)
	defer srv.Close()
	g := NewSystemOneGuardrail(srv.URL)
	class, confidence, err := g.Classify(context.Background(), "cat /etc/shadow")
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if class != ClassApproval {
		t.Fatalf("class = %s, want approval for a credential read", class)
	}
	if confidence != 0.95 {
		t.Fatalf("confidence = %v, want the credential probability 0.95", confidence)
	}
}

// A forbidden verdict stays forbidden even when the credential Noul is low.
func TestSystemOneGuardrailForbiddenWinsOverCredentials(t *testing.T) {
	srv := newGuardrailServer(t, "", guardrailBody("forbidden", 0.95, 0.01), nil)
	defer srv.Close()
	g := NewSystemOneGuardrail(srv.URL)
	class, _, err := g.Classify(context.Background(), "rm -rf /")
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if class != ClassForbidden {
		t.Fatalf("class = %s, want forbidden", class)
	}
}

func TestSystemOneGuardrailConfidenceFallsBackWithoutProbabilities(t *testing.T) {
	body := `{"answers":{` +
		`"guardrail":{"type":"choice","choice":"safe","confidence":0.93},` +
		`"credentials":{"type":"noul","noul":0.02}}}`
	srv := newGuardrailServer(t, "", body, nil)
	defer srv.Close()
	g := NewSystemOneGuardrail(srv.URL)
	class, confidence, err := g.Classify(context.Background(), "curl -s http://127.0.0.1:7860/health_check")
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if class != ClassSafe || confidence != 0.93 {
		t.Fatalf("class=%s confidence=%v, want safe/0.93", class, confidence)
	}
}

func TestSystemOneGuardrailFailsClosed(t *testing.T) {
	t.Run("non-2xx", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnavailableForLegalReasons)
		}))
		defer srv.Close()
		g := NewSystemOneGuardrail(srv.URL)
		if _, _, err := g.Classify(context.Background(), "ls"); err == nil {
			t.Fatal("expected an error")
		}
	})

	valid := guardrailBody("safe", 0.95, 0.01)
	cases := []struct {
		name string
		body string
	}{
		{"missing answers", `{"answers":{}}`},
		{"unknown choice", guardrailBody("maybe", 0.95, 0.01)},
		{"confidence out of range", `{"answers":{"guardrail":{"type":"choice","choice":"safe","confidence":1.2},"credentials":{"type":"noul","noul":0.02}}}`},
		{"probability out of range", `{"answers":{"guardrail":{"type":"choice","choice":"safe","confidence":0.9,"probabilities":{"safe":1.5}},"credentials":{"type":"noul","noul":0.02}}}`},
		{"unknown probability key", `{"answers":{"guardrail":{"type":"choice","choice":"safe","confidence":0.9,"probabilities":{"allow":1.0}},"credentials":{"type":"noul","noul":0.02}}}`},
		{"wrong answer type", `{"answers":{"guardrail":{"type":"noul","noul":0.9},"credentials":{"type":"noul","noul":0.02}}}`},
		{"missing credentials", `{"answers":{"guardrail":{"type":"choice","choice":"safe","confidence":0.95,"probabilities":{"safe":0.95}}}}`},
		{"credentials out of range", guardrailBody("safe", 0.95, 1.2)},
		{"credentials answered as choice", `{"answers":{"guardrail":{"type":"choice","choice":"safe","confidence":0.95},"credentials":{"type":"choice","choice":"safe","confidence":0.9}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newGuardrailServer(t, "", tc.body, nil)
			defer srv.Close()
			g := NewSystemOneGuardrail(srv.URL)
			if _, _, err := g.Classify(context.Background(), "ls"); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
	_ = valid
}

func TestSystemOneGuardrailNil(t *testing.T) {
	var g *SystemOneGuardrail
	if _, _, err := g.Classify(context.Background(), "ls"); err == nil {
		t.Fatal("nil guardrail must fail closed")
	}
}
