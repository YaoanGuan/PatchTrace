package evidence

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ExecFunc runs a command inside a sandbox and returns its captured streams
// and exit code. The sandbox is identified separately by Capture, which takes
// the sandbox id as an explicit argument.
type ExecFunc func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)

const (
	// maxStreamBytes is the per-stream cap above which output is truncated.
	maxStreamBytes = 32 * 1024
	// halfStreamBytes is the amount kept from each end of an oversized stream.
	halfStreamBytes = 16 * 1024
)

// Capture executes command through exec and records the result as a validated
// evidence Record. Secrets are redacted, oversized streams are truncated, and
// OutputHash is computed over the exact stored output.
//
// Invalid input (nil exec, blank command, blank sandbox id) is rejected with
// ErrInvalid before exec is called. An exec failure is propagated and never
// produces a fabricated record. A non-zero exit code returned with a nil error
// is valid evidence.
func Capture(ctx context.Context, exec ExecFunc, projectID, sandboxID, command, workdir string, timeout time.Duration) (Record, error) {
	if exec == nil {
		return Record{}, fmt.Errorf("%w: exec function is required", ErrInvalid)
	}
	if strings.TrimSpace(command) == "" {
		return Record{}, fmt.Errorf("%w: command is required", ErrInvalid)
	}
	if strings.TrimSpace(sandboxID) == "" {
		return Record{}, fmt.Errorf("%w: sandbox id is required", ErrInvalid)
	}

	started := time.Now()
	stdout, stderr, exitCode, err := exec(ctx, projectID, command, workdir, timeout)
	ended := time.Now()
	if err != nil {
		// Redact before echoing the command: a failing command may itself
		// carry credentials that must not leak into logs.
		safeCommand, _ := Redact(command)
		return Record{}, fmt.Errorf("evidence: execute %q: %w", safeCommand, err)
	}

	rec, err := NewRecord(command, stdout, stderr, sandboxID, exitCode, started, ended)
	if err != nil {
		return Record{}, fmt.Errorf("evidence: captured record is invalid: %w", err)
	}
	return rec, nil
}

// NewRecord normalizes already-captured command output into the same validated,
// redacted, truncated and hashed Record shape Capture returns. It is used by
// callers that run commands through a background session instead of Capture.
func NewRecord(command, stdout, stderr, sandboxID string, exitCode int, started, ended time.Time) (Record, error) {
	if strings.TrimSpace(command) == "" {
		return Record{}, fmt.Errorf("%w: command is required", ErrInvalid)
	}
	if strings.TrimSpace(sandboxID) == "" {
		return Record{}, fmt.Errorf("%w: sandbox id is required", ErrInvalid)
	}
	if exitCode < 0 {
		return Record{}, fmt.Errorf("%w: exit code must be non-negative", ErrInvalid)
	}

	command, commandRedacted := Redact(command)
	stdout, stdoutRedacted := Redact(stdout)
	stderr, stderrRedacted := Redact(stderr)

	stdout, stdoutTruncated := truncateStream(stdout)
	stderr, stderrTruncated := truncateStream(stderr)

	rec := Record{
		Command:    command,
		ExitCode:   exitCode,
		Stdout:     stdout,
		Stderr:     stderr,
		SandboxID:  sandboxID,
		StartedAt:  started,
		EndedAt:    ended,
		OutputHash: outputHash(exitCode, stdout, stderr),
		Truncated:  stdoutTruncated || stderrTruncated,
		Redacted:   mergeRedactionNames(commandRedacted, stdoutRedacted, stderrRedacted),
	}
	if err := rec.Validate(); err != nil {
		return Record{}, fmt.Errorf("evidence: invalid record: %w", err)
	}
	return rec, nil
}

// truncateStream caps a stream at maxStreamBytes by keeping the leading and
// trailing halfStreamBytes joined by a marker recording how many bytes were
// dropped.
func truncateStream(s string) (string, bool) {
	if len(s) <= maxStreamBytes {
		return s, false
	}
	head := s[:halfStreamBytes]
	tail := s[len(s)-halfStreamBytes:]
	removed := len(s) - 2*halfStreamBytes
	marker := fmt.Sprintf("\n...[truncated %d bytes]...\n", removed)
	return head + marker + tail, true
}
