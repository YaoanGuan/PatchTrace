package fingerprint

import (
	"context"
	"errors"
	"strings"
	"testing"

	"AIxVuln/patchintel"
)

// fakeSource is a deterministic RuleSource that records how it was queried.
type fakeSource struct {
	calls int
	query string
	limit int
	rules []patchintel.Rule
	err   error
}

func (f *fakeSource) Search(query string, limit int) ([]patchintel.Rule, error) {
	f.calls++
	f.query = query
	f.limit = limit
	return f.rules, f.err
}

func containsStringField(t *testing.T, matches []Match, product, version, keyword string) {
	t.Helper()
	for _, m := range matches {
		if m.Product == product && m.Version == version && m.SourceKeyword == keyword {
			return
		}
	}
	t.Fatalf("missing match product=%q version=%q keyword=%q in %+v", product, version, keyword, matches)
}

// TestRouterMatchesKeywordToProduct is the positive path: a response keyword
// maps to a product, the version is extracted from the same scanned prefix, and
// confidence follows the with/without-version rule. It also pins the Route
// basis string and the once-only recorder contract.
func TestRouterMatchesKeywordToProduct(t *testing.T) {
	router := NewDefaultRouter()
	response := "HTTP/1.1 200 OK\r\n" +
		"Server: nginx/1.18.0\r\n" +
		"X-Powered-By: PHP/8.1.2\r\n" +
		"\r\n" +
		"SSH-2.0-OpenSSH_9.6p1"

	matches, err := router.Match(context.Background(), response)
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(matches) != 3 {
		t.Fatalf("got %d matches, want 3: %+v", len(matches), matches)
	}
	// Table order, not response order.
	want := []struct {
		product string
		version string
		keyword string
	}{
		{"nginx", "1.18.0", "nginx/"},
		{"PHP", "8.1.2", "X-Powered-By: PHP/"},
		{"OpenSSH", "9.6p1", "SSH-2.0-OpenSSH_"},
	}
	for i, w := range want {
		got := matches[i]
		if got.Product != w.product || got.Version != w.version || got.SourceKeyword != w.keyword {
			t.Fatalf("match[%d] = %+v, want product=%q version=%q keyword=%q", i, got, w.product, w.version, w.keyword)
		}
		if got.Confidence != 0.9 {
			t.Fatalf("match[%d] confidence = %v, want 0.9", i, got.Confidence)
		}
	}

	// A versionless keyword hit must report Version "" and 0.7, never a
	// synthesised version.
	versionless, err := router.Match(context.Background(), "Server: nginx/")
	if err != nil {
		t.Fatalf("Match versionless: %v", err)
	}
	if len(versionless) != 1 {
		t.Fatalf("versionless matches = %+v, want 1", versionless)
	}
	if versionless[0].Version != "" {
		t.Fatalf("versionless Version = %q, want empty", versionless[0].Version)
	}
	if versionless[0].Confidence != 0.7 {
		t.Fatalf("versionless confidence = %v, want 0.7", versionless[0].Confidence)
	}

	// Keyword scanning is case-insensitive; the version capture still works.
	caseInsensitive, err := router.Match(context.Background(), "server: NGINX/1.2.3")
	if err != nil {
		t.Fatalf("Match case-insensitive: %v", err)
	}
	if len(caseInsensitive) != 1 || caseInsensitive[0].Version != "1.2.3" {
		t.Fatalf("case-insensitive matches = %+v", caseInsensitive)
	}

	// Route reports matches as non-fallback with a deterministic basis, and the
	// recorder sees the final result exactly once.
	var recorded []RouteResult
	rec := func(_ context.Context, res RouteResult) error {
		recorded = append(recorded, res)
		return nil
	}
	result, err := Route(context.Background(), router, response, nil, rec)
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if result.Fallback {
		t.Fatal("Route reported fallback despite keyword matches")
	}
	wantBasis := `match nginx/1.18.0 via keyword "nginx/" confidence=0.90; ` +
		`match PHP/8.1.2 via keyword "X-Powered-By: PHP/" confidence=0.90; ` +
		`match OpenSSH/9.6p1 via keyword "SSH-2.0-OpenSSH_" confidence=0.90`
	if result.Basis != wantBasis {
		t.Fatalf("basis = %q, want %q", result.Basis, wantBasis)
	}
	if len(recorded) != 1 {
		t.Fatalf("recorder called %d times, want 1", len(recorded))
	}
	if recorded[0].Basis != result.Basis || len(recorded[0].Matches) != len(result.Matches) {
		t.Fatalf("recorder got %+v, want %+v", recorded[0], result)
	}
	// The basis has no timestamps or map ordering, so it is stable.
	again, err := Route(context.Background(), router, response, nil, nil)
	if err != nil {
		t.Fatalf("Route again: %v", err)
	}
	if again.Basis != result.Basis {
		t.Fatalf("basis is not deterministic: %q != %q", again.Basis, result.Basis)
	}

	// A recorder error is surfaced (allow-path audit convention).
	sentinel := errors.New("audit sink down")
	recordCalls := 0
	_, err = Route(context.Background(), router, response, nil, func(_ context.Context, _ RouteResult) error {
		recordCalls++
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Route error = %v, want recorder sentinel", err)
	}
	if recordCalls != 1 {
		t.Fatalf("recorder called %d times, want 1", recordCalls)
	}

	// Dedupe keeps the first table-order entry for the same product/version.
	deduped, err := router.Match(context.Background(), "nginx/1.18.0 and nginx/1.18.0 again")
	if err != nil {
		t.Fatalf("Match dedupe: %v", err)
	}
	if len(deduped) != 1 {
		t.Fatalf("deduped matches = %+v, want 1", deduped)
	}

	// The result cap is applied.
	capped := &KeywordRouter{
		Rules: []FingerprintRule{
			{Keyword: "aaa", Product: "A"},
			{Keyword: "bbb", Product: "B"},
		},
		Limit: 1,
	}
	cappedMatches, err := capped.Match(context.Background(), "aaa bbb")
	if err != nil {
		t.Fatalf("Match capped: %v", err)
	}
	if len(cappedMatches) != 1 || cappedMatches[0].Product != "A" {
		t.Fatalf("capped matches = %+v, want only A", cappedMatches)
	}
}

// TestRouterNoMatchFallsBack verifies that a miss never fabricates a
// fingerprint and falls back to the existing rule search with one bounded query.
func TestRouterNoMatchFallsBack(t *testing.T) {
	router := NewDefaultRouter()
	source := &fakeSource{rules: []patchintel.Rule{{ID: 3, Pattern: "nginx/1.18 rce"}}}
	response := "HTTP/1.1 200 OK\r\nServer: dark-unknown\r\n\r\nplain body"

	var recorded []RouteResult
	rec := func(_ context.Context, res RouteResult) error {
		recorded = append(recorded, res)
		return nil
	}
	result, err := Route(context.Background(), router, response, source, rec)
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if len(result.Matches) != 0 {
		t.Fatalf("fallback result has matches: %+v", result.Matches)
	}
	if !result.Fallback {
		t.Fatal("miss must set Fallback=true")
	}
	if result.Basis != "fallback search" {
		t.Fatalf("basis = %q, want %q", result.Basis, "fallback search")
	}
	if len(result.Rules) != 1 || result.Rules[0].ID != 3 {
		t.Fatalf("rules = %+v, want the source rule", result.Rules)
	}
	if source.calls != 1 {
		t.Fatalf("source.Search called %d times, want 1", source.calls)
	}
	if source.limit != 10 {
		t.Fatalf("source.Search limit = %d, want 10", source.limit)
	}
	wantQuery := "HTTP/1.1 200 OK Server: dark-unknown plain body"
	if source.query != wantQuery {
		t.Fatalf("source.Search query = %q, want %q", source.query, wantQuery)
	}
	if len(recorded) != 1 || !recorded[0].Fallback || recorded[0].Basis != "fallback search" {
		t.Fatalf("recorder did not receive the final fallback result: %+v", recorded)
	}

	// No source at all still falls back explicitly and never panics.
	nilSource, err := Route(context.Background(), router, "still nothing", nil, nil)
	if err != nil {
		t.Fatalf("Route nil source: %v", err)
	}
	if !nilSource.Fallback || nilSource.Basis != "fallback search unavailable" {
		t.Fatalf("nil source result = %+v", nilSource)
	}
	if len(nilSource.Rules) != 0 {
		t.Fatalf("nil source returned rules: %+v", nilSource.Rules)
	}

	// A search error is returned alongside the result so far.
	searchErr := errors.New("rule base offline")
	failing := &fakeSource{err: searchErr}
	result, err = Route(context.Background(), router, "no product here", failing, nil)
	if !errors.Is(err, searchErr) {
		t.Fatalf("Route error = %v, want search error", err)
	}
	if !result.Fallback || result.Basis != "fallback search" {
		t.Fatalf("failed search result = %+v", result)
	}

	// Whitespace-only responses are a miss, not an error.
	matches, err := router.Match(context.Background(), "  \r\n\t ")
	if err != nil {
		t.Fatalf("Match whitespace: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("whitespace matches = %+v, want none", matches)
	}

	// Invalid router config fails closed with an error.
	invalid := &KeywordRouter{Rules: []FingerprintRule{{Product: "nginx"}}}
	if _, err := invalid.Match(context.Background(), "nginx/1.0"); err == nil {
		t.Fatal("empty keyword rule must return an error")
	}

	// A nil receiver fails closed instead of panicking.
	var nilRouter *KeywordRouter
	if _, err := nilRouter.Match(context.Background(), "nginx/1.0"); err == nil {
		t.Fatal("nil router must return an error")
	}
}

// TestRouterRejectsFabricatedFingerprint verifies that a version-like token
// without a product keyword, or a product keyword without a version, never
// produces an invented fingerprint or placeholder version.
func TestRouterRejectsFabricatedFingerprint(t *testing.T) {
	router := NewDefaultRouter()

	// A bare version is not evidence of a product.
	matches, err := router.Match(context.Background(), "release build 1.18.0 is available")
	if err != nil {
		t.Fatalf("Match bare version: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("bare version fabricated a fingerprint: %+v", matches)
	}

	// "Server: nginx" carries no version delimiter, so it is not even a
	// keyword hit; nothing may be invented from it.
	matches, err = router.Match(context.Background(), "Server: nginx")
	if err != nil {
		t.Fatalf("Match versionless header: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("versionless Server header fabricated a fingerprint: %+v", matches)
	}

	// A keyword hit with no parsable version reports empty, not a placeholder.
	matches, err = router.Match(context.Background(), "Server: nginx/")
	if err != nil {
		t.Fatalf("Match keyword only: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("keyword-only matches = %+v, want 1", matches)
	}
	if matches[0].Version != "" {
		t.Fatalf("keyword-only Version = %q, want empty", matches[0].Version)
	}
	for _, m := range matches {
		switch strings.ToLower(m.Version) {
		case "unknown", "latest", "n/a", "none":
			t.Fatalf("placeholder version fabricated: %+v", m)
		}
	}

	// The recorded routing basis must never claim an unknown product/version.
	for _, response := range []string{
		"release build 1.18.0 is available",
		"Server: nginx",
	} {
		source := &fakeSource{}
		result, err := Route(context.Background(), router, response, source, nil)
		if err != nil {
			t.Fatalf("Route(%q): %v", response, err)
		}
		if !result.Fallback {
			t.Fatalf("Route(%q) did not fall back", response)
		}
		if strings.Contains(strings.ToLower(result.Basis), "unknown") {
			t.Fatalf("basis fabricated unknown for %q: %q", response, result.Basis)
		}
		for _, m := range result.Matches {
			if strings.Contains(strings.ToLower(m.Version), "unknown") {
				t.Fatalf("fabricated unknown version for %q: %+v", response, m)
			}
		}
	}
}
