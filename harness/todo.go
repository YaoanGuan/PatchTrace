package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// TodoStatus is the lifecycle state of a todo item.
type TodoStatus string

const (
	TodoPending    TodoStatus = "pending"
	TodoInProgress TodoStatus = "in_progress"
	TodoCompleted  TodoStatus = "completed"
)

// MaxTodos is the maximum number of items a plan may contain.
const MaxTodos = DefaultMaxTodos

// TodoItem is one planned step.
type TodoItem struct {
	ID      string     `json:"id"`
	Content string     `json:"content"`
	Status  TodoStatus `json:"status"`
}

// TodoManager validates and renders the current plan and tracks how many
// consecutive rounds elapsed without a successful update.
type TodoManager struct {
	mu             sync.Mutex
	items          []TodoItem
	roundsNoUpdate int
}

// NewTodoManager creates an empty manager.
func NewTodoManager() *TodoManager { return &TodoManager{} }

// Update replaces the plan after validating limits, IDs, content and status.
// A failed update leaves the previous plan and reminder counter untouched.
func (m *TodoManager) Update(items []TodoItem) error {
	if m == nil {
		return fmt.Errorf("harness: todo manager is nil")
	}
	if len(items) > MaxTodos {
		return fmt.Errorf("harness: todo list has %d items, max %d", len(items), MaxTodos)
	}
	seen := make(map[string]struct{}, len(items))
	inProgress := 0
	cleaned := make([]TodoItem, 0, len(items))
	for i, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			return fmt.Errorf("harness: todo[%d] id is required", i)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("harness: duplicate todo id %q", id)
		}
		seen[id] = struct{}{}
		content := strings.TrimSpace(item.Content)
		if content == "" {
			return fmt.Errorf("harness: todo %q content is required", id)
		}
		switch item.Status {
		case TodoPending, TodoInProgress, TodoCompleted:
		default:
			return fmt.Errorf("harness: todo %q has invalid status %q", id, item.Status)
		}
		if item.Status == TodoInProgress {
			inProgress++
		}
		cleaned = append(cleaned, TodoItem{ID: id, Content: content, Status: item.Status})
	}
	if inProgress > 1 {
		return fmt.Errorf("harness: at most one todo may be in_progress, got %d", inProgress)
	}
	m.mu.Lock()
	m.items = cleaned
	m.roundsNoUpdate = 0
	m.mu.Unlock()
	return nil
}

// Items returns a snapshot of the current plan.
func (m *TodoManager) Items() []TodoItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]TodoItem(nil), m.items...)
}

// Render returns the human-readable checklist with [ ]/[>]/[x] markers.
func (m *TodoManager) Render() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lines := make([]string, 0, len(m.items))
	for _, item := range m.items {
		marker := "[ ]"
		switch item.Status {
		case TodoInProgress:
			marker = "[>]"
		case TodoCompleted:
			marker = "[x]"
		}
		lines = append(lines, fmt.Sprintf("%s %s %s", marker, item.ID, item.Content))
	}
	return strings.Join(lines, "\n")
}

// ObserveRound records one loop round. It resets only on a successful todo
// update and reports true starting at three consecutive non-update rounds.
func (m *TodoManager) ObserveRound(todoUpdated bool) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if todoUpdated {
		m.roundsNoUpdate = 0
		return false
	}
	m.roundsNoUpdate++
	return m.roundsNoUpdate >= 3
}

func parseTodoWriteArgs(args json.RawMessage) ([]TodoItem, error) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, fmt.Errorf("invalid todo JSON")
	}
	if trimmed[0] == '[' {
		var items []TodoItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("invalid todo JSON: %w", err)
		}
		return items, nil
	}
	var payload struct {
		Items []TodoItem `json:"items"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, fmt.Errorf("invalid todo JSON: %w", err)
	}
	return payload.Items, nil
}

func todoWriteToolDef() ToolDef {
	return ToolDef{
		Name:        "todo_write",
		Description: "Create or update the current todo plan. At most 20 items and at most one in_progress item.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":      map[string]any{"type": "string"},
							"content": map[string]any{"type": "string"},
							"status":  map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed"}},
						},
						"required": []string{"id", "content", "status"},
					},
				},
			},
			"required": []string{"items"},
		},
	}
}
