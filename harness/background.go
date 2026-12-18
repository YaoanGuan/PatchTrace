package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
)

const defaultBackgroundMaxNotifyChars = 2000

// BackgroundRequest describes an explicit background task launch.
type BackgroundRequest struct {
	ID          string
	SessionID   string
	Description string
	Command     string
	Explicit    bool
}

// BackgroundHandle identifies one launcher-owned background task.
type BackgroundHandle struct {
	TaskID    string
	SessionID string
}

// BackgroundOutput is the current observable state of a background task.
type BackgroundOutput struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Running  bool
}

// BackgroundLauncher starts, reads, and kills background tasks. Implementations
// must delegate to existing execution/guardrail infrastructure.
type BackgroundLauncher interface {
	Start(ctx context.Context, req BackgroundRequest) (BackgroundHandle, error)
	Read(ctx context.Context, handle BackgroundHandle) (BackgroundOutput, error)
	Kill(ctx context.Context, handle BackgroundHandle) error
}

type backgroundTask struct {
	handle      BackgroundHandle
	description string
	completed   bool
	notified    bool
}

// BackgroundManager owns explicitly requested background tasks and delivers a
// one-time untrusted notification for each completed task.
type BackgroundManager struct {
	Launcher       BackgroundLauncher
	MaxNotifyChars int

	mu    sync.Mutex
	tasks map[string]*backgroundTask
}

// NewBackgroundManager creates a manager backed by launcher.
func NewBackgroundManager(launcher BackgroundLauncher) *BackgroundManager {
	return &BackgroundManager{
		Launcher:       launcher,
		MaxNotifyChars: defaultBackgroundMaxNotifyChars,
		tasks:          make(map[string]*backgroundTask),
	}
}

// Start launches a background request only when Explicit is true.
func (m *BackgroundManager) Start(ctx context.Context, req BackgroundRequest) (BackgroundHandle, error) {
	if m == nil || m.Launcher == nil {
		return BackgroundHandle{}, fmt.Errorf("harness: background launcher is required")
	}
	if !req.Explicit {
		return BackgroundHandle{}, fmt.Errorf("harness: background task %q requires explicit run_in_background=true", req.ID)
	}
	if strings.TrimSpace(req.ID) == "" {
		return BackgroundHandle{}, fmt.Errorf("harness: background task id is required")
	}
	if strings.TrimSpace(req.Command) == "" {
		return BackgroundHandle{}, fmt.Errorf("harness: background task command is required")
	}
	if err := ctx.Err(); err != nil {
		return BackgroundHandle{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.tasks[req.ID]; exists {
		return BackgroundHandle{}, fmt.Errorf("harness: background task %q already exists", req.ID)
	}
	handle, err := m.Launcher.Start(ctx, req)
	if err != nil {
		return BackgroundHandle{}, err
	}
	key := handle.TaskID
	if key == "" {
		key = req.ID
		handle.TaskID = key
	}
	m.tasks[key] = &backgroundTask{
		handle:      handle,
		description: req.Description,
	}
	return handle, nil
}

// Running reports whether any owned background task has not completed yet.
func (m *BackgroundManager) Running() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.tasks {
		if !task.completed {
			return true
		}
	}
	return false
}

// PendingNotifications polls unfinished tasks and returns one formatted
// notification for each newly completed task. Each task is notified at most
// once; output is truncated and wrapped as untrusted data.
func (m *BackgroundManager) PendingNotifications(ctx context.Context) ([]string, error) {
	if m == nil || m.Launcher == nil {
		return nil, fmt.Errorf("harness: background manager is not configured")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var notes []string
	for _, task := range m.tasks {
		if task.completed || task.notified {
			continue
		}
		out, err := m.Launcher.Read(ctx, task.handle)
		if err != nil {
			return nil, fmt.Errorf("harness: read background task %q: %w", task.handle.TaskID, err)
		}
		if out.Running {
			continue
		}
		task.completed = true
		task.notified = true
		notes = append(notes, m.formatNotification(task, out))
	}
	return notes, nil
}

// Close kills every owned background handle, clears ownership, and returns
// any aggregated kill errors. It is idempotent.
func (m *BackgroundManager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tasks) == 0 {
		return nil
	}
	tasks := make([]*backgroundTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, task)
	}
	m.tasks = make(map[string]*backgroundTask)
	if m.Launcher == nil {
		return nil
	}
	var errs []error
	for _, task := range tasks {
		if err := m.Launcher.Kill(ctx, task.handle); err != nil {
			errs = append(errs, fmt.Errorf("background task %s: %w", task.handle.TaskID, err))
		}
		task.completed = true
	}
	return errors.Join(errs...)
}

func (m *BackgroundManager) formatNotification(task *backgroundTask, out BackgroundOutput) string {
	maxChars := m.MaxNotifyChars
	if maxChars <= 0 {
		maxChars = defaultBackgroundMaxNotifyChars
	}
	header := fmt.Sprintf("<background_notification task_id=%q untrusted=\"true\" exit_code=%d>\n", task.handle.TaskID, out.ExitCode)
	footer := "\n</background_notification>"
	body := strings.TrimSpace(strings.TrimSpace(out.Stdout) + "\n" + strings.TrimSpace(out.Stderr))
	if task.description != "" {
		body = "description: " + task.description + "\n" + body
	}
	full := header + body + footer
	if utf8.RuneCountInString(full) <= maxChars {
		return full
	}
	const marker = "\n...[truncated]"
	budget := maxChars - utf8.RuneCountInString(header) - utf8.RuneCountInString(footer) - utf8.RuneCountInString(marker)
	if budget < 0 {
		return truncateRunes(full, maxChars)
	}
	return header + truncateRunes(body, budget) + marker + footer
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}
