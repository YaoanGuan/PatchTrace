package dispatch

import (
	"context"
	"fmt"
	"strings"

	"AIxVuln/harness"
	"AIxVuln/taskManager"
)

const backgroundReadLimitBytes = 64 * 1024

type taskManagerBackgroundLauncher struct {
	projectName string
	ownerTaskID string
}

var _ harness.BackgroundLauncher = (*taskManagerBackgroundLauncher)(nil)

// NewTaskManagerBackgroundLauncher adapts the existing sandbox background
// process APIs. It does not spawn host processes or create new storage.
func NewTaskManagerBackgroundLauncher(projectName, ownerTaskID string) *taskManagerBackgroundLauncher {
	return &taskManagerBackgroundLauncher{
		projectName: strings.TrimSpace(projectName),
		ownerTaskID: strings.TrimSpace(ownerTaskID),
	}
}

func (l *taskManagerBackgroundLauncher) Start(ctx context.Context, req harness.BackgroundRequest) (harness.BackgroundHandle, error) {
	if l == nil || l.projectName == "" {
		return harness.BackgroundHandle{}, fmt.Errorf("dispatch: background launcher project name is required")
	}
	if !req.Explicit {
		return harness.BackgroundHandle{}, fmt.Errorf("dispatch: background task requires explicit flag")
	}
	if strings.TrimSpace(req.Command) == "" {
		return harness.BackgroundHandle{}, fmt.Errorf("dispatch: background command is required")
	}
	if err := ctx.Err(); err != nil {
		return harness.BackgroundHandle{}, err
	}
	snapshot, err := taskManager.StartSandboxBackgroundProcess(taskManager.BackgroundProcessStartOptions{
		ProjectName: l.projectName,
		OwnerTaskID: l.ownerTaskID,
		Command:     req.Command,
		Reason:      req.Description,
		RequestID:   req.ID,
	})
	if err != nil {
		return harness.BackgroundHandle{}, err
	}
	taskID := req.ID
	if taskID == "" {
		taskID = snapshot.SessionID
	}
	return harness.BackgroundHandle{TaskID: taskID, SessionID: snapshot.SessionID}, nil
}

func (l *taskManagerBackgroundLauncher) Read(ctx context.Context, handle harness.BackgroundHandle) (harness.BackgroundOutput, error) {
	if l == nil || l.projectName == "" {
		return harness.BackgroundOutput{}, fmt.Errorf("dispatch: background launcher project name is required")
	}
	if strings.TrimSpace(handle.SessionID) == "" {
		return harness.BackgroundOutput{}, fmt.Errorf("dispatch: background session id is required")
	}
	if err := ctx.Err(); err != nil {
		return harness.BackgroundOutput{}, err
	}
	result, err := taskManager.ReadBackgroundProcess(l.projectName, handle.SessionID, l.ownerTaskID, 0, 0, backgroundReadLimitBytes, 0)
	if err != nil {
		return harness.BackgroundOutput{}, err
	}
	return harness.BackgroundOutput{
		ExitCode: result.Session.ExitCode,
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
		Running:  result.Session.Running,
	}, nil
}

func (l *taskManagerBackgroundLauncher) Kill(ctx context.Context, handle harness.BackgroundHandle) error {
	if l == nil || l.projectName == "" {
		return fmt.Errorf("dispatch: background launcher project name is required")
	}
	if strings.TrimSpace(handle.SessionID) == "" {
		return fmt.Errorf("dispatch: background session id is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := taskManager.TerminateBackgroundProcess(l.projectName, handle.SessionID, l.ownerTaskID, "harness", "harness background cleanup", "KILL")
	return err
}
