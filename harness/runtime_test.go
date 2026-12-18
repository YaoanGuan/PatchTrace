package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\n# " + name + "\nBody.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
}

func baseRuntimeConfig(model Model) RuntimeConfig {
	reg := NewRegistry()
	return RuntimeConfig{
		LoopConfig: LoopConfig{
			Model:      model,
			Dispatcher: reg,
			MaxTurns:   4,
		},
	}
}

func TestHarnessRuntimeDisablesEachMechanism(t *testing.T) {
	ctx := context.Background()

	t.Run("todo", func(t *testing.T) {
		model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
			return CompletionResponse{Content: "base-ok"}, nil
		}}
		cfg := baseRuntimeConfig(model)
		cfg.Todo = NewTodoManager()
		cfg.TodoEnabled = false
		rt, err := NewRuntime(cfg)
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		res, err := rt.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res.Done || res.Final != "base-ok" {
			t.Fatalf("disabled todo run = %+v, err=%v", res, err)
		}
		reqs := model.requests()
		if len(reqs) == 0 {
			t.Fatal("model not called")
		}
		for _, def := range reqs[0].Tools {
			if def.Name == "todo_write" {
				t.Fatal("todo_write exposed even though TodoEnabled=false")
			}
		}

		model2 := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
			return CompletionResponse{Content: "base-ok"}, nil
		}}
		cfg2 := baseRuntimeConfig(model2)
		cfg2.Todo = NewTodoManager()
		cfg2.TodoEnabled = true
		rt2, err := NewRuntime(cfg2)
		if err != nil {
			t.Fatalf("NewRuntime enabled todo: %v", err)
		}
		if _, err := rt2.Run(ctx, RunInput{Goal: "base"}); err != nil {
			t.Fatalf("enabled todo run: %v", err)
		}
		found := false
		for _, def := range model2.requests()[0].Tools {
			if def.Name == "todo_write" {
				found = true
			}
		}
		if !found {
			t.Fatal("todo_write missing when TodoEnabled=true")
		}
	})

	t.Run("compaction", func(t *testing.T) {
		newModel := func() *scriptedModel {
			return &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
				if call == 1 {
					return CompletionResponse{}, errors.New("context limit exceeded")
				}
				return CompletionResponse{Content: "after-compact"}, nil
			}}
		}
		summarized := false
		compactor := NewCompactor(t.TempDir())
		compactor.ContextCharLimit = 1
		compactor.Summarize = func(ctx context.Context, messages []Message, activeRequest string) (string, error) {
			summarized = true
			return "summary of history", nil
		}
		model := newModel()
		cfg := baseRuntimeConfig(model)
		cfg.Compactor = compactor
		cfg.IsContextLimit = func(err error) bool { return strings.Contains(err.Error(), "context limit") }
		cfg.CompactionEnabled = false
		rt, err := NewRuntime(cfg)
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		res, err := rt.Run(ctx, RunInput{Goal: "base"})
		if err == nil || res.Done {
			t.Fatalf("disabled compaction should return model error, res=%+v err=%v", res, err)
		}
		if summarized {
			t.Fatal("compactor invoked while CompactionEnabled=false")
		}

		summarized = false
		model2 := newModel()
		cfg2 := baseRuntimeConfig(model2)
		cfg2.Compactor = compactor
		cfg2.IsContextLimit = cfg.IsContextLimit
		cfg2.CompactionEnabled = true
		rt2, err := NewRuntime(cfg2)
		if err != nil {
			t.Fatalf("NewRuntime enabled compaction: %v", err)
		}
		res2, err := rt2.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res2.Done || res2.Final != "after-compact" {
			t.Fatalf("enabled compaction run = %+v, err=%v", res2, err)
		}
		if !summarized {
			t.Fatal("compactor not invoked when CompactionEnabled=true")
		}
	})

	t.Run("background", func(t *testing.T) {
		newManager := func() *BackgroundManager {
			launcher := &fakeBackgroundLauncher{outputs: map[string]BackgroundOutput{
				"bg-done": {ExitCode: 0, Stdout: "BACKGROUND_SENTINEL", Running: false},
			}}
			m := NewBackgroundManager(launcher)
			if _, err := m.Start(ctx, BackgroundRequest{
				ID:          "bg-done",
				SessionID:   "sess-bg",
				Description: "done job",
				Command:     "echo done",
				Explicit:    true,
			}); err != nil {
				t.Fatalf("background Start: %v", err)
			}
			return m
		}
		model := &scriptedModel{}
		cfg := baseRuntimeConfig(model)
		cfg.Background = newManager()
		cfg.BackgroundEnabled = false
		rt, err := NewRuntime(cfg)
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		res, err := rt.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res.Done {
			t.Fatalf("disabled background run = %+v err=%v", res, err)
		}
		for _, req := range model.requests() {
			for _, msg := range req.Messages {
				if strings.Contains(msg.Content, "BACKGROUND_SENTINEL") || strings.Contains(msg.Content, "background_notification") {
					t.Fatalf("background notification leaked when disabled: %q", msg.Content)
				}
			}
		}

		model2 := &scriptedModel{}
		cfg2 := baseRuntimeConfig(model2)
		cfg2.Background = newManager()
		cfg2.BackgroundEnabled = true
		rt2, err := NewRuntime(cfg2)
		if err != nil {
			t.Fatalf("NewRuntime enabled background: %v", err)
		}
		res2, err := rt2.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res2.Done {
			t.Fatalf("enabled background run = %+v err=%v", res2, err)
		}
		found := false
		for _, req := range model2.requests() {
			for _, msg := range req.Messages {
				if strings.Contains(msg.Content, "BACKGROUND_SENTINEL") && strings.Contains(msg.Content, "background_notification") {
					found = true
				}
			}
		}
		if !found {
			t.Fatal("completed background notification not injected when BackgroundEnabled=true")
		}
	})

	t.Run("skills", func(t *testing.T) {
		root := t.TempDir()
		writeTestSkill(t, root, "patch-review", "analyze patch diffs")
		loader := NewSkillLoader(root)
		if err := loader.Scan(); err != nil {
			t.Fatalf("skill Scan: %v", err)
		}
		model := &scriptedModel{}
		cfg := baseRuntimeConfig(model)
		cfg.Skills = loader
		cfg.SkillsEnabled = false
		rt, err := NewRuntime(cfg)
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		res, err := rt.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res.Done {
			t.Fatalf("disabled skills run = %+v err=%v", res, err)
		}
		for _, req := range model.requests() {
			for _, msg := range req.Messages {
				if strings.Contains(msg.Content, "patch-review") {
					t.Fatalf("skill catalog leaked when disabled: %q", msg.Content)
				}
			}
		}

		model2 := &scriptedModel{}
		cfg2 := baseRuntimeConfig(model2)
		cfg2.Skills = loader
		cfg2.SkillsEnabled = true
		rt2, err := NewRuntime(cfg2)
		if err != nil {
			t.Fatalf("NewRuntime enabled skills: %v", err)
		}
		res2, err := rt2.Run(ctx, RunInput{Goal: "base"})
		if err != nil || !res2.Done {
			t.Fatalf("enabled skills run = %+v err=%v", res2, err)
		}
		found := false
		for _, req := range model2.requests() {
			for _, msg := range req.Messages {
				if msg.Role == RoleSystem && strings.Contains(msg.Content, "patch-review") && strings.Contains(msg.Content, "analyze patch diffs") {
					found = true
				}
			}
		}
		if !found {
			t.Fatal("skill catalog not injected when SkillsEnabled=true")
		}
	})
}
