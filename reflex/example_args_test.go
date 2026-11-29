package reflex

import (
	"strings"
	"testing"

	"AIxVuln/decision"
)

// TestExampleForIncludesRedactedArgs pins the I2 generation-prompt change: the
// de-identified example carries an args block so the model knows the `a` shape,
// but a credential in a URL is redacted before it leaves the process.
func TestExampleForIncludesRedactedArgs(t *testing.T) {
	record := decision.Record{Claim: decision.Claim{
		Content:  "probe the target",
		Features: map[string]any{"intent_class": "gap"},
		Args: map[string]any{
			"url":          "http://alice:hunter2@target.test/",
			"intent_class": "gap",
		},
	}}

	example := exampleFor(record)
	if !strings.Contains(example, "args:") {
		t.Fatalf("example = %q, want an args block", example)
	}
	if strings.Contains(example, "hunter2") {
		t.Fatalf("example = %q, leaked the URL credential", example)
	}
	if !strings.Contains(example, "[REDACTED]") {
		t.Fatalf("example = %q, want the redaction marker", example)
	}
	if !strings.Contains(example, `"intent_class":"gap"`) {
		t.Fatalf("example = %q, want the structural arg preserved", example)
	}
}
