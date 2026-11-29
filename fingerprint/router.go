// Package fingerprint routes observed response text to product/version
// fingerprints before the line-by-line regex POC scan.
//
// Routing is a table of literal keywords: an HTTP response either contains a
// product's identifying substring or it does not. On a keyword hit the product's
// version pattern is applied to the same bounded prefix, and the result carries
// the routing basis so later stages can explain why a rule or POC was selected.
// A miss never invents a fingerprint; Route falls back to the existing
// patchintel.RuleBase search instead.
package fingerprint

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"AIxVuln/patchintel"
)

const (
	// defaultMaxScanBytes bounds how much of a response is scanned. Response
	// bodies can be arbitrarily large; keyword routing only needs the head.
	defaultMaxScanBytes = 65536
	// defaultLimit caps how many distinct fingerprints one response yields.
	defaultLimit = 8
	// fallbackSearchLimit matches the existing PatchOracle search default.
	fallbackSearchLimit = 10
	// fallbackQueryLimit keeps the fallback query a single bounded line.
	fallbackQueryLimit = 256

	confidenceWithVersion    = 0.9
	confidenceWithoutVersion = 0.7
)

// Match is one product/version fingerprint extracted from a response.
//
// Version is empty when the product was identified but no version could be
// parsed from the response. Validation never fills it with a placeholder such
// as "unknown" or "latest": an absent version is an absent version.
type Match struct {
	Product       string
	Version       string
	SourceKeyword string
	Confidence    float64
}

// Router maps response text to fingerprints. A miss is expressed as an empty
// slice and a nil error.
type Router interface {
	Match(ctx context.Context, response string) ([]Match, error)
}

// RuleSource is the existing rule-base search the router falls back to on a
// miss. *patchintel.RuleBase satisfies it.
type RuleSource interface {
	Search(query string, limit int) ([]patchintel.Rule, error)
}

// FingerprintRule is one routing table entry. Any case-insensitive occurrence
// of Keyword in the scanned prefix is a product hit; VersionPattern, when
// non-nil, extracts the version from the same prefix.
type FingerprintRule struct {
	Keyword        string
	Product        string
	VersionPattern *regexp.Regexp
}

// KeywordRouter is a deterministic keyword routing table.
type KeywordRouter struct {
	Rules        []FingerprintRule
	MaxScanBytes int
	Limit        int
}

// NewDefaultRouter returns the built-in ordered rule table. Order is
// significant: rules are evaluated top to bottom and the first hit for a
// product/version pair wins.
func NewDefaultRouter() *KeywordRouter {
	return &KeywordRouter{
		Rules: []FingerprintRule{
			{Keyword: "nginx/", Product: "nginx", VersionPattern: versionPattern(`nginx/([\d.]+)`)},
			{Keyword: "Apache/", Product: "Apache httpd", VersionPattern: versionPattern(`Apache/([\d.]+)`)},
			{Keyword: "Microsoft-IIS/", Product: "Microsoft IIS", VersionPattern: versionPattern(`Microsoft-IIS/([\d.]+)`)},
			{Keyword: "X-Powered-By: PHP/", Product: "PHP", VersionPattern: versionPattern(`PHP/([\d.]+)`)},
			{Keyword: "SSH-2.0-OpenSSH_", Product: "OpenSSH", VersionPattern: versionPattern(`OpenSSH_([\d.p]+)`)},
			{Keyword: "Tomcat/", Product: "Tomcat", VersionPattern: versionPattern(`Tomcat/([\d.]+)`)},
			// Jetty banners use either Jetty(9.4.x) or, in some proxies,
			// Jetty/9.4.x, so the keyword is the bare product name and the
			// pattern accepts both separators.
			{Keyword: "Jetty", Product: "Jetty", VersionPattern: versionPattern(`Jetty[/\(]([\d.]+)`)},
			{Keyword: "X-Jenkins:", Product: "Jenkins", VersionPattern: versionPattern(`X-Jenkins:\s*([\d.]+)`)},
			{Keyword: "wp-content/", Product: "WordPress", VersionPattern: versionPattern(`\?ver=([\d.]+)`)},
			// A Spring Boot whitepaper page has no inferable version.
			{Keyword: "Whitelabel Error Page", Product: "Spring Boot", VersionPattern: nil},
		},
		MaxScanBytes: defaultMaxScanBytes,
		Limit:        defaultLimit,
	}
}

// versionPattern compiles a case-insensitive RE2 version extractor.
func versionPattern(expr string) *regexp.Regexp {
	return regexp.MustCompile("(?i)" + expr)
}

// Match scans at most MaxScanBytes of response for product keywords.
//
// Rules are evaluated in table order. A keyword hit records the product and the
// version captured by that rule's VersionPattern (empty when the pattern does
// not match). Confidence is 0.9 with a version and 0.7 without. Results are
// deduped by product+version, keeping the first table-order entry, and capped
// at Limit.
//
// An empty or whitespace-only response is an empty result. Invalid router
// configuration (a rule with an empty keyword) and a nil receiver return an
// error; a simple miss does not.
func (r *KeywordRouter) Match(ctx context.Context, response string) ([]Match, error) {
	if r == nil {
		return nil, errors.New("fingerprint: router is nil")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	scanned := response
	if strings.TrimSpace(scanned) == "" {
		return []Match{}, nil
	}

	// Validate configuration before scanning so a malformed table always
	// surfaces instead of being masked by an early hit.
	for _, rule := range r.Rules {
		if strings.TrimSpace(rule.Keyword) == "" {
			return nil, fmt.Errorf("fingerprint: rule for product %q has an empty keyword", rule.Product)
		}
	}

	maxScan := r.MaxScanBytes
	if maxScan <= 0 {
		maxScan = defaultMaxScanBytes
	}
	if len(scanned) > maxScan {
		scanned = scanned[:maxScan]
	}
	lower := strings.ToLower(scanned)

	limit := r.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	matches := make([]Match, 0, limit)
	seen := make(map[string]struct{}, len(r.Rules))
	for _, rule := range r.Rules {
		if !strings.Contains(lower, strings.ToLower(rule.Keyword)) {
			continue
		}
		version := ""
		if rule.VersionPattern != nil {
			if parts := rule.VersionPattern.FindStringSubmatch(scanned); len(parts) > 1 {
				version = parts[1]
			}
		}
		key := rule.Product + "\x00" + version
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		confidence := confidenceWithoutVersion
		if version != "" {
			confidence = confidenceWithVersion
		}
		matches = append(matches, Match{
			Product:       rule.Product,
			Version:       version,
			SourceKeyword: rule.Keyword,
			Confidence:    confidence,
		})
		if len(matches) >= limit {
			break
		}
	}
	return matches, nil
}

// RouteResult is the outcome of one routing decision. Basis is the recorded
// reason: the matched keywords, or which fallback ran.
type RouteResult struct {
	Matches  []Match
	Rules    []patchintel.Rule
	Fallback bool
	Basis    string
}

// RouteRecorder persists a routing basis (for example into the audit log). It
// is called exactly once with the final RouteResult. A nil recorder is allowed.
type RouteRecorder func(ctx context.Context, rec RouteResult) error

// ErrNilRouter is returned by Route when no router is supplied.
var ErrNilRouter = errors.New("fingerprint: router is required")

// Route resolves response to product fingerprints, falling back to the
// existing rule search on a miss.
//
// On a hit, Fallback is false and Basis summarises each match in table order.
// On a miss, the rule source is searched once with a one-line, 256-character
// query and a limit of 10; Fallback is true. With no source the result records
// that the fallback was unavailable.
//
// record, when non-nil, receives the final result exactly once and its error is
// returned; this keeps the allow path auditable. Errors from Match or Search
// are returned together with the result accumulated so far.
func Route(ctx context.Context, r Router, response string, source RuleSource, record RouteRecorder) (RouteResult, error) {
	result := RouteResult{}

	if r == nil {
		result.Fallback = true
		result.Basis = "fallback search unavailable"
		return finishRoute(ctx, result, record, ErrNilRouter)
	}

	matches, err := r.Match(ctx, response)
	if err != nil {
		result.Fallback = true
		result.Basis = "router error"
		return finishRoute(ctx, result, record, err)
	}
	if len(matches) > 0 {
		result.Matches = matches
		result.Fallback = false
		result.Basis = matchBasis(matches)
		return finishRoute(ctx, result, record, nil)
	}

	result.Fallback = true
	if strings.TrimSpace(response) == "" {
		// A blank response carries nothing to search for; calling Search with an
		// empty query would only invite the rule base to return arbitrary rules.
		result.Basis = "empty response"
		return finishRoute(ctx, result, record, nil)
	}
	if !sourceAvailable(source) {
		result.Basis = "fallback search unavailable"
		return finishRoute(ctx, result, record, nil)
	}
	result.Basis = "fallback search"
	rules, searchErr := source.Search(oneLine(response, fallbackQueryLimit), fallbackSearchLimit)
	result.Rules = rules
	return finishRoute(ctx, result, record, searchErr)
}

// sourceAvailable reports whether the fallback source can actually be called.
// A non-nil interface can still hold a typed nil pointer (for example a
// *patchintel.RuleBase that was never opened); calling a method on it would
// panic or misbehave, so it is treated as unavailable.
func sourceAvailable(source RuleSource) bool {
	if source == nil {
		return false
	}
	v := reflect.ValueOf(source)
	switch v.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return !v.IsNil()
	default:
		return true
	}
}

// finishRoute calls the recorder once and resolves which error to surface. The
// recorder error wins because a failed audit write is itself a failure.
func finishRoute(ctx context.Context, result RouteResult, record RouteRecorder, err error) (RouteResult, error) {
	if record != nil {
		if recErr := record(ctx, result); recErr != nil {
			return result, recErr
		}
	}
	return result, err
}

// matchBasis renders a deterministic, timestamp-free summary of the matches.
func matchBasis(matches []Match) string {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		name := m.Product
		if m.Version != "" {
			name += "/" + m.Version
		}
		parts = append(parts, fmt.Sprintf("match %s via keyword %q confidence=%.2f",
			name, m.SourceKeyword, m.Confidence))
	}
	return strings.Join(parts, "; ")
}

// oneLine collapses whitespace and truncates to limit runes, so the fallback
// search receives a single bounded line.
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if limit > 0 {
		runes := []rune(s)
		if len(runes) > limit {
			s = string(runes[:limit])
		}
	}
	return s
}
