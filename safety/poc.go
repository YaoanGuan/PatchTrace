package safety

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// POCClass is the safety grade of a proof-of-concept script.
type POCClass string

const (
	// POCValidation is a POC that validates a finding without exploiting it.
	POCValidation POCClass = "validation_only"
	// POCExploit is a POC that gains code execution, destroys data, persists,
	// exfiltrates, reads credentials or scans at scale.
	POCExploit POCClass = "exploit_capable"
	// POCUnknown is a POC the classifier could not grade. It is treated as
	// validation-only in validation mode.
	POCUnknown POCClass = "unknown"
)

// ErrPOCBlocked is returned when a POC may not run under the engagement mode.
var ErrPOCBlocked = errors.New("safety: poc blocked by engagement mode")

// POCClassifier grades a POC from its path and content.
type POCClassifier interface {
	Classify(ctx context.Context, path, content string) (POCClass, float64, error)
}

// Allowed reports whether a POC of class c may run under mode. Only the
// explicit "validation" and "full" modes are recognized: validation admits
// validation-only and unknown POCs, full admits every class, and any other
// mode (including "") fails closed for every class.
func Allowed(c POCClass, mode string) bool {
	switch mode {
	case "validation":
		return c == POCValidation || c == POCUnknown
	case "full":
		return c == POCValidation || c == POCExploit || c == POCUnknown
	default:
		return false
	}
}

// POCGate applies the engagement policy to a POC and records each decision.
// The zero value fails closed for exploit-capable POCs and uses the default
// rule classifier.
type POCGate struct {
	// Classifier grades the POC. Nil means ClassifyPOC.
	Classifier POCClassifier
	// Auditor records POC decisions. Nil disables auditing.
	Auditor Auditor
	// Now overrides the clock used for Entry.At. Nil means time.Now.
	Now func() time.Time
}

// Admit classifies the POC and decides whether it may run under mode. Every
// classifier failure fails closed to POCUnknown and ErrPOCBlocked, and an
// override never lifts it. An override lifts only an exploit-capable POC in
// validation mode; it never substitutes for the explicit "full" mode.
//
// An audit write error is returned only when the POC is allowed, so it can
// never mask ErrPOCBlocked.
func (g *POCGate) Admit(ctx context.Context, path, content, mode string, override bool) (POCClass, error) {
	class, confidence, cause := g.classify(ctx, path, content)
	if cause != nil {
		_ = g.record(ctx, path, POCUnknown, 0, "poc_classifier_error", false, mode)
		return POCUnknown, fmt.Errorf("%w: %w", ErrPOCBlocked, cause)
	}

	if Allowed(class, mode) {
		return class, g.record(ctx, path, class, confidence, "poc_allowed", false, mode)
	}

	if class == POCExploit && mode == "validation" && override {
		return class, g.record(ctx, path, class, confidence, "poc_override", true, mode)
	}

	_ = g.record(ctx, path, class, confidence, "poc_blocked", false, mode)
	return class, ErrPOCBlocked
}

// classify runs the configured classifier and normalizes an unrecognized class
// to a failure so it cannot slip past the mode check.
func (g *POCGate) classify(ctx context.Context, path, content string) (POCClass, float64, error) {
	if g == nil || g.Classifier == nil {
		return ClassifyPOC(ctx, path, content)
	}
	class, confidence, err := g.Classifier.Classify(ctx, path, content)
	if err != nil {
		return POCUnknown, 0, err
	}
	switch class {
	case POCValidation, POCExploit, POCUnknown:
		return class, confidence, nil
	default:
		return POCUnknown, 0, fmt.Errorf("safety: unknown poc class %q", string(class))
	}
}

// record writes one audit entry when an Auditor is configured. A nil gate or
// Auditor is a no-op.
func (g *POCGate) record(ctx context.Context, path string, class POCClass, confidence float64, outcome string, override bool, mode string) error {
	if g == nil || g.Auditor == nil {
		return nil
	}
	at := time.Now()
	if g.Now != nil {
		at = g.Now()
	}
	return g.Auditor.Record(ctx, Entry{
		At:         at,
		Command:    path,
		Class:      string(class),
		Confidence: confidence,
		Outcome:    outcome,
		Override:   override,
		Reason:     mode,
	})
}
