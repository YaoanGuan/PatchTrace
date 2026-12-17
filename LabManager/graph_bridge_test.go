package LabManager

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"AIxVuln/dockerManager"
	"AIxVuln/graph"
	"AIxVuln/labgraph"
	"AIxVuln/taskManager"
)

func TestBuildLabGraphSpecGeneralFallback(t *testing.T) {
	spec := buildLabGraphSpec(labGraphSpecInput{
		LabID:       "lab-1",
		LabName:     "黑盒靶标",
		SourceDir:   "",
		TaskContent: "",
	})
	if spec.ID != "lab-1" || spec.Title != "黑盒靶标" {
		t.Fatalf("unexpected identity: %+v", spec)
	}
	if spec.Origin != "lab:blackbox" {
		t.Fatalf("origin = %q, want lab:blackbox", spec.Origin)
	}
	if strings.TrimSpace(spec.Goal) == "" {
		t.Fatal("goal must fall back to a non-empty description")
	}
	if !spec.BootstrapEnabled {
		t.Fatal("general lab projects must enable bootstrap")
	}
	if len(spec.Hints) == 0 {
		t.Fatal("expected at least one hint")
	}
}

func TestBuildLabGraphSpecSourceAndSandboxHints(t *testing.T) {
	spec := buildLabGraphSpec(labGraphSpecInput{
		LabID:       "lab-2",
		LabName:     "源码审计",
		SourceDir:   "/tmp/../tmp/src",
		TaskContent: "审计并验证漏洞",
		Overview:    "项目概览正文",
		SandboxID:   "sb-1",
		SandboxIP:   "172.17.0.2",
	})
	if spec.Origin != "lab:/tmp/src" {
		t.Fatalf("origin = %q, want lab:/tmp/src", spec.Origin)
	}
	if spec.Goal != "审计并验证漏洞" {
		t.Fatalf("goal = %q", spec.Goal)
	}
	joined := strings.Join(spec.Hints, "\n")
	for _, want := range []string{"项目概览正文", "sb-1", "172.17.0.2"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("hints missing %q: %v", want, spec.Hints)
		}
	}
}

func TestEnsureLabGraphProjectCreatesProjectAndIsIdempotent(t *testing.T) {
	st, err := graph.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("open graph: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	labgraph.Configure(labgraph.Config{Client: st})
	t.Cleanup(func() {
		labgraph.Reset()
		taskManager.RemoveSandbox("lab-lm-1")
	})
	taskManager.SetSandbox("lab-lm-1", &dockerManager.Sandbox{ContainerId: "sb-lm-1", ContainerIp: "172.17.0.5"})

	lm := &LabManager{labID: "lab-lm-1", labName: "通用靶标", taskContent: "完成全流程验证"}
	lm.ensureLabGraphProject("项目概览文本")
	lm.ensureLabGraphProject("项目概览文本")

	p, err := st.GetProject(context.Background(), "lab-lm-1")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if p.Title != "通用靶标" || p.Goal != "完成全流程验证" || !p.BootstrapEnabled || p.Origin != "lab:blackbox" {
		t.Fatalf("unexpected project: %+v", p)
	}
	export, err := st.ExportYAML(context.Background(), "lab-lm-1")
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	if strings.Count(export, "项目概览文本") != 1 {
		t.Fatalf("overview hint duplicated:\n%s", export)
	}
	if !strings.Contains(export, "sb-lm-1") || !strings.Contains(export, "172.17.0.5") {
		t.Fatalf("sandbox hint missing:\n%s", export)
	}
}
