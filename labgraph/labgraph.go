// Package labgraph is the bridge between the legacy lab pipeline (v2 agents,
// sandboxes, DecisionBrain) and the v3 provenance graph and safety controls.
//
// The package is process-global and configured by main once the graph lane is
// active. When it is not configured every hook is a pass-through, so the v2
// lab pipeline keeps working unchanged. When it is configured:
//
//   - EnsureProject creates or returns the graph project for a lab ID.
//   - GuardCommand runs sandbox commands through the v3 fail-closed guardrail.
//   - AdmitPOC runs POC scripts through the v3 engagement POC gate.
//   - RecordObservation / RecordExploitIdea / RecordFinding append facts to
//     the provenance graph through the normal intent protocol.
package labgraph

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"AIxVuln/evidence"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/safety"
)

const (
	// Creator and Worker identify graph writes made by this bridge.
	Creator = "labgraph"
	Worker  = "labgraph.v2"
	// intentLease is the lease taken while a short-lived bridge intent is
	// concluded. All bridge intents are declared, claimed and concluded within
	// one call, so the lease only guards against a crashed process.
	intentLease = 30 * time.Second
)

// Config holds the process-global dependencies injected by main.
type Config struct {
	// Client is the graph protocol client. Nil disables graph writes.
	Client graphserver.Client
	// Checker is the v3 fail-closed command guardrail. Nil means the guardrail
	// is disabled; a non-nil Checker with a nil Guardrail fails closed.
	Checker *safety.Checker
	// POCGate is the v3 engagement POC gate. Nil uses the zero value gate
	// (default rule classifier).
	POCGate *safety.POCGate
	// EngagementMode is the v3 engagement mode ("validation" or "full"). Any
	// other value fails closed for POCs.
	EngagementMode string
}

var (
	mu      sync.RWMutex
	current *Config
)

// Configure installs the process-global bridge configuration.
func Configure(cfg Config) {
	cp := cfg
	mu.Lock()
	current = &cp
	mu.Unlock()
}

// Reset clears the configuration. It is intended for tests and shutdown.
func Reset() {
	mu.Lock()
	current = nil
	mu.Unlock()
}

func snapshot() *Config {
	mu.RLock()
	defer mu.RUnlock()
	if current == nil {
		return nil
	}
	cp := *current
	return &cp
}

// Enabled reports whether the bridge has been configured.
func Enabled() bool { return snapshot() != nil }

// Spec describes the graph project backing one lab.
type Spec struct {
	ID               string
	Title            string
	Origin           string
	Goal             string
	BootstrapEnabled bool
	// Hints are deduplicated against the existing graph snapshot.
	Hints []string
}

// EnsureProject creates the graph project for spec.ID when it does not exist
// and appends any hints not already present. Existing projects are preserved:
// their title, origin and goal are never rewritten, so restarts keep the
// original task context. It returns the project ID.
func EnsureProject(ctx context.Context, spec Spec) (string, error) {
	cfg := snapshot()
	if cfg == nil || cfg.Client == nil {
		return "", errors.New("labgraph: not configured")
	}
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return "", errors.New("labgraph: project id is required")
	}
	_, err := cfg.Client.GetProject(ctx, id)
	switch {
	case err == nil:
		// Existing project: only add missing hints.
	case errors.Is(err, graph.ErrNotFound):
		if _, err := cfg.Client.CreateProject(ctx, graph.Project{
			ID:               id,
			Title:            spec.Title,
			Origin:           spec.Origin,
			Goal:             spec.Goal,
			BootstrapEnabled: spec.BootstrapEnabled,
		}); err != nil && !errors.Is(err, graph.ErrConflict) {
			return "", fmt.Errorf("labgraph: create project %s: %w", id, err)
		}
	default:
		return "", fmt.Errorf("labgraph: get project %s: %w", id, err)
	}

	for _, hint := range spec.Hints {
		if err := addHintIfMissing(ctx, cfg.Client, id, hint); err != nil {
			return "", err
		}
	}
	return id, nil
}

// nodeLister is an optional client capability exposed by *graph.Store. It
// lets hint dedupe compare exact hint contents instead of searching YAML text,
// which breaks for multiline hints rendered as block scalars.
type nodeLister interface {
	Nodes(ctx context.Context, projectID string) ([]graph.Node, error)
}

// addHintIfMissing records content as a hint unless the project already has an
// identical hint.
func addHintIfMissing(ctx context.Context, client graphserver.Client, projectID, content string) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	if lister, ok := client.(nodeLister); ok {
		nodes, err := lister.Nodes(ctx, projectID)
		if err != nil {
			return fmt.Errorf("labgraph: list nodes for %s: %w", projectID, err)
		}
		for _, n := range nodes {
			if n.Kind == "hint" && strings.TrimSpace(n.Content) == content {
				return nil
			}
		}
	} else {
		export, err := client.ExportYAML(ctx, projectID)
		if err != nil {
			return fmt.Errorf("labgraph: export project %s: %w", projectID, err)
		}
		if strings.Contains(export, content) {
			return nil
		}
	}
	if _, err := client.AddHint(ctx, projectID, content, Creator); err != nil {
		return fmt.Errorf("labgraph: add hint to %s: %w", projectID, err)
	}
	return nil
}

// GuardCommand applies the v3 fail-closed guardrail before a sandbox command
// runs. It never overrides a verdict: forbidden and approval-needed commands
// return the safety sentinel errors. When the bridge is not configured it is a
// pass-through.
func GuardCommand(ctx context.Context, command string) error {
	cfg := snapshot()
	if cfg == nil {
		return nil
	}
	if cfg.Checker != nil {
		class, err := cfg.Checker.Check(ctx, command, false)
		if err != nil {
			return err
		}
		if class != safety.ClassSafe {
			return fmt.Errorf("%w: command classified as %s", safety.ErrNeedsApproval, class)
		}
	}
	// The engagement POC gate grades the command text itself, mirroring the
	// v3 explore path where commands are inline shells rather than named files.
	// A nil gate means POC safety filtering is not enabled.
	if cfg.POCGate != nil {
		if _, err := cfg.POCGate.Admit(ctx, command, command, cfg.EngagementMode, false); err != nil {
			return err
		}
	}
	return nil
}

// AdmitPOC applies the v3 engagement POC gate before a POC script is written
// or executed. When the bridge is not configured it is a pass-through. When
// it is configured, a missing engagement mode fails closed.
func AdmitPOC(ctx context.Context, path, content string, override bool) error {
	cfg := snapshot()
	if cfg == nil {
		return nil
	}
	gate := cfg.POCGate
	if gate == nil {
		gate = &safety.POCGate{}
	}
	_, err := gate.Admit(ctx, path, content, cfg.EngagementMode, override)
	return err
}

// RecordObservation appends a sandbox command evidence record as an
// observation fact derived from the project goal. The record is re-normalized
// so secrets are redacted before the fact is written.
func RecordObservation(ctx context.Context, projectID string, rec evidence.Record) (graph.Node, error) {
	cfg := snapshot()
	if cfg == nil || cfg.Client == nil {
		return graph.Node{}, errors.New("labgraph: not configured")
	}
	if err := rec.Validate(); err != nil {
		return graph.Node{}, fmt.Errorf("labgraph: invalid evidence record: %w", err)
	}
	normalized, err := evidence.NewRecord(rec.Command, rec.Stdout, rec.Stderr, rec.SandboxID, rec.ExitCode, rec.StartedAt, rec.EndedAt)
	if err != nil {
		return graph.Node{}, fmt.Errorf("labgraph: normalize evidence record: %w", err)
	}
	content := fmt.Sprintf("沙箱命令证据: %s\n退出码: %d\n沙箱: %s\n%s",
		normalized.Command, normalized.ExitCode, normalized.SandboxID, normalized.Encode())
	return addFactViaIntent(ctx, cfg.Client, projectID, "observation",
		"记录沙箱命令证据: "+normalized.Command, content)
}

// RecordExploitIdea appends an exploit_idea fact derived from the project
// goal. DecisionBrain candidate and confirmed idea submissions use it to keep
// v2 exploit state visible in the provenance graph.
func RecordExploitIdea(ctx context.Context, projectID, content string) (graph.Node, error) {
	return recordFact(ctx, projectID, "exploit_idea", content)
}

// RecordFinding appends a finding fact derived from the project goal.
func RecordFinding(ctx context.Context, projectID, content string) (graph.Node, error) {
	return recordFact(ctx, projectID, "finding", content)
}

func recordFact(ctx context.Context, projectID, factType, content string) (graph.Node, error) {
	cfg := snapshot()
	if cfg == nil || cfg.Client == nil {
		return graph.Node{}, errors.New("labgraph: not configured")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return graph.Node{}, errors.New("labgraph: fact content is required")
	}
	intentContent := fmt.Sprintf("记录 %s: %s", factType, firstLine(content))
	return addFactViaIntent(ctx, cfg.Client, projectID, factType, intentContent, content)
}

// AddHint records an out-of-band hint on an existing project, skipping content
// already present in the graph snapshot.
func AddHint(ctx context.Context, projectID, content string) error {
	cfg := snapshot()
	if cfg == nil || cfg.Client == nil {
		return errors.New("labgraph: not configured")
	}
	return addHintIfMissing(ctx, cfg.Client, projectID, content)
}

func addFactViaIntent(ctx context.Context, client graphserver.Client, projectID, factType, intentContent, factContent string) (graph.Node, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return graph.Node{}, errors.New("labgraph: project id is required")
	}
	intent, err := client.DeclareIntent(ctx, projectID, graph.Node{
		Content: intentContent,
		From:    []string{"origin"},
		Creator: Creator,
	})
	if err != nil {
		return graph.Node{}, fmt.Errorf("labgraph: declare %s intent: %w", factType, err)
	}
	if _, err := client.ClaimIntent(ctx, projectID, intent.ID, Worker, intentLease); err != nil {
		return graph.Node{}, fmt.Errorf("labgraph: claim %s intent %s: %w", factType, intent.ID, err)
	}
	fact, _, err := client.ConcludeIntent(ctx, projectID, intent.ID, Worker, factContent, factType)
	if err != nil {
		return graph.Node{}, fmt.Errorf("labgraph: conclude %s intent %s: %w", factType, intent.ID, err)
	}
	return fact, nil
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	const maxRunes = 120
	runes := []rune(s)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}
