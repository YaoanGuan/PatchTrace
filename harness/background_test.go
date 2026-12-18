package harness

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeBackgroundLauncher struct {
	mu       sync.Mutex
	started  []BackgroundRequest
	reads    []BackgroundHandle
	killed   []BackgroundHandle
	outputs  map[string]BackgroundOutput
	startErr error
	readErr  error
	killErr  func(BackgroundHandle) error
}

func (f *fakeBackgroundLauncher) Start(ctx context.Context, req BackgroundRequest) (BackgroundHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, req)
	if f.startErr != nil {
		return BackgroundHandle{}, f.startErr
	}
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = "session-" + req.ID
	}
	return BackgroundHandle{TaskID: req.ID, SessionID: sessionID}, nil
}

func (f *fakeBackgroundLauncher) Read(ctx context.Context, handle BackgroundHandle) (BackgroundOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, handle)
	if f.readErr != nil {
		return BackgroundOutput{}, f.readErr
	}
	if out, ok := f.outputs[handle.TaskID]; ok {
		return out, nil
	}
	return BackgroundOutput{Running: true}, nil
}

func (f *fakeBackgroundLauncher) Kill(ctx context.Context, handle BackgroundHandle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed = append(f.killed, handle)
	if f.killErr != nil {
		return f.killErr(handle)
	}
	return nil
}

func (f *fakeBackgroundLauncher) startedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.started)
}

func (f *fakeBackgroundLauncher) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reads)
}

func (f *fakeBackgroundLauncher) killedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.killed))
	for _, h := range f.killed {
		out = append(out, h.TaskID)
	}
	return out
}

func TestBackgroundRequiresExplicitFlag(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeBackgroundLauncher{}
	m := NewBackgroundManager(launcher)
	_, err := m.Start(ctx, BackgroundRequest{
		ID:          "task-no-explicit",
		SessionID:   "sess-1",
		Description: "must not start",
		Command:     "echo hi",
		Explicit:    false,
	})
	if err == nil {
		t.Fatal("Start with Explicit=false must return an error")
	}
	if launcher.startedCount() != 0 {
		t.Fatalf("launcher called %d times for non-explicit request", launcher.startedCount())
	}
	if m.Running() {
		t.Fatal("manager must not report running after rejected start")
	}
	handle, err := m.Start(ctx, BackgroundRequest{
		ID:          "task-explicit",
		SessionID:   "sess-2",
		Description: "explicit background task",
		Command:     "echo hi",
		Explicit:    true,
	})
	if err != nil {
		t.Fatalf("explicit Start: %v", err)
	}
	if launcher.startedCount() != 1 {
		t.Fatalf("launcher calls = %d, want 1", launcher.startedCount())
	}
	if handle.TaskID != "task-explicit" || handle.SessionID != "sess-2" {
		t.Fatalf("handle = %+v", handle)
	}
	if !m.Running() {
		t.Fatal("manager should report Running after explicit Start")
	}
}

func TestBackgroundNotificationNextRound(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeBackgroundLauncher{outputs: map[string]BackgroundOutput{
		"task-notify": {ExitCode: 0, Stdout: "job finished OK", Stderr: "", Running: false},
	}}
	m := NewBackgroundManager(launcher)
	if _, err := m.Start(ctx, BackgroundRequest{
		ID:          "task-notify",
		SessionID:   "sess-notify",
		Description: "finished job",
		Command:     "echo done",
		Explicit:    true,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	notes, err := m.PendingNotifications(ctx)
	if err != nil {
		t.Fatalf("PendingNotifications: %v", err)
	}
	if len(notes) != 1 {
		t.Fatalf("first PendingNotifications = %d, want 1", len(notes))
	}
	if !strings.Contains(notes[0], "task-notify") || !strings.Contains(notes[0], "job finished OK") {
		t.Fatalf("notification missing task id/output: %q", notes[0])
	}
	if !strings.Contains(notes[0], `<background_notification`) || !strings.Contains(notes[0], `untrusted="true"`) {
		t.Fatalf("notification missing untrusted wrapper: %q", notes[0])
	}
	second, err := m.PendingNotifications(ctx)
	if err != nil {
		t.Fatalf("second PendingNotifications: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("notification delivered twice: %q", second)
	}
	if launcher.readCount() != 1 {
		t.Fatalf("launcher Read calls = %d, want 1 (notified task not polled again)", launcher.readCount())
	}
	if m.Running() {
		t.Fatal("Running should be false after completed notification")
	}
}

func TestBackgroundCleanupOnClose(t *testing.T) {
	ctx := context.Background()
	killErr := errors.New("kill failed for t-b")
	launcher := &fakeBackgroundLauncher{
		outputs: map[string]BackgroundOutput{
			"t-a": {Running: true},
			"t-b": {Running: true},
		},
		killErr: func(h BackgroundHandle) error {
			if h.TaskID == "t-b" {
				return killErr
			}
			return nil
		},
	}
	m := NewBackgroundManager(launcher)
	for _, id := range []string{"t-a", "t-b"} {
		if _, err := m.Start(ctx, BackgroundRequest{
			ID:          id,
			SessionID:   "sess-" + id,
			Description: "background " + id,
			Command:     "sleep 60",
			Explicit:    true,
		}); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
	}
	if err := m.Close(ctx); err == nil {
		t.Fatal("Close should aggregate kill error")
	}
	killed := launcher.killedIDs()
	if len(killed) != 2 {
		t.Fatalf("Close killed %v, want both owned handles", killed)
	}
	if m.Running() {
		t.Fatal("Running must be false after Close")
	}
	// Close is idempotent: second call kills nothing and returns nil.
	if err := m.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if second := launcher.killedIDs(); len(second) != 2 {
		t.Fatalf("second Close killed again: %v", second)
	}
}

func TestBackgroundNotificationTruncatedAndTagged(t *testing.T) {
	ctx := context.Background()
	launcher := &fakeBackgroundLauncher{outputs: map[string]BackgroundOutput{
		"bg-long": {
			ExitCode: 0,
			Stdout:   strings.Repeat("Z", 5000) + "TAIL_MARKER_END",
			Running:  false,
		},
	}}
	m := NewBackgroundManager(launcher)
	m.MaxNotifyChars = 200
	if _, err := m.Start(ctx, BackgroundRequest{
		ID:          "bg-long",
		SessionID:   "sess-bg",
		Description: "long output job",
		Command:     "cat huge",
		Explicit:    true,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	notes, err := m.PendingNotifications(ctx)
	if err != nil {
		t.Fatalf("PendingNotifications: %v", err)
	}
	if len(notes) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notes))
	}
	note := notes[0]
	if len(note) > 200 {
		t.Fatalf("notification length = %d, want <= 200: %q", len(note), note)
	}
	if !strings.Contains(note, `<background_notification`) || !strings.Contains(note, `untrusted="true"`) {
		t.Fatalf("truncated notification lost tag: %q", note)
	}
	if !strings.Contains(note, "bg-long") {
		t.Fatalf("truncated notification lost task id: %q", note)
	}
	if strings.Contains(note, "TAIL_MARKER_END") {
		t.Fatalf("notification was not truncated: %q", note)
	}
	again, err := m.PendingNotifications(ctx)
	if err != nil {
		t.Fatalf("second PendingNotifications: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("truncated notification delivered twice: %q", again)
	}
}
