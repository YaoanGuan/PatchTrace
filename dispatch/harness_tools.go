package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/harness"
	"AIxVuln/safety"
)

// NewGuardedSandboxRuntime wraps a SandboxRuntime with the configured fail-closed
// command guardrail and POC gate semantics used by the graph lane. A nil
// guardrail returns inner unchanged so default-off behavior is preserved.
func NewGuardedSandboxRuntime(inner runtime.SandboxRuntime, guardrail safety.Guardrail, auditor safety.Auditor, approve Approver) runtime.SandboxRuntime {
	if inner == nil || guardrail == nil {
		return inner
	}
	return &guardedRuntime{
		inner:   inner,
		checker: &safety.Checker{Guardrail: guardrail, Auditor: auditor},
		approve: approve,
	}
}

// NewSandboxToolDispatcher exposes one controlled exec tool bound to the
// project's existing guarded SandboxRuntime. It never starts a host process:
// every invocation crosses the runtime boundary and errors become structured
// harness tool errors.
func NewSandboxToolDispatcher(rt runtime.SandboxRuntime, projectID string) (*harness.Registry, error) {
	if rt == nil {
		return nil, errors.New("dispatch: sandbox tool dispatcher requires a runtime")
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("dispatch: sandbox tool dispatcher requires a project id")
	}
	reg := harness.NewRegistry()
	def := harness.ToolDef{
		Name:        "exec",
		Description: "Run one command inside the project's sandbox container.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":         map[string]any{"type": "string"},
				"workdir":         map[string]any{"type": "string"},
				"timeout_seconds": map[string]any{"type": "integer"},
			},
			"required": []any{"command"},
		},
	}
	if err := reg.Register(def, func(ctx context.Context, args json.RawMessage) (string, error) {
		var payload struct {
			Command        string `json:"command"`
			Workdir        string `json:"workdir"`
			TimeoutSeconds int    `json:"timeout_seconds"`
		}
		if err := json.Unmarshal(args, &payload); err != nil {
			return "", fmt.Errorf("invalid exec arguments: %w", err)
		}
		if strings.TrimSpace(payload.Command) == "" {
			return "", errors.New("exec command is required")
		}
		var timeout time.Duration
		if payload.TimeoutSeconds > 0 {
			timeout = time.Duration(payload.TimeoutSeconds) * time.Second
		}
		result, err := rt.Exec(ctx, projectID, runtime.ExecRequest{
			Command: payload.Command,
			Workdir: payload.Workdir,
			Timeout: timeout,
		})
		if err == nil && result.Err != nil {
			err = result.Err
		}
		if err != nil {
			return "", fmt.Errorf("sandbox exec: %w", err)
		}
		out, marshalErr := json.Marshal(map[string]any{
			"exit_code": result.ExitCode,
			"stdout":    result.Stdout,
			"stderr":    result.Stderr,
		})
		if marshalErr != nil {
			return "", marshalErr
		}
		return string(out), nil
	}); err != nil {
		return nil, fmt.Errorf("dispatch: register sandbox exec tool: %w", err)
	}
	return reg, nil
}
