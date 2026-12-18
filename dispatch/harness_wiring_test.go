package dispatch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/worker"
	"AIxVuln/misc"
)

func setHarnessConfig(t *testing.T, key, value string) {
	t.Helper()
	previous := misc.GetConfigValueDefault("misc", key, "")
	if err := misc.SetConfigValue("misc", key, value); err != nil {
		t.Fatalf("SetConfigValue(%s): %v", key, err)
	}
	t.Cleanup(func() {
		_ = misc.SetConfigValue("misc", key, previous)
	})
}

func resetHarnessConfig(t *testing.T) {
	t.Helper()
	setHarnessConfig(t, "harness_enabled", "false")
	setHarnessConfig(t, "harness_driver_enabled", "false")
	setHarnessConfig(t, "harness_skills_enabled", "false")
	setHarnessConfig(t, "harness_compaction_enabled", "false")
	setHarnessConfig(t, "harness_background_enabled", "false")
	setHarnessConfig(t, "harness_workflow_enabled", "false")
	setHarnessConfig(t, "harness_goal_loop_enabled", "false")
	setHarnessConfig(t, "harness_max_turns", "12")
	setHarnessConfig(t, "harness_max_stop_blocks", "3")
}

type harnessTestRuntime struct {
	result runtime.ExecResult
	err    error
}

func (r *harnessTestRuntime) Exec(ctx context.Context, projectID string, req runtime.ExecRequest) (runtime.ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return runtime.ExecResult{ExitCode: -1}, err
	}
	return r.result, r.err
}

func harnessComposeDeps() HarnessDeps {
	return HarnessDeps{
		Model:     &harnessTestModel{},
		PromptDir: filepath.Join("..", "prompts", "graph", "default"),
		Runtime:   &harnessTestRuntime{},
		Logf:      func(string, ...any) {},
	}
}

func TestHarnessFlagMatrix(t *testing.T) {
	resetHarnessConfig(t)

	assertNotReplaced := func(t *testing.T, label string) {
		t.Helper()
		settings := LoadHarnessSettings()
		existing := worker.NewNative(worker.NativeConfig{
			Complete: func(context.Context, string) (string, error) { return "", nil },
		})
		opts := LaneOptions{Drivers: []worker.Driver{existing}}
		components, err := ComposeHarness(settings, harnessComposeDeps())
		if err != nil {
			t.Fatalf("%s: ComposeHarness: %v", label, err)
		}
		if components != nil {
			components.Apply(&opts)
			_ = components.Close(context.Background())
		}
		if len(opts.Drivers) != 1 || opts.Drivers[0] != existing {
			t.Fatalf("%s: drivers replaced despite not fully enabled: %+v", label, opts.Drivers)
		}
	}

	t.Run("all off", func(t *testing.T) {
		assertNotReplaced(t, "all off")
	})
	t.Run("only master", func(t *testing.T) {
		setHarnessConfig(t, "harness_enabled", "true")
		assertNotReplaced(t, "only master")
		setHarnessConfig(t, "harness_enabled", "false")
	})
	t.Run("only driver", func(t *testing.T) {
		setHarnessConfig(t, "harness_driver_enabled", "true")
		assertNotReplaced(t, "only driver")
		setHarnessConfig(t, "harness_driver_enabled", "false")
	})
	t.Run("all on", func(t *testing.T) {
		setHarnessConfig(t, "harness_enabled", "true")
		setHarnessConfig(t, "harness_driver_enabled", "true")
		settings := LoadHarnessSettings()
		if !settings.Enabled || !settings.DriverEnabled {
			t.Fatalf("all-on settings = %+v", settings)
		}
		components, err := ComposeHarness(settings, harnessComposeDeps())
		if err != nil {
			t.Fatalf("ComposeHarness all on: %v", err)
		}
		if components == nil {
			t.Fatal("ComposeHarness all on returned nil components")
		}
		defer components.Close(context.Background())
		existing := worker.NewNative(worker.NativeConfig{
			Complete: func(context.Context, string) (string, error) { return "", nil },
		})
		opts := LaneOptions{Drivers: []worker.Driver{existing}}
		components.Apply(&opts)
		if len(opts.Drivers) != 1 || opts.Drivers[0] == existing || opts.Drivers[0].Name() != "harness" {
			t.Fatalf("all-on drivers = %+v, want only harness driver", opts.Drivers)
		}
	})
}

func TestHarnessDriverDisabledWhenMasterOff(t *testing.T) {
	resetHarnessConfig(t)
	setHarnessConfig(t, "harness_driver_enabled", "true")

	settings := LoadHarnessSettings()
	if !settings.Enabled && settings.DriverEnabled {
		t.Fatal("driver flag stayed enabled while master was off")
	}
	if settings.DriverEnabled {
		t.Fatal("DriverEnabled=true with master off, want forced false")
	}
	if len(settings.Warnings) == 0 {
		t.Fatal("master-off forcing driver off did not record a warning")
	}
	joined := strings.Join(settings.Warnings, " ")
	if !strings.Contains(joined, "harness") {
		t.Fatalf("warning = %q, want harness context", joined)
	}
	components, err := ComposeHarness(settings, harnessComposeDeps())
	if err != nil {
		t.Fatalf("ComposeHarness: %v", err)
	}
	if components != nil {
		t.Fatalf("ComposeHarness returned components with master off: %+v", components)
	}
}

func TestHarnessNativeUnchanged(t *testing.T) {
	resetHarnessConfig(t)
	setHarnessConfig(t, "harness_enabled", "true")
	setHarnessConfig(t, "harness_driver_enabled", "true")
	setHarnessConfig(t, "harness_skills_enabled", "true")
	setHarnessConfig(t, "harness_compaction_enabled", "true")
	setHarnessConfig(t, "harness_background_enabled", "true")
	setHarnessConfig(t, "harness_workflow_enabled", "true")
	setHarnessConfig(t, "harness_goal_loop_enabled", "true")

	dir := filepath.Join("..", "prompts", "graph", "default")
	values := map[string]string{
		"graph_yaml":         "project:\n  title: pinned\nfacts: []\nintents: []\n",
		"fact_ids":           `["origin"]`,
		"open_intents":       "[]",
		"intent_id":          "i001",
		"intent_description": "验证补丁",
	}
	task := worker.Task{ProjectID: "p1", IntentID: "i001", Type: string(worker.TaskExplore)}
	const response = `{"accepted":true,"data":{"description":"native unchanged"}}`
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
	res, err := driver.Execute(context.Background(), task)
	if err != nil {
		t.Fatalf("native Execute: %v", err)
	}
	template, err := worker.LoadPrompt(dir, worker.TaskExplore, false)
	if err != nil {
		t.Fatalf("LoadPrompt: %v", err)
	}
	want := worker.RenderPrompt(template, values)
	if len(prompts) != 1 || prompts[0] != want {
		t.Fatalf("native prompt changed under harness flags:\n got: %q\nwant: %q", prompts[0], want)
	}
	if !res.Accepted || res.Description != "native unchanged" {
		t.Fatalf("native result changed: %+v", res)
	}

	verbatim := worker.NewNative(worker.NativeConfig{
		Complete: func(_ context.Context, prompt string) (string, error) {
			if prompt != "pinned prompt" {
				t.Fatalf("verbatim prompt rewritten: %q", prompt)
			}
			return response, nil
		},
	})
	if _, err := verbatim.Execute(context.Background(), worker.Task{
		Type:   string(worker.TaskExplore),
		Prompt: "pinned prompt",
	}); err != nil {
		t.Fatalf("verbatim native Execute: %v", err)
	}
}
