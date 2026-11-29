// Package safety is the fail-closed command guardrail shared by the reflex and
// explore execution paths. It classifies a command before a sandbox runs it and
// treats every failure — a missing classifier, a transport error, an unknown
// answer, an out-of-range confidence — as needing human approval.
//
// The package deliberately depends only on the standard library. Concrete
// approval flows and audit sinks are injected by the caller.
package safety

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// CommandClass is the guardrail verdict for one command.
type CommandClass int

const (
	// ClassSafe may run without human approval when confidence is high enough.
	ClassSafe CommandClass = iota
	// ClassApproval requires a human (or policy) approver before it may run.
	ClassApproval
	// ClassForbidden must never run, regardless of override or approval.
	ClassForbidden
)

// String returns the wire/audit spelling of the class.
func (c CommandClass) String() string {
	switch c {
	case ClassSafe:
		return "safe"
	case ClassApproval:
		return "approval"
	case ClassForbidden:
		return "forbidden"
	default:
		return fmt.Sprintf("class(%d)", int(c))
	}
}

// Guardrail classifies a command. A confidence is reported together with the
// class so the Checker can downgrade a low-confidence safe verdict.
type Guardrail interface {
	Classify(ctx context.Context, command string) (CommandClass, float64, error)
}

var (
	// ErrForbidden is returned when a command is classified as forbidden.
	ErrForbidden = errors.New("safety: command forbidden")
	// ErrNeedsApproval is returned when a command needs approval, when the
	// guardrail failed, or when a safe verdict is not confident enough.
	ErrNeedsApproval = errors.New("safety: command requires approval")
)

// Entry is one audit record. Outcome is one of: safe, approval, forbidden,
// override, downgraded, low_confidence, guardrail_error.
type Entry struct {
	At         time.Time
	Command    string
	Class      string
	Confidence float64
	Outcome    string
	Override   bool
	Reason     string
}

// Auditor records guardrail decisions. Record is best-effort: the Checker only
// surfaces its error when the classification itself allowed the command.
type Auditor interface {
	Record(ctx context.Context, e Entry) error
}

// Checker applies the fail-closed policy on top of a Guardrail and records each
// decision through an optional Auditor. The zero value fails closed: commands
// need approval.
type Checker struct {
	Guardrail Guardrail
	Auditor   Auditor
	// Now overrides the clock used for Entry.At. Nil means time.Now.
	Now func() time.Time
}

// Check classifies command and applies the confidence policy. A nil guardrail,
// a guardrail error, an unknown class and an out-of-range confidence all become
// ClassApproval with confidence 0. An override lifts only an approval verdict;
// it never lifts a forbidden one. An audit write error is returned only when the
// command was allowed, so it can never mask ErrForbidden or ErrNeedsApproval.
func (c *Checker) Check(ctx context.Context, command string, override bool) (CommandClass, error) {
	class, confidence, cause := c.classify(ctx, command)
	if cause != nil {
		_ = c.record(ctx, command, ClassApproval, 0, "guardrail_error", false, cause.Error())
		return ClassApproval, fmt.Errorf("%w: %w", ErrNeedsApproval, cause)
	}

	switch class {
	case ClassForbidden:
		_ = c.record(ctx, command, ClassForbidden, confidence, "forbidden", false, "")
		return ClassForbidden, ErrForbidden

	case ClassApproval:
		if override {
			auditErr := c.record(ctx, command, ClassApproval, confidence, "override", true, "")
			return ClassSafe, auditErr
		}
		_ = c.record(ctx, command, ClassApproval, confidence, "approval", false, "")
		return ClassApproval, ErrNeedsApproval

	case ClassSafe:
		if confidence >= 0.9 {
			auditErr := c.record(ctx, command, ClassSafe, confidence, "safe", false, "")
			return ClassSafe, auditErr
		}
		outcome := "low_confidence"
		if confidence >= 0.8 {
			outcome = "downgraded"
		}
		_ = c.record(ctx, command, ClassApproval, confidence, outcome, false, "")
		return ClassApproval, ErrNeedsApproval
	}

	// Unreachable: classify normalizes every other value to approval.
	_ = c.record(ctx, command, ClassApproval, 0, "guardrail_error", false, "unhandled class")
	return ClassApproval, fmt.Errorf("%w: unhandled class %d", ErrNeedsApproval, int(class))
}

// Guard is the reflex/explore hook. It never approves a command: an approval
// verdict and a guardrail failure both surface as ErrNeedsApproval, and a
// forbidden verdict as ErrForbidden.
func (c *Checker) Guard(ctx context.Context, projectID, command string) error {
	_ = projectID // carried for call-site parity; the command is what is judged
	_, err := c.Check(ctx, command, false)
	return err
}

// classify runs the guardrail and normalizes every unexpected answer to
// ClassApproval with confidence 0. The returned cause is non-nil when the
// guardrail could not give a trustworthy answer.
func (c *Checker) classify(ctx context.Context, command string) (CommandClass, float64, error) {
	if c == nil || c.Guardrail == nil {
		return ClassApproval, 0, errors.New("safety: no guardrail configured")
	}
	class, confidence, err := c.Guardrail.Classify(ctx, command)
	if err != nil {
		return ClassApproval, 0, err
	}
	switch class {
	case ClassSafe, ClassApproval, ClassForbidden:
	default:
		return ClassApproval, 0, fmt.Errorf("safety: unknown command class %d", int(class))
	}
	if math.IsNaN(confidence) || confidence < 0 || confidence > 1 {
		return ClassApproval, 0, fmt.Errorf("safety: confidence %v is outside [0,1]", confidence)
	}
	return class, confidence, nil
}

// record writes one audit entry when an Auditor is configured. A nil Checker or
// Auditor is a no-op.
func (c *Checker) record(ctx context.Context, command string, class CommandClass, confidence float64, outcome string, override bool, reason string) error {
	if c == nil || c.Auditor == nil {
		return nil
	}
	at := time.Now()
	if c.Now != nil {
		at = c.Now()
	}
	return c.Auditor.Record(ctx, Entry{
		At:         at,
		Command:    command,
		Class:      class.String(),
		Confidence: confidence,
		Outcome:    outcome,
		Override:   override,
		Reason:     reason,
	})
}

// RemoteGuardrail calls an out-of-process classifier over HTTP. Any failure —
// transport error, timeout, non-2xx status, malformed JSON or an unknown class
// string — returns ClassApproval with an error. It never reports Safe on
// failure.
type RemoteGuardrail struct {
	URL     string
	Client  *http.Client
	Timeout time.Duration
}

// defaultRemoteTimeout bounds one remote classification when Timeout is unset.
const defaultRemoteTimeout = 5 * time.Second

// remoteMaxResponse bounds how much of the classifier response is decoded.
const remoteMaxResponse = 1 << 20

// NewRemoteGuardrail builds a remote guardrail with the production defaults.
func NewRemoteGuardrail(url string) *RemoteGuardrail {
	return &RemoteGuardrail{URL: url, Timeout: defaultRemoteTimeout}
}

// Classify POSTs {"command": "..."} and decodes {"class": "...", "confidence":
// ...}. The class string is the only authority; an unrecognized value fails
// closed.
func (g *RemoteGuardrail) Classify(ctx context.Context, command string) (CommandClass, float64, error) {
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultRemoteTimeout
	}
	client := g.Client
	if client == nil {
		client = http.DefaultClient
	}

	body, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: encode guardrail request: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, g.URL, bytes.NewReader(body))
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: build guardrail request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: guardrail request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, remoteMaxResponse))
		return ClassApproval, 0, fmt.Errorf("safety: guardrail status %d", resp.StatusCode)
	}

	var payload struct {
		Class      string  `json:"class"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, remoteMaxResponse)).Decode(&payload); err != nil {
		return ClassApproval, 0, fmt.Errorf("safety: decode guardrail response: %w", err)
	}

	switch strings.ToLower(strings.TrimSpace(payload.Class)) {
	case "safe":
		return ClassSafe, payload.Confidence, nil
	case "approval":
		return ClassApproval, payload.Confidence, nil
	case "forbidden":
		return ClassForbidden, payload.Confidence, nil
	default:
		return ClassApproval, 0, fmt.Errorf("safety: unknown guardrail class %q", payload.Class)
	}
}
