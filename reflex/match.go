package reflex

import (
	"context"
	"errors"
	"strings"

	"AIxVuln/graph"
)

// Matcher resolves a structural signature to the active reflex that applies to
// it. A nil result is a miss; an error is treated by the executor as a miss
// (log and fall back), never as a project failure.
type Matcher interface {
	Match(ctx context.Context, projectID, signature string) (*Reflex, error)
}

// ApplyFunc writes one successful reflex outcome back to the graph. It is
// injected by dispatch so the reflex package stays independent of the graph
// protocol.
type ApplyFunc func(ctx context.Context, p graph.Project, out Outcome) error

// CompletionFunc is the completion judgement gate. It reports whether the
// reflex outcome may be written; an error or done=false rejects the outcome.
type CompletionFunc func(ctx context.Context, out Outcome) (done bool, err error)

// ErrParityMismatch reports that a reflex outcome did not reproduce the graph
// state the LLM path would have produced. The executor quarantines immediately
// because a mismatch is a correctness failure, not a transient one.
var ErrParityMismatch = errors.New("reflex: replay parity mismatch")

// ErrAlreadyClaimed reports that another worker already owns the target intent.
// A reflex outcome must never overwrite that claim or be counted as a hit; the
// executor records the run as a conflict and stops without an LLM fallback.
var ErrAlreadyClaimed = errors.New("reflex: intent already claimed")

// storeMatcher resolves signatures through the SQLite catalog.
type storeMatcher struct {
	store *Store
}

// NewMatcher returns a Store-backed Matcher. A nil store (or a blank
// signature) always misses, so an embedder can disable matching by passing nil.
func NewMatcher(store *Store) Matcher {
	return &storeMatcher{store: store}
}

func (m *storeMatcher) Match(ctx context.Context, projectID, signature string) (*Reflex, error) {
	if m == nil || m.store == nil || strings.TrimSpace(signature) == "" {
		return nil, nil
	}
	return m.store.Active(ctx, signature)
}

// Store exposes the underlying catalog for the executor's run accounting. It
// is not part of Matcher so alternative matchers need not implement it.
func (m *storeMatcher) Store() *Store {
	if m == nil {
		return nil
	}
	return m.store
}
