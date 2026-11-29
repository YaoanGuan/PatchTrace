package decision

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestJevRedactsClaimContent proves the local audit/JEV boundary never sends a
// raw credential: Content and every string-valued Feature are redacted before
// the request leaves the process (I5, V3-R17). Args are local-only invocation
// input and must not be sent at all.
func TestJevRedactsClaimContent(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"plan","score":0.95,"confidence":0.99}]}`))
	}))
	defer server.Close()

	decider := RemoteDecider{Client: &JevClient{BaseURL: server.URL, HTTP: server.Client()}}
	claim := Claim{
		ID:        "c1",
		ProjectID: "p1",
		TaskType:  "explore",
		Signature: "sig",
		Content:   "probe with password=hunter2 and Cookie: sid=abc",
		Point:     PointPlan,
		Options:   []string{"accept", "defer"},
		Features: map[string]any{
			"intent_class": "gap",
			"target":       "connect password=hunter2",
			"nested":       map[string]any{"note": "Cookie: sid=abc"},
		},
	}
	if _, err := decider.Judge(context.Background(), claim); err != nil {
		t.Fatalf("Judge: %v", err)
	}

	if !strings.Contains(body, "[REDACTED]") {
		t.Fatalf("JEV request body has no [REDACTED] marker: %s", body)
	}
	for _, leak := range []string{"hunter2", "sid=abc", "user:secret@target"} {
		if strings.Contains(body, leak) {
			t.Fatalf("JEV request body leaked %q: %s", leak, body)
		}
	}
}
