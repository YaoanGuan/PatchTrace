package taskManager

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"AIxVuln/dockerManager"
	"AIxVuln/evidence"
	"AIxVuln/graph"
	"AIxVuln/labgraph"
	"AIxVuln/safety"
)

type fixedGuardrail struct {
	class      safety.CommandClass
	confidence float64
}

func (g fixedGuardrail) Classify(ctx context.Context, command string) (safety.CommandClass, float64, error) {
	return g.class, g.confidence, nil
}

func TestStartSandboxBackgroundProcessAppliesGuardrail(t *testing.T) {
	projectName := "bg-sandbox-guard"
	projects = NewProjectS()
	SetSandbox(projectName, &dockerManager.Sandbox{ContainerId: "sb-guard"})
	t.Cleanup(func() {
		labgraph.Reset()
		RemoveSandbox(projectName)
		CloseBackgroundProcesses(projectName)
	})
	labgraph.Configure(labgraph.Config{
		EngagementMode: "validation",
		Checker: &safety.Checker{
			Guardrail: fixedGuardrail{class: safety.ClassForbidden},
		},
	})

	_, err := StartSandboxBackgroundProcess(BackgroundProcessStartOptions{
		ProjectName: projectName,
		Command:     "rm -rf /",
	})
	if !errors.Is(err, safety.ErrForbidden) {
		t.Fatalf("err = %v, want safety.ErrForbidden", err)
	}
}

func TestRecordSandboxCommandEvidenceWritesObservation(t *testing.T) {
	st, err := graph.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("open graph: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	labgraph.Configure(labgraph.Config{Client: st})
	t.Cleanup(labgraph.Reset)

	ctx := context.Background()
	if _, err := labgraph.EnsureProject(ctx, labgraph.Spec{
		ID: "lab-evidence", Title: "evidence", Origin: "lab:blackbox", Goal: "test",
	}); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	started := time.Now().Add(-2 * time.Second)
	ended := time.Now()
	snapshot := BackgroundProcessSnapshot{
		SessionID:   "sbx-1",
		ProjectName: "lab-evidence",
		Source:      "sandbox",
		Command:     "id",
		StartedAt:   started.Format("2006-01-02 15:04:05"),
	}
	recordSandboxCommandEvidence(snapshot, "sb-1", "uid=0(root)", "", started, ended)

	export, err := st.ExportYAML(ctx, "lab-evidence")
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	if !strings.Contains(export, "type: observation") {
		t.Fatalf("observation fact missing:\n%s", export)
	}
	nodes, err := st.Nodes(ctx, "lab-evidence")
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	var found bool
	for _, n := range nodes {
		if n.Kind != "fact" || n.Type != "observation" {
			continue
		}
		rec, ok, err := evidence.Parse(n.Content)
		if err != nil || !ok {
			continue
		}
		if rec.SandboxID == "sb-1" && rec.Command == "id" {
			found = true
		}
	}
	if !found {
		t.Fatalf("evidence observation missing:\n%s", export)
	}
}

func TestRecordSandboxCommandEvidenceSkipsUnconfigured(t *testing.T) {
	labgraph.Reset()
	started := time.Now().Add(-time.Second)
	recordSandboxCommandEvidence(BackgroundProcessSnapshot{
		SessionID:   "sbx-2",
		ProjectName: "lab-none",
		Source:      "sandbox",
		Command:     "id",
	}, "sb-1", "", "", started, time.Now())
}

func TestRecordSandboxCommandEvidenceSkipsBlankSandbox(t *testing.T) {
	labgraph.Reset()
	started := time.Now().Add(-time.Second)
	recordSandboxCommandEvidence(BackgroundProcessSnapshot{
		SessionID:   "sbx-3",
		ProjectName: "lab-none",
		Source:      "sandbox",
		Command:     "id",
	}, " ", "", "", started, time.Now())
}
