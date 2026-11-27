package evidence

import (
	"regexp"
	"strings"
)

// redactionOrder is the stable order in which matched pattern names are
// reported, regardless of where they appear in the input.
var redactionOrder = []string{"Authorization", "Cookie", "Set-Cookie", "password", "api_key"}

// redactPattern matches two families of secrets:
//
//   - header form (case-insensitive): Set-Cookie, Authorization, Cookie,
//     whose value runs to the end of the line;
//   - key form (case-insensitive): password= and api_key=/apikey=, whose
//     value runs to the end of the line.
//
// The leading (^|[^A-Za-z0-9_-]) / (^|[^A-Za-z0-9_]) groups are captured so
// the separator character is preserved and so a short name such as "Cookie"
// cannot match inside "Set-Cookie" (the '-' is not an allowed prefix). Both
// require at least one non-space value character, which keeps prose such as
// "the password must be strong" and --user=admin untouched.
var redactPattern = regexp.MustCompile(
	`(?im)(^|[^A-Za-z0-9_\-])(Set-Cookie|Authorization|Cookie)([ \t]*:[ \t]*[^ \t\r\n][^\r\n]*)` +
		`|` +
		`(^|[^A-Za-z0-9_])(password|api_?key)([ \t]*=[ \t]*[^ \t\r\n][^\r\n]*)`)

// Redact replaces the values of recognized secrets with [REDACTED] and returns
// the canonical names of the patterns that matched, each once, in a stable
// order. It is conservative: text that merely resembles a marker (for example
// "--user=admin" or the word "password" in prose) is left unchanged.
func Redact(s string) (string, []string) {
	matches := redactPattern.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, nil
	}

	var b strings.Builder
	b.Grow(len(s))
	last := 0
	seen := make(map[string]bool, len(redactionOrder))

	for _, m := range matches {
		// FindAllStringSubmatchIndex yields [full, g1, g2, g3, g4, g5, g6]
		// as index pairs. Group 2 is the header name, group 5 the key name.
		var prefixStart, prefixEnd, nameStart, nameEnd, restStart, restEnd int
		var canonical string
		if m[4] >= 0 { // header branch matched
			prefixStart, prefixEnd = m[2], m[3]
			nameStart, nameEnd = m[4], m[5]
			restStart, restEnd = m[6], m[7]
			canonical = canonicalHeaderName(s[nameStart:nameEnd])
		} else { // key branch matched
			prefixStart, prefixEnd = m[8], m[9]
			nameStart, nameEnd = m[10], m[11]
			restStart, restEnd = m[12], m[13]
			canonical = canonicalKeyName(s[nameStart:nameEnd])
		}

		b.WriteString(s[last:m[0]])
		if prefixEnd > prefixStart {
			b.WriteString(s[prefixStart:prefixEnd])
		}
		b.WriteString(s[nameStart:nameEnd])
		b.WriteString(redactedSeparator(s[restStart:restEnd]))
		b.WriteString("[REDACTED]")
		seen[canonical] = true
		last = m[1]
	}
	b.WriteString(s[last:])

	names := make([]string, 0, len(seen))
	for _, name := range redactionOrder {
		if seen[name] {
			names = append(names, name)
		}
	}
	return b.String(), names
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

func canonicalHeaderName(name string) string {
	switch strings.ToLower(name) {
	case "set-cookie":
		return "Set-Cookie"
	case "authorization":
		return "Authorization"
	default:
		return "Cookie"
	}
}

func canonicalKeyName(name string) string {
	if strings.Contains(strings.ToLower(name), "api") {
		return "api_key"
	}
	return "password"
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
