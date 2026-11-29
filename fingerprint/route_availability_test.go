package fingerprint

import (
	"context"
	"testing"

	"AIxVuln/patchintel"
)

// countingSource records how many times the fallback search is invoked.
type countingSource struct {
	calls int
	rules []patchintel.Rule
}

func (s *countingSource) Search(string, int) ([]patchintel.Rule, error) {
	s.calls++
	return s.rules, nil
}

// TestRouterTypedNilSource pins the typed-nil guard: a typed nil pointer stored
// in the RuleSource interface is unavailable, not a valid source. Route must not
// call Search through it.
func TestRouterTypedNilSource(t *testing.T) {
	var source *countingSource // typed nil
	got, err := Route(context.Background(), NewDefaultRouter(), "no known product here", source, nil)
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if !got.Fallback {
		t.Fatalf("result = %+v, want a fallback", got)
	}
	if got.Basis != "fallback search unavailable" {
		t.Fatalf("basis = %q, want fallback search unavailable", got.Basis)
	}
	if len(got.Rules) != 0 {
		t.Fatalf("rules = %+v, want none", got.Rules)
	}
}

// TestRouterEmptyResponseDoesNotSearch pins that a blank response is a pure
// miss: the fallback search is never called with an empty query.
func TestRouterEmptyResponseDoesNotSearch(t *testing.T) {
	source := &countingSource{}
	got, err := Route(context.Background(), NewDefaultRouter(), "   \n\t ", source, nil)
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if !got.Fallback {
		t.Fatalf("result = %+v, want a fallback", got)
	}
	if got.Basis != "empty response" {
		t.Fatalf("basis = %q, want empty response", got.Basis)
	}
	if source.calls != 0 {
		t.Fatalf("Search calls = %d, want 0", source.calls)
	}
	if len(got.Rules) != 0 {
		t.Fatalf("rules = %+v, want none", got.Rules)
	}
}
