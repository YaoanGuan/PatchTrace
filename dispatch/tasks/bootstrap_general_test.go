package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"AIxVuln/dispatch/worker"
	"AIxVuln/patchintel"
)

func generalBootstrapFixture(t *testing.T) (bootstrapDeps, *fakeGraphClient, *fakeDriver, func()) {
	t.Helper()
	bootstrapWorkdir(t)
	if err := os.WriteFile(filepath.Join("prompts", "graph", "default", "bootstrap_general.md"),
		[]byte("# 通用任务\n\n{graph_yaml}\n\n{fact_ids}\n"), 0o644); err != nil {
		t.Fatalf("write general prompt: %v", err)
	}
	deps := stubBootstrapDeps(t)
	invertCalled := false
	deps.invert = func(context.Context, *patchintel.PatchProfile, []patchintel.Rule, string) (*patchintel.InversionOutput, error) {
		invertCalled = true
		return nil, errors.New("inversion must not run for a general project")
	}
	fact := "目标是一个对外提供 HTTP 服务的 Web 应用，需要枚举入口并验证输入处理路径"
	driver := &fakeDriver{
		name: "native-test",
		result: worker.Result{
			Accepted: true,
			Fact:     &fact,
			Intents: []worker.IntentSpec{
				{Description: "枚举目标的外部 HTTP 入口与开放端口"},
				{Description: "检查源码中未授权可触达的输入处理路径"},
			},
		},
	}
	client := &fakeGraphClient{export: bootstrapInitialExport}
	checkNotCalled := func() {
		t.Helper()
		if invertCalled {
			t.Fatal("patch semantic inversion must not run for a general scenario")
		}
	}
	return deps, client, driver, checkNotCalled
}

func TestBootstrapGeneralWritesTargetFactAndIntents(t *testing.T) {
	deps, client, driver, assertNoInvert := generalBootstrapFixture(t)

	project := bootstrapProject("lab:/tmp/source")
	project.Goal = "对目标进行完整安全测试"

	if err := runBootstrap(context.Background(), client, driver, project, deps); err != nil {
		t.Fatalf("general bootstrap: %v", err)
	}
	assertNoInvert()

	if len(client.concluded) != 1 {
		t.Fatalf("concluded calls = %d, want 1: %+v", len(client.concluded), client.concluded)
	}
	conclusion := client.concluded[0]
	if conclusion.FactType != "constraint" {
		t.Fatalf("general bootstrap fact type = %q, want constraint", conclusion.FactType)
	}
	if !strings.Contains(conclusion.Description, "Web 应用") {
		t.Fatalf("fact description = %q, want worker fact", conclusion.Description)
	}
	if len(client.declared) < 2 {
		t.Fatalf("declared intents = %d, want 2: %+v", len(client.declared), client.declared)
	}
	factID := "f001"
	for _, n := range client.declared[len(client.declared)-2:] {
		if len(n.From) != 1 || n.From[0] != factID {
			t.Fatalf("intent %q from = %v, want [%s]", n.Content, n.From, factID)
		}
	}
	if len(driver.tasks) != 1 {
		t.Fatalf("driver tasks = %d, want 1", len(driver.tasks))
	}
	prompt := driver.tasks[0].Prompt
	if strings.Contains(prompt, "{graph_yaml}") || strings.Contains(prompt, "{fact_ids}") {
		t.Fatalf("general bootstrap prompt left placeholders unresolved: %q", prompt)
	}
	for _, want := range []string{"lab:/tmp/source", "对目标进行完整安全测试", "origin", "goal"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("general bootstrap prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestBootstrapGeneralIncludesGraphHints(t *testing.T) {
	deps, client, driver, _ := generalBootstrapFixture(t)
	client.export = `project:
  title: 通用靶标
  origin: lab:blackbox
  goal: 完成验证
hints:
- id: h001
  content: 目标概览：HTTP 管理后台位于 8080 端口
  creator: labgraph
  created_at: "2026-01-01 00:00:00"
facts:
- id: origin
- id: goal
intents: []
`
	project := bootstrapProject("lab:blackbox")
	if err := runBootstrap(context.Background(), client, driver, project, deps); err != nil {
		t.Fatalf("general bootstrap: %v", err)
	}
	if len(driver.tasks) != 1 {
		t.Fatalf("driver tasks = %d, want 1", len(driver.tasks))
	}
	if !strings.Contains(driver.tasks[0].Prompt, "HTTP 管理后台位于 8080 端口") {
		t.Fatalf("general bootstrap prompt missing graph hint:\n%s", driver.tasks[0].Prompt)
	}
}

func TestBootstrapGeneralRejectsEmptyFactWithoutWrites(t *testing.T) {
	deps, client, driver, _ := generalBootstrapFixture(t)
	driver.result = worker.Result{Accepted: true}
	project := bootstrapProject("lab:blackbox")

	err := runBootstrap(context.Background(), client, driver, project, deps)
	if err == nil {
		t.Fatal("expected an error when the worker returns no fact")
	}
	if len(client.concluded) != 0 {
		t.Fatalf("no conclusion expected, got %+v", client.concluded)
	}
	if len(client.released) != 1 {
		t.Fatalf("released intents = %d, want 1", len(client.released))
	}
}

func TestBootstrapGeneralResumesWithoutRerunning(t *testing.T) {
	deps, client, driver, _ := generalBootstrapFixture(t)
	client.export = bootstrapReservedExport("resolved", "f900")
	project := bootstrapProject("lab:/tmp/source")

	if err := runBootstrap(context.Background(), client, driver, project, deps); err != nil {
		t.Fatalf("resume general bootstrap: %v", err)
	}
	if len(driver.tasks) != 0 {
		t.Fatalf("concluded general bootstrap must not rerun the driver, got %d tasks", len(driver.tasks))
	}
	if len(client.declared)+len(client.claimed)+len(client.concluded) != 0 {
		t.Fatalf("concluded general bootstrap must not write the graph")
	}
}

func TestGeneralBootstrapPromptRequiresIntentFrom(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "prompts", "graph", "default", "bootstrap_general.md"))
	if err != nil {
		t.Fatalf("read production prompt: %v", err)
	}
	prompt := string(data)
	if !strings.Contains(prompt, `"from"`) {
		t.Fatalf("production bootstrap_general.md must show intents[].from in the JSON contract")
	}
	if strings.Contains(prompt, "无需自行填写 from") {
		t.Fatalf("production prompt must not tell the worker to omit intents[].from")
	}
}
