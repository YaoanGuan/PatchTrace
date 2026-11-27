package decision

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestJevChoiceNoulScore(t *testing.T) {
	questions := []Question{
		{ID: "binding", Type: "choice", Options: []string{"accept", "defer", "deny"}},
		{ID: "scope", Type: "noul"},
		{ID: "risk", Type: "score", Min: 0, Max: 1},
	}
	state := map[string]any{
		"engagement": "proj-1",
		"target":     "lab-target",
		"context":    "explore endpoint",
		"action":     "curl http://lab-target/",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/judge" {
			t.Errorf("path = %s, want /v1/judge", r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		var req recordedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if got := req.State["engagement"]; got != "proj-1" {
			t.Errorf("state.engagement = %v, want proj-1", got)
		}
		if !reflect.DeepEqual(req.Questions, questions) {
			t.Errorf("questions = %+v, want %+v", req.Questions, questions)
		}
		writeJSON(t, w, `{"results":[
			{"id":"binding","choice":"accept","confidence":0.93,"probabilities":{"accept":0.93,"defer":0.05,"deny":0.02}},
			{"id":"scope","bool":true,"confidence":0.97},
			{"id":"risk","score":0.12,"confidence":0.88}
		]}`)
	}))
	defer srv.Close()

	client := &JevClient{BaseURL: srv.URL}
	answers, err := client.Judge(context.Background(), state, questions)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if len(answers) != 3 {
		t.Fatalf("answers = %d, want 3", len(answers))
	}
	if answers[0].ID != "binding" || answers[0].Choice != "accept" {
		t.Errorf("choice answer = %+v", answers[0])
	}
	if !almostEqual(answers[0].Confidence, 0.93) {
		t.Errorf("choice confidence = %v, want 0.93", answers[0].Confidence)
	}
	if !almostEqual(answers[0].Probabilities["accept"], 0.93) {
		t.Errorf("P(accept) = %v, want 0.93", answers[0].Probabilities["accept"])
	}
	if answers[1].ID != "scope" || !answers[1].Bool {
		t.Errorf("noul answer = %+v, want bool true", answers[1])
	}
	if answers[2].ID != "risk" || !almostEqual(answers[2].Score, 0.12) {
		t.Errorf("score answer = %+v, want 0.12", answers[2])
	}
}

func TestJevBearerAuth(t *testing.T) {
	response := `{"results":[{"id":"scope","bool":true,"confidence":0.9}]}`
	question := []Question{{ID: "scope", Type: "noul"}}

	t.Run("with api key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got, want := r.Header.Get("Authorization"), "Bearer top-secret"; got != want {
				t.Errorf("Authorization = %q, want %q", got, want)
			}
			writeJSON(t, w, response)
		}))
		defer srv.Close()

		client := &JevClient{BaseURL: srv.URL, APIKey: "top-secret"}
		answers, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, question)
		if err != nil {
			t.Fatalf("Judge: %v", err)
		}
		if len(answers) != 1 || !answers[0].Bool {
			t.Errorf("answers = %+v, want single true", answers)
		}
	})

	t.Run("without api key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("Authorization = %q, want empty", got)
			}
			writeJSON(t, w, response)
		}))
		defer srv.Close()

		client := &JevClient{BaseURL: srv.URL}
		if _, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, question); err != nil {
			t.Fatalf("Judge: %v", err)
		}
	})
}

func TestJevTimeoutFallsClosed(t *testing.T) {
	question := []Question{{ID: "scope", Type: "noul"}}

	assertFailsClosed := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("error = %v, want ErrUnavailable", err)
		}
		if got := (Policy{}).Decide(Result{}); got != VerdictReview {
			t.Fatalf("fallback verdict = %q, want review", got)
		}
	}

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(150 * time.Millisecond)
			writeJSON(t, w, `{"results":[{"id":"scope","bool":true,"confidence":1}]}`)
		}))
		defer srv.Close()

		client := &JevClient{
			BaseURL: srv.URL,
			HTTP:    &http.Client{Timeout: 20 * time.Millisecond},
		}
		_, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, question)
		assertFailsClosed(t, err)
	})

	t.Run("non 2xx", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream failure", http.StatusInternalServerError)
		}))
		defer srv.Close()

		client := &JevClient{BaseURL: srv.URL}
		_, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, question)
		assertFailsClosed(t, err)
	})

	t.Run("malformed response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(t, w, `{"results":`)
		}))
		defer srv.Close()

		client := &JevClient{BaseURL: srv.URL}
		_, err := client.Judge(context.Background(), map[string]any{"engagement": "p"}, question)
		assertFailsClosed(t, err)
	})
}
