// Package evidence defines the redacted, hashable, parseable envelope that
// carries pentest command evidence. Later reflex and dispatch stages embed an
// encoded Record inside human-readable observation-fact content, so the
// envelope must survive a round trip through arbitrary surrounding text.
//
// The package is intentionally offline-testable: it depends only on the
// standard library and never imports AIxVuln/Web or any Docker/LLM runtime.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalid is returned when a record does not satisfy the evidence
// contract: empty command, empty sandbox id, or a missing (negative) exit code.
var ErrInvalid = errors.New("evidence: invalid record")

const (
	// evidenceFenceInfo is the info string of the fenced block used to embed
	// the JSON record in human-readable text.
	evidenceFenceInfo  = "aix-evidence"
	evidenceOpenFence  = "```" + evidenceFenceInfo + "\n"
	evidenceCloseFence = "\n```"
)

// Record is a single piece of command evidence. Stdout and Stderr are already
// redacted and truncated by the time a Record leaves Capture.
type Record struct {
	Command    string    `json:"command"`
	ExitCode   int       `json:"exit_code"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
	SandboxID  string    `json:"sandbox_id"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	OutputHash string    `json:"output_hash"`
	Truncated  bool      `json:"truncated"`
	Redacted   []string  `json:"redacted"`
}

// Validate rejects records that cannot represent captured evidence. It is
// fail-closed: a blank command, blank sandbox id, or negative exit code is
// ErrInvalid. Exit code zero is valid (a successful command is evidence too).
func (r Record) Validate() error {
	if strings.TrimSpace(r.Command) == "" {
		return ErrInvalid
	}
	if strings.TrimSpace(r.SandboxID) == "" {
		return ErrInvalid
	}
	if r.ExitCode < 0 {
		return ErrInvalid
	}
	return nil
}

// Encode renders the record as a fenced aix-evidence block. The compact JSON
// body means no literal newline can appear inside it, so Parse can reliably
// locate the closing fence.
func (r Record) Encode() string {
	data, _ := json.Marshal(r) // Record is plain data; marshal cannot fail.
	return "\n" + evidenceOpenFence + string(data) + evidenceCloseFence + "\n"
}

// Parse scans content for the first aix-evidence block. It reports whether a
// block was present, so callers can distinguish "no evidence" from "bad
// evidence":
//
//   - no block                      -> (Record{}, false, nil)
//   - block present, JSON malformed -> (Record{}, true, wrapped decode error)
//   - block present, record invalid -> (Record{}, true, wrapped ErrInvalid)
//   - block present and valid       -> (record, true, nil)
func Parse(content string) (Record, bool, error) {
	start := strings.Index(content, evidenceOpenFence)
	if start < 0 {
		return Record{}, false, nil
	}
	rest := content[start+len(evidenceOpenFence):]
	end := strings.Index(rest, evidenceCloseFence)
	if end < 0 {
		return Record{}, true, fmt.Errorf("evidence: malformed evidence block: missing closing fence")
	}

	var rec Record
	if err := json.Unmarshal([]byte(rest[:end]), &rec); err != nil {
		return Record{}, true, fmt.Errorf("evidence: decode evidence block: %w", err)
	}
	if err := rec.Validate(); err != nil {
		return Record{}, true, fmt.Errorf("evidence: decoded record invalid: %w", err)
	}
	return rec, true, nil
}

// outputDigest is the fixed canonical shape hashed by outputHash. Using a
// struct (never a map) keeps field order and JSON output deterministic.
type outputDigest struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// outputHash returns the lowercase hex SHA-256 of the canonical JSON digest of
// the stored (already redacted and truncated) output.
func outputHash(exitCode int, stdout, stderr string) string {
	data, _ := json.Marshal(outputDigest{ExitCode: exitCode, Stdout: stdout, Stderr: stderr})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
