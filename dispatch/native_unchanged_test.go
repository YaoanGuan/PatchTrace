package dispatch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"AIxVuln/dispatch/worker"
)

// TestNativeUnchanged pins the native worker's externally visible behaviour for
// a fixed input: the rendered prompt is exactly the shipped template with the
// fixed context, the parsed outcome is stable, and a caller-supplied prompt
// still passes through verbatim. A v3 flag leaking into native behaviour would
// change one of these.
func TestNativeUnchanged(t *testing.T) {
	dir := filepath.Join("..", "prompts", "graph", "default")
	values := map[string]string{
		"graph_yaml":         "project:\n  title: pinned\nfacts: []\nintents: []\n",
		"fact_ids":           `["origin"]`,
		"open_intents":       "[]",
		"intent_id":          "i001",
		"intent_description": "验证补丁",
	}
	task := worker.Task{
		ProjectID: "p1",
		IntentID:  "i001",
		Type:      string(worker.TaskExplore),
		Timeout:   time.Second,
	}
	const response = `{"accepted":true,"data":{"description":"native outcome pinned"}}`

	var prompts []string
	driver := worker.NewNative(worker.NativeConfig{
		Name:      "native",
		PromptDir: dir,
		Context:   func(worker.Task) map[string]string { return values },
		Complete: func(_ context.Context, prompt string) (string, error) {
			prompts = append(prompts, prompt)
			return response, nil
		},
	})

	result, err := driver.Execute(context.Background(), task)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(prompts) != 1 {
		t.Fatalf("completion calls = %d, want 1", len(prompts))
	}

	template, err := worker.LoadPrompt(dir, worker.TaskExplore, false)
	if err != nil {
		t.Fatalf("LoadPrompt: %v", err)
	}
	want := worker.RenderPrompt(template, values)
	if prompts[0] != want {
		t.Fatalf("native prompt changed:\n got: %q\nwant: %q", prompts[0], want)
	}
	for _, fragment := range []string{"i001", "验证补丁", "project:\n  title: pinned"} {
		if !strings.Contains(prompts[0], fragment) {
			t.Fatalf("native prompt is missing pinned fragment %q:\n%s", fragment, prompts[0])
		}
	}
	if !result.Accepted || result.Description != "native outcome pinned" {
		t.Fatalf("parsed native outcome = %+v, want the pinned accepted description", result)
	}

	// The same options must produce the same prompt for the same graph snapshot.
	if _, err := driver.Execute(context.Background(), task); err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if len(prompts) != 2 || prompts[1] != prompts[0] {
		t.Fatalf("native prompt is not deterministic across identical inputs:\nfirst:  %q\nsecond: %q", prompts[0], prompts[1])
	}

	// A caller-rendered prompt is still sent verbatim, never rewritten by flags.
	verbatim := worker.NewNative(worker.NativeConfig{
		Complete: func(_ context.Context, prompt string) (string, error) {
			if prompt != "pinned prompt" {
				t.Fatalf("caller prompt was rewritten: %q", prompt)
			}
			return response, nil
		},
	})
	if _, err := verbatim.Execute(context.Background(), worker.Task{
		Type:   string(worker.TaskExplore),
		Prompt: "pinned prompt",
	}); err != nil {
		t.Fatalf("verbatim Execute: %v", err)
	}
}
