package evidence

import (
	"regexp"
	"strings"
)

// redactionOrder is the stable order in which matched pattern names are
// reported, regardless of where they appear in the input.
var redactionOrder = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"Set-Cookie",
	"X-API-Key",
	"password",
	"api_key",
	"url_userinfo",
}

// urlUserinfoPattern matches the credential part of a URL authority, e.g.
// https://user:pass@host/x. The scheme is captured and preserved; everything
// between it and the @ is replaced so a URL cannot smuggle credentials into
// evidence, logs or the JEV request.
var urlUserinfoPattern = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s@]+@`)

// secretPattern is one independently applied redaction pattern. Names are
// collected per pattern so several secrets on the same line are all reported.
type secretPattern struct {
	name string
	re   *regexp.Regexp
}

// newHeaderPattern matches a colon-terminated header at a token boundary and
// captures the separator so it can be preserved while the value is replaced.
func newHeaderPattern(name string) *regexp.Regexp {
	return regexp.MustCompile(
		`(?im)(^|[^A-Za-z0-9_\-])(` + regexp.QuoteMeta(name) + `)([ \t]*:[ \t]*[^ \t\r\n][^\r\n]*)`)
}

// newKeyPattern matches an env-style key=value pair. The prefix excludes only
// alphanumerics, so '_' and '-' act as separators (DB_PASSWORD, my-api-key)
// while concatenated words such as "mypassword=" stay untouched.
func newKeyPattern(marker string) *regexp.Regexp {
	return regexp.MustCompile(
		`(?im)(^|[^A-Za-z0-9])(` + marker + `)([ \t]*=[ \t]*[^ \t\r\n][^\r\n]*)`)
}

// secretPatterns are applied one at a time. Header patterns require a
// token-boundary prefix and a colon-terminated header with a non-space value;
// key patterns require a non-alphanumeric prefix and '='.
var secretPatterns = []secretPattern{
	{name: "Authorization", re: newHeaderPattern("Authorization")},
	{name: "Proxy-Authorization", re: newHeaderPattern("Proxy-Authorization")},
	{name: "Cookie", re: newHeaderPattern("Cookie")},
	{name: "Set-Cookie", re: newHeaderPattern("Set-Cookie")},
	{name: "X-API-Key", re: newHeaderPattern("X-API-Key")},
	{name: "password", re: newKeyPattern("password")},
	{name: "api_key", re: newKeyPattern("api[-_]?key")},
}

// Redact replaces the values of recognized secrets with [REDACTED] and returns
// the canonical names of the patterns that matched, each once, in a stable
// order. Every pattern is scanned independently against the input, so a line
// carrying more than one secret (for example "Cookie: a; Authorization: b")
// reports both matches. It is conservative: text that merely resembles a
// marker (for example "--user=admin" or the word "password" in prose) is left
// unchanged.
func Redact(s string) (string, []string) {
	seen := make(map[string]bool, len(redactionOrder))
	for _, p := range secretPatterns {
		if p.re.MatchString(s) {
			seen[p.name] = true
		}
	}
	if urlUserinfoPattern.MatchString(s) {
		seen["url_userinfo"] = true
	}
	if len(seen) == 0 {
		return s, nil
	}

	out := s
	for _, p := range secretPatterns {
		out = redactWith(out, p.re)
	}
	out = urlUserinfoPattern.ReplaceAllString(out, "${1}[REDACTED]@")

	names := make([]string, 0, len(seen))
	for _, name := range redactionOrder {
		if seen[name] {
			names = append(names, name)
		}
	}
	return out, names
}

// redactWith replaces every value matched by re, preserving the prefix
// separator character, the header/key name, and the separator itself.
func redactWith(s string, re *regexp.Regexp) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range matches {
		if m[0] < last {
			continue
		}
		// Groups: prefix=m[2:3], name=m[4:5], rest=m[6:7].
		b.WriteString(s[last:m[0]])
		if m[3] > m[2] {
			b.WriteString(s[m[2]:m[3]])
		}
		b.WriteString(s[m[4]:m[5]])
		b.WriteString(redactedSeparator(s[m[6]:m[7]]))
		b.WriteString("[REDACTED]")
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactedSeparator keeps the separator (and any spaces around it) while the
// value that follows is replaced.
func redactedSeparator(rest string) string {
	sep := strings.IndexAny(rest, ":=")
	if sep < 0 {
		return rest
	}
	end := sep + 1
	for end < len(rest) && (rest[end] == ' ' || rest[end] == '\t') {
		end++
	}
	return rest[:end]
}

// mergeRedactionNames deduplicates names from several streams and returns them
// in the canonical redaction order.
func mergeRedactionNames(groups ...[]string) []string {
	seen := make(map[string]bool, len(redactionOrder))
	for _, group := range groups {
		for _, name := range group {
			seen[name] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for _, name := range redactionOrder {
		if seen[name] {
			out = append(out, name)
		}
	}
	return out
}
