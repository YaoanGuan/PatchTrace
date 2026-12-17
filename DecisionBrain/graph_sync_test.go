package DecisionBrain

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"AIxVuln/graph"
	"AIxVuln/labgraph"
	"AIxVuln/taskManager"
)

func setupGraphSync(t *testing.T, labID string) *graph.Store {
	t.Helper()
	st, err := graph.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatalf("open graph: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	labgraph.Configure(labgraph.Config{Client: st})
	t.Cleanup(labgraph.Reset)
	if _, err := labgraph.EnsureProject(context.Background(), labgraph.Spec{
		ID: labID, Title: "lab", Origin: "lab:blackbox", Goal: "goal",
	}); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	return st
}

func TestSyncExploitIdeaToGraphWritesExploitIdeaFact(t *testing.T) {
	const labID = "lab-sync-idea"
	st := setupGraphSync(t, labID)
	db := &DecisionBrain{projectName: labID}
	db.syncExploitIdeaToGraph(&taskManager.ExploitIdea{
		ExploitIdeaId: "E.0",
		Harm:          "远程代码执行",
		ExtendIdea:    "扩大内网访问",
		Condition:     "无需认证",
		State:         "未验证",
		ExploitPoint: &taskManager.ExploitPoint{
			Title:            "命令注入",
			RouteOrEndpoint:  "/api/ping",
			File:             "app.py",
			FunctionOrMethod: "ping()",
			Params:           "host",
			Type:             "rce",
			PayloadIdea:      "127.0.0.1;id",
			ExpectedImpact:   "执行命令",
			Confidence:       "high",
		},
	})
	export, err := st.ExportYAML(context.Background(), labID)
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	for _, want := range []string{"type: exploit_idea", "E.0", "命令注入", "/api/ping", "远程代码执行"} {
		if !strings.Contains(export, want) {
			t.Fatalf("export missing %q:\n%s", want, export)
		}
	}
}

func TestSyncFindingToGraphWritesFindingFact(t *testing.T) {
	const labID = "lab-sync-finding"
	st := setupGraphSync(t, labID)
	db := &DecisionBrain{projectName: labID}
	db.syncFindingToGraph("E.1 命令注入已验证：/api/ping 返回 uid=0")
	export, err := st.ExportYAML(context.Background(), labID)
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	if !strings.Contains(export, "type: finding") || !strings.Contains(export, "uid=0") {
		t.Fatalf("finding fact missing:\n%s", export)
	}
}

func TestGraphSyncNoopWhenUnconfigured(t *testing.T) {
	labgraph.Reset()
	db := &DecisionBrain{projectName: "lab-none"}
	db.syncExploitIdeaToGraph(&taskManager.ExploitIdea{ExploitIdeaId: "E.0"})
	db.syncFindingToGraph("nothing")
}
