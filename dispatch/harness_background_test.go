package dispatch

import (
	"context"
	"testing"

	"AIxVuln/harness"
)

func TestBackgroundAdapterRejectsMissingSandboxAndEmptyCommand(t *testing.T) {
	ctx := context.Background()
	launcher := NewTaskManagerBackgroundLauncher("missing-sandbox-project-xyz", "owner-task")
	if _, err := launcher.Start(ctx, harness.BackgroundRequest{
		ID:       "task-empty-cmd",
		Command:  "   ",
		Explicit: true,
	}); err == nil {
		t.Fatal("empty command must return error")
	}
	if _, err := launcher.Start(ctx, harness.BackgroundRequest{
		ID:       "task-no-sandbox",
		Command:  "echo hi",
		Explicit: true,
	}); err == nil {
		t.Fatal("missing sandbox must return error instead of panic")
	}
	emptyProject := NewTaskManagerBackgroundLauncher("", "")
	if _, err := emptyProject.Start(ctx, harness.BackgroundRequest{
		ID:       "task-no-project",
		Command:  "echo hi",
		Explicit: true,
	}); err == nil {
		t.Fatal("empty project name must return error")
	}
}
