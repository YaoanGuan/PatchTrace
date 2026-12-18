package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func validTodoItems(n int) []TodoItem {
	items := make([]TodoItem, 0, n)
	for i := 0; i < n; i++ {
		status := TodoPending
		if i == 0 {
			status = TodoInProgress
		}
		items = append(items, TodoItem{
			ID:      "item-" + string(rune('a'+i)),
			Content: "task " + string(rune('a'+i)),
			Status:  status,
		})
	}
	return items
}

func TestTodoRejectsMoreThanOneInProgress(t *testing.T) {
	m := NewTodoManager()
	err := m.Update([]TodoItem{
		{ID: "1", Content: "one", Status: TodoInProgress},
		{ID: "2", Content: "two", Status: TodoInProgress},
	})
	if err == nil {
		t.Fatal("expected Update to reject two in_progress items")
	}
	if rendered := m.Render(); rendered != "" {
		t.Fatalf("failed update mutated todos: %q", rendered)
	}
}

func TestTodoMaxTwenty(t *testing.T) {
	m := NewTodoManager()
	if err := m.Update(validTodoItems(MaxTodos)); err != nil {
		t.Fatalf("Update(%d items): %v", MaxTodos, err)
	}
	if err := m.Update(validTodoItems(MaxTodos + 1)); err == nil {
		t.Fatalf("expected Update to reject %d items", MaxTodos+1)
	}
}

func TestTodoRenderMarkersAndValidation(t *testing.T) {
	m := NewTodoManager()
	err := m.Update([]TodoItem{
		{ID: "a", Content: "pending", Status: TodoPending},
		{ID: "b", Content: "active", Status: TodoInProgress},
		{ID: "c", Content: "done", Status: TodoCompleted},
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	rendered := m.Render()
	for _, want := range []string{"[ ]", "[>]", "[x]", "pending", "active", "done"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("Render() = %q, want %q", rendered, want)
		}
	}
	for _, bad := range [][]TodoItem{
		{{ID: "", Content: "x", Status: TodoPending}},
		{{ID: "1", Content: " ", Status: TodoPending}},
		{{ID: "1", Content: "x", Status: "bogus"}},
		{{ID: "1", Content: "a", Status: TodoPending}, {ID: "1", Content: "b", Status: TodoPending}},
	} {
		if err := m.Update(bad); err == nil {
			t.Fatalf("expected invalid todo list to be rejected: %+v", bad)
		}
	}
}

func TestTodoReminderAfterThreeRounds(t *testing.T) {
	m := NewTodoManager()
	if m.ObserveRound(false) {
		t.Fatal("round 1 must not remind")
	}
	if m.ObserveRound(false) {
		t.Fatal("round 2 must not remind")
	}
	if !m.ObserveRound(false) {
		t.Fatal("round 3 must remind")
	}
}

func TestTodoReminderResetsOnlyOnUpdate(t *testing.T) {
	m := NewTodoManager()
	m.ObserveRound(false)
	m.ObserveRound(false)
	if err := m.Update([]TodoItem{
		{ID: "1", Content: "one", Status: TodoInProgress},
		{ID: "2", Content: "two", Status: TodoInProgress},
	}); err == nil {
		t.Fatal("expected invalid update to fail")
	}
	if !m.ObserveRound(false) {
		t.Fatal("failed Update must not reset the reminder counter")
	}

	m2 := NewTodoManager()
	m2.ObserveRound(false)
	m2.ObserveRound(false)
	if err := m2.Update([]TodoItem{{ID: "1", Content: "one", Status: TodoPending}}); err != nil {
		t.Fatalf("valid Update: %v", err)
	}
	if m2.ObserveRound(false) {
		t.Fatal("successful Update must reset the reminder counter")
	}
	if m2.ObserveRound(false) {
		t.Fatal("second round after reset must not remind")
	}
	if !m2.ObserveRound(false) {
		t.Fatal("third round after reset must remind")
	}
}

func TestTodoInvalidJSONArgsStructuredError(t *testing.T) {
	reg := NewRegistry()
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "todo_write", Args: json.RawMessage(`{"items":`)}}},
		{Content: "done"},
	}}
	var observed *ToolResult
	bus := NewHookBus()
	bus.Register(Hook{Event: HookPostToolUse, Func: func(ctx context.Context, in HookInput) (*HookDecision, error) {
		if in.ToolResult != nil {
			cp := *in.ToolResult
			observed = &cp
		}
		return nil, nil
	}})
	todo := NewTodoManager()
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Hooks: bus, Todo: todo, MaxTurns: 5})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done {
		t.Fatalf("result = %+v, want loop to finish after invalid todo args", res)
	}
	if observed == nil || !observed.IsError || !strings.Contains(observed.Content, "todo") {
		t.Fatalf("observed tool result = %+v, want structured todo error", observed)
	}
	if todo.Render() != "" {
		t.Fatalf("invalid todo input mutated manager: %q", todo.Render())
	}
}

func TestTodoWriteToolSuccessAndReminder(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	todo := NewTodoManager()
	model := &fakeModel{responses: []CompletionResponse{
		{ToolCalls: []ToolCall{{ID: "call-0", Name: "todo_write", Args: json.RawMessage(`{"items":[{"id":"1","content":"step one","status":"in_progress"}]}`)}}},
		{ToolCalls: []ToolCall{{ID: "call-1", Name: "echo", Args: json.RawMessage(`{}`)}}},
		{ToolCalls: []ToolCall{{ID: "call-2", Name: "echo", Args: json.RawMessage(`{}`)}}},
		{ToolCalls: []ToolCall{{ID: "call-3", Name: "echo", Args: json.RawMessage(`{}`)}}},
		{Content: "done"},
	}}
	loop, err := NewLoop(LoopConfig{Model: model, Dispatcher: reg, Todo: todo, MaxTurns: 8})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(context.Background(), RunInput{Goal: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done {
		t.Fatalf("result = %+v, want done", res)
	}
	if !strings.Contains(todo.Render(), "[>]") {
		t.Fatalf("todo render = %q, want in_progress marker", todo.Render())
	}
	foundTodoDef := false
	for _, def := range model.requests[0].Tools {
		if def.Name == "todo_write" {
			foundTodoDef = true
		}
	}
	if !foundTodoDef {
		t.Fatal("todo_write tool definition was not exposed to the model")
	}
	var toolMsgs []Message
	for _, msg := range res.Transcript {
		if msg.Role == RoleTool {
			toolMsgs = append(toolMsgs, msg)
		}
	}
	if len(toolMsgs) != 4 {
		t.Fatalf("tool messages = %d, want 4", len(toolMsgs))
	}
	if strings.Contains(toolMsgs[0].Content, "<reminder>") {
		t.Fatal("successful todo_write must reset the reminder counter")
	}
	if strings.Contains(toolMsgs[1].Content, "<reminder>") || strings.Contains(toolMsgs[2].Content, "<reminder>") {
		t.Fatal("reminder appeared before three non-update rounds")
	}
	if !strings.Contains(toolMsgs[3].Content, "<reminder>Update your todos.</reminder>") {
		t.Fatalf("third non-update round missing reminder: %q", toolMsgs[3].Content)
	}
}
