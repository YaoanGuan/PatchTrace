package dispatch

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/reflex"
	"AIxVuln/reflex/builtin"
)

// builtinHarness wires the real seeded builtins into the executor's reflex
// short-circuit so reachability (C2) is exercised through tryReflex, not by
// calling the scripts directly.
type builtinHarness struct {
	fixture     *reflexFixture
	executor    *Executor
	driver      *reflexCountingDriver
	execCalls   atomic.Int32
	fallback    atomic.Int32
	mu          sync.Mutex
	lastCommand string
}

func newBuiltinHarness(t *testing.T, intentContent, stdout string) *builtinHarness {
	t.Helper()
	f := newReflexFixture(t)
	if err := builtin.Seed(f.ctx, f.store); err != nil {
		t.Fatalf("builtin.Seed: %v", err)
	}

	h := &builtinHarness{fixture: f}
	// The executor reads the intent from the decision's stats snapshot.
	f.stats.OpenIntentsList[0].Content = intentContent
	f.dec.stats = f.stats

	runner := &ReflexRunner{
		Runtime: &reflex.Runtime{
			DefaultTimeout: 2 * time.Second,
			Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
				h.execCalls.Add(1)
				h.mu.Lock()
				h.lastCommand = command
				h.mu.Unlock()
				return stdout, "", 0, nil
			},
		},
		Matcher:   reflex.NewMatcher(f.store),
		SandboxID: func(context.Context, string) (string, error) { return "sandbox-1", nil },
		Workdir:   t.TempDir(),
		LookupBuiltin: func(ctx context.Context, name string) (*reflex.Reflex, error) {
			return f.store.Get(ctx, "builtin:"+name)
		},
		SelectBuiltin: defaultBuiltinSelector,
		ApplyBinder:   NewReflexApply(f.client),
	}

	h.driver = &reflexCountingDriver{fakeDriver: newFakeDriver("agent", worker.TaskExplore)}
	cfg := executorConfig(4, 4, 4)
	cfg.Reflex = runner
	cfg.Decider = &reflexPointDecider{}
	h.executor = newExecutor(cfg, f.client, executorTestRegistry(t, h.driver), nil, executorDeps{
		exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
			h.fallback.Add(1)
			return nil
		},
	})
	return h
}

func (h *builtinHarness) run(t *testing.T) {
	t.Helper()
	if !h.executor.Start(context.Background(), h.fixture.dec, h.fixture.project) {
		t.Fatal("executor.Start rejected the decision")
	}
	h.executor.Wait()
}

func (h *builtinHarness) concludedContent(t *testing.T) string {
	t.Helper()
	intent, err := h.fixture.gstore.GetNode(h.fixture.ctx, h.fixture.project.ID, h.fixture.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.To == nil {
		t.Fatal("reflex success did not conclude the intent")
	}
	node, err := h.fixture.gstore.GetNode(h.fixture.ctx, h.fixture.project.ID, *intent.To)
	if err != nil {
		t.Fatalf("GetNode(conclusion): %v", err)
	}
	return node.Content
}

// TestBuiltinSelectedThroughExecutor is the C2 reachability test: an intent
// carrying one URL and probe keywords selects http_probe by name, runs it
// through Executor.tryReflex, and never reaches the LLM path.
func TestBuiltinSelectedThroughExecutor(t *testing.T) {
	h := newBuiltinHarness(t, "探测 http://127.0.0.1:8080/ 的状态码与响应头",
		"HTTP/1.1 200 OK\r\nServer: nginx/1.25.3\r\n\r\nok")
	h.run(t)

	if got := h.fallback.Load(); got != 0 {
		t.Fatalf("LLM fallback ran %d times, want 0", got)
	}
	if got := h.driver.executes.Load(); got != 0 {
		t.Fatalf("worker Execute ran %d times, want 0", got)
	}
	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}
	h.mu.Lock()
	command := h.lastCommand
	h.mu.Unlock()
	if !strings.Contains(command, "curl") {
		t.Fatalf("sandbox command = %q, want a curl probe", command)
	}

	content := h.concludedContent(t)
	if !strings.Contains(content, "status=200") || !strings.Contains(content, "host=127.0.0.1:8080") {
		t.Fatalf("conclusion fact = %q, want the http_probe observation", content)
	}

	if _, err := h.fixture.store.Get(h.fixture.ctx, "builtin:http_probe"); err != nil {
		t.Fatalf("builtin:http_probe missing: %v", err)
	}
}

// TestBuiltinExplicitDirective proves the explicit [builtin:NAME] directive can
// select a builtin that the keyword rules deliberately never guess
// (evidence_collect) and that its JSON object supplies the args.
func TestBuiltinExplicitDirective(t *testing.T) {
	h := newBuiltinHarness(t, `[builtin:evidence_collect] {"command":"id"}`, "uid=0(root)\n")
	h.run(t)

	if got := h.fallback.Load(); got != 0 {
		t.Fatalf("LLM fallback ran %d times, want 0", got)
	}
	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}
	h.mu.Lock()
	command := h.lastCommand
	h.mu.Unlock()
	if command != "id" {
		t.Fatalf("sandbox command = %q, want id", command)
	}
	if content := h.concludedContent(t); !strings.Contains(content, "command=id") {
		t.Fatalf("conclusion fact = %q, want command=id", content)
	}
}

// TestBuiltinSelectorDoesNotGuess proves a URL without a probe/fingerprint
// keyword selects nothing: the selector never fabricates an intent.
func TestBuiltinSelectorDoesNotGuess(t *testing.T) {
	h := newBuiltinHarness(t, "inspect http://target.test/x for changes", "ignored")
	h.run(t)

	if got := h.execCalls.Load(); got != 0 {
		t.Fatalf("sandbox exec calls = %d, want 0", got)
	}
	if got := h.fallback.Load(); got != 1 {
		t.Fatalf("LLM fallback ran %d times, want 1", got)
	}
}

// TestExecutorPassesArgsToReflex pins the I2 plumbing: the derived args (url)
// reach a learned reflex through the executor, so a generated program reading
// a.url reproduces instead of throwing.
func TestExecutorPassesArgsToReflex(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		if (!a.url) throw new Error('no url');
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('url=' + a.url);
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	f.stats.OpenIntentsList[0].Content = "probe http://127.0.0.1:9/x"
	f.dec.stats = f.stats

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback ran %d times, want 0", got)
	}
	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}
	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.To == nil {
		t.Fatal("reflex success did not conclude the intent")
	}
	node, err := f.gstore.GetNode(f.ctx, f.project.ID, *intent.To)
	if err != nil {
		t.Fatalf("GetNode(conclusion): %v", err)
	}
	if !strings.Contains(node.Content, "url=http://127.0.0.1:9/x") {
		t.Fatalf("conclusion fact = %q, want the derived url", node.Content)
	}
}

// TestReflexArgsURLStopsAtGluedProse pins that a URL followed immediately by
// CJK prose or punctuation does not absorb the prose into the request path.
func TestReflexArgsURLStopsAtGluedProse(t *testing.T) {
	intent := openIntent{
		Type:    "gap",
		Content: "需探测端点 http://127.0.0.1:7860/docs：确认文档界面可达、状态码与响应头数量。",
	}
	args := reflexArgs(intent)
	if got := args["url"]; got != "http://127.0.0.1:7860/docs" {
		t.Fatalf("derived url = %q, want http://127.0.0.1:7860/docs", got)
	}
}
