package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/worker"
	"AIxVuln/harness"
)

type harnessTestModel struct {
	mu    sync.Mutex
	calls []harness.CompletionRequest
	fn    func(call int, req harness.CompletionRequest) (harness.CompletionResponse, error)
}

func (m *harnessTestModel) Complete(ctx context.Context, req harness.CompletionRequest) (harness.CompletionResponse, error) {
	if err := ctx.Err(); err != nil {
		return harness.CompletionResponse{}, err
	}
	m.mu.Lock()
	m.calls = append(m.calls, req)
	call := len(m.calls)
	fn := m.fn
	m.mu.Unlock()
	if fn == nil {
		return harness.CompletionResponse{Content: `{"accepted":true,"data":{"description":"ok"}}`}, nil
	}
	return fn(call, req)
}

func (m *harnessTestModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

type harnessTestFallback struct {
	mu           sync.Mutex
	executeCall  int
	concludeCall int
	result       worker.Result
}

func (d *harnessTestFallback) Name() string                  { return "fallback" }
func (d *harnessTestFallback) Supports(worker.TaskType) bool { return true }
func (d *harnessTestFallback) HealthCheck(context.Context) error {
	return nil
}
func (d *harnessTestFallback) Execute(context.Context, worker.Task) (worker.Result, error) {
	d.mu.Lock()
	d.executeCall++
	d.mu.Unlock()
	return d.result, nil
}
func (d *harnessTestFallback) Conclude(context.Context, worker.Task) (worker.Result, error) {
	d.mu.Lock()
	d.concludeCall++
	d.mu.Unlock()
	return d.result, nil
}
func (d *harnessTestFallback) SupportsConclude() bool { return true }

func harnessTestRegistry(t *testing.T, toolCalls *int) *harness.Registry {
	t.Helper()
	reg := harness.NewRegistry()
	if err := reg.Register(harness.ToolDef{Name: "echo", Description: "echo args"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		if toolCalls != nil {
			*toolCalls++
		}
		return "echo:" + string(args), nil
	}); err != nil {
		t.Fatalf("Register echo: %v", err)
	}
	return reg
}

func TestHarnessDriverParsesResultContract(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		model := &harnessTestModel{fn: func(call int, req harness.CompletionRequest) (harness.CompletionResponse, error) {
			if call == 1 {
				hasEcho := false
				for _, def := range req.Tools {
					if def.Name == "echo" {
						hasEcho = true
					}
				}
				if !hasEcho {
					t.Fatalf("model request did not expose echo tool: %+v", req.Tools)
				}
				return harness.CompletionResponse{ToolCalls: []harness.ToolCall{{
					ID:   "call-1",
					Name: "echo",
					Args: json.RawMessage(`{"x":1}`),
				}}}, nil
			}
			return harness.CompletionResponse{Content: `{"accepted":true,"data":{"description":"explored safely"}}`}, nil
		}}
		toolCalls := 0
		driver := NewHarnessDriver(HarnessDriverConfig{
			Name:      "harness",
			PromptDir: "../prompts/graph/default",
			Model:     model,
			DispatcherFactory: func(worker.Task) (harness.ToolDispatcher, error) {
				return harnessTestRegistry(t, &toolCalls), nil
			},
		})
		res, err := driver.Execute(context.Background(), worker.Task{
			ProjectID: "p1",
			IntentID:  "i1",
			Type:      string(worker.TaskExplore),
			Prompt:    "explore this target",
			Timeout:   time.Second,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !res.Accepted || res.Description != "explored safely" {
			t.Fatalf("result = %+v, want accepted description", res)
		}
		if model.callCount() != 2 {
			t.Fatalf("model calls = %d, want 2 (tool then final)", model.callCount())
		}
		if toolCalls != 1 {
			t.Fatalf("tool calls = %d, want 1", toolCalls)
		}
	})

	t.Run("accepted false has no writable fields", func(t *testing.T) {
		model := &harnessTestModel{fn: func(call int, req harness.CompletionRequest) (harness.CompletionResponse, error) {
			return harness.CompletionResponse{Content: `{"accepted":false,"reason":"not a valid target"}`}, nil
		}}
		driver := NewHarnessDriver(HarnessDriverConfig{
			Name:  "harness",
			Model: model,
			DispatcherFactory: func(worker.Task) (harness.ToolDispatcher, error) {
				return harnessTestRegistry(t, nil), nil
			},
		})
		res, err := driver.Execute(context.Background(), worker.Task{
			ProjectID: "p1",
			Type:      string(worker.TaskExplore),
			Prompt:    "explore this target",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Accepted {
			t.Fatalf("accepted:false returned Accepted=true: %+v", res)
		}
		if res.Fact != nil || res.Complete != nil || res.Intent != nil || res.Description != "" ||
			len(res.CompleteFrom) != 0 || len(res.Intents) != 0 {
			t.Fatalf("accepted:false carried writable fields: %+v", res)
		}
	})
}

func TestHarnessKillSwitchImmediateFallback(t *testing.T) {
	var mu sync.Mutex
	enabled := true
	model := &harnessTestModel{fn: func(call int, req harness.CompletionRequest) (harness.CompletionResponse, error) {
		return harness.CompletionResponse{Content: `{"accepted":true,"data":{"description":"harness ran"}}`}, nil
	}}
	fallbackResult := worker.Result{Accepted: true, Description: "fallback ran"}
	fallback := &harnessTestFallback{result: fallbackResult}
	driver := NewHarnessDriver(HarnessDriverConfig{
		Name:  "harness",
		Model: model,
		Enabled: func() bool {
			mu.Lock()
			defer mu.Unlock()
			return enabled
		},
		Fallback: fallback,
		DispatcherFactory: func(worker.Task) (harness.ToolDispatcher, error) {
			return harnessTestRegistry(t, nil), nil
		},
	})
	task := worker.Task{ProjectID: "p1", Type: string(worker.TaskExplore), Prompt: "explore"}

	res, err := driver.Execute(context.Background(), task)
	if err != nil || res.Description != "harness ran" {
		t.Fatalf("enabled Execute = %+v err=%v, want harness result", res, err)
	}
	before := model.callCount()

	mu.Lock()
	enabled = false
	mu.Unlock()

	res, err = driver.Execute(context.Background(), task)
	if err != nil {
		t.Fatalf("disabled Execute: %v", err)
	}
	if res.Description != "fallback ran" {
		t.Fatalf("disabled Execute result = %+v, want fallback", res)
	}
	res, err = driver.Conclude(context.Background(), task)
	if err != nil {
		t.Fatalf("disabled Conclude: %v", err)
	}
	if res.Description != "fallback ran" {
		t.Fatalf("disabled Conclude result = %+v, want fallback", res)
	}
	if model.callCount() != before {
		t.Fatalf("harness model calls increased after kill switch: %d -> %d", before, model.callCount())
	}
	if fallback.executeCall != 1 || fallback.concludeCall != 1 {
		t.Fatalf("fallback calls execute=%d conclude=%d, want 1/1", fallback.executeCall, fallback.concludeCall)
	}
}

func TestHarnessNoFallbackAfterToolExecution(t *testing.T) {
	boom := errors.New("model failed after tool")
	model := &harnessTestModel{fn: func(call int, req harness.CompletionRequest) (harness.CompletionResponse, error) {
		if call == 1 {
			return harness.CompletionResponse{ToolCalls: []harness.ToolCall{{
				ID:   "call-1",
				Name: "echo",
				Args: json.RawMessage(`{"x":1}`),
			}}}, nil
		}
		return harness.CompletionResponse{}, boom
	}}
	toolCalls := 0
	fallback := &harnessTestFallback{result: worker.Result{Accepted: true, Description: "should not replay"}}
	driver := NewHarnessDriver(HarnessDriverConfig{
		Name:     "harness",
		Model:    model,
		Fallback: fallback,
		Enabled:  func() bool { return true },
		DispatcherFactory: func(worker.Task) (harness.ToolDispatcher, error) {
			return harnessTestRegistry(t, &toolCalls), nil
		},
	})
	res, err := driver.Execute(context.Background(), worker.Task{
		ProjectID: "p1",
		Type:      string(worker.TaskExplore),
		Prompt:    "explore",
	})
	if err == nil {
		t.Fatalf("Execute succeeded after tool execution error: %+v", res)
	}
	if !strings.Contains(err.Error(), "model failed after tool") {
		t.Fatalf("error = %v, want underlying model failure", err)
	}
	if res.Accepted || res.Description != "" {
		t.Fatalf("failed run returned writable result: %+v", res)
	}
	if toolCalls != 1 {
		t.Fatalf("tool calls = %d, want 1", toolCalls)
	}
	if fallback.executeCall != 0 {
		t.Fatalf("fallback executed %d times after harness tool execution, want 0", fallback.executeCall)
	}
}

type harnessTestSandboxRuntime struct {
	mu        sync.Mutex
	projectID string
	requests  []runtime.ExecRequest
	result    runtime.ExecResult
	err       error
}

func (r *harnessTestSandboxRuntime) Exec(ctx context.Context, projectID string, req runtime.ExecRequest) (runtime.ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return runtime.ExecResult{ExitCode: -1}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.projectID = projectID
	r.requests = append(r.requests, req)
	return r.result, r.err
}

func TestHarnessSandboxExecErrorStructured(t *testing.T) {
	rt := &harnessTestSandboxRuntime{
		err: errors.New("sandbox container unavailable"),
	}
	reg, err := NewSandboxToolDispatcher(rt, "project-1")
	if err != nil {
		t.Fatalf("NewSandboxToolDispatcher: %v", err)
	}
	res := reg.Dispatch(context.Background(), harness.ToolCall{
		ID:   "exec-1",
		Name: "exec",
		Args: json.RawMessage(`{"command":"id"}`),
	})
	if !res.IsError {
		t.Fatalf("sandbox error did not become structured tool error: %+v", res)
	}
	if !strings.Contains(res.Content, "sandbox container unavailable") {
		t.Fatalf("structured error content = %q, want runtime error text", res.Content)
	}
	rt.mu.Lock()
	gotProject := rt.projectID
	gotRequests := append([]runtime.ExecRequest(nil), rt.requests...)
	rt.mu.Unlock()
	if gotProject != "project-1" || len(gotRequests) != 1 || gotRequests[0].Command != "id" {
		t.Fatalf("runtime calls = project %q requests %+v", gotProject, gotRequests)
	}
}
