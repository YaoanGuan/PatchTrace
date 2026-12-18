package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// PermissionDecision is the outcome of a permission check.
type PermissionDecision string

const (
	PermissionAllow PermissionDecision = "allow"
	PermissionDeny  PermissionDecision = "deny"
	PermissionAsk   PermissionDecision = "ask"
)

// PermissionRequest describes one tool invocation to authorize.
type PermissionRequest struct {
	ToolCall       ToolCall
	Workspace      string
	NonInteractive bool
}

// PermissionChecker returns allow, deny or ask for a tool call.
type PermissionChecker interface {
	Check(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error)
}

// Approver resolves an ask decision, for example by prompting a human.
type Approver func(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error)

// StaticPermission enforces DENY_LIST rules, workspace path confinement and a
// final approver callback, in that order.
type StaticPermission struct {
	DenyList  []string
	Approver  Approver
	Workspace string
}

// NewStaticPermission creates a checker with the given deny rules and approver.
func NewStaticPermission(denyList []string, approver Approver) *StaticPermission {
	return &StaticPermission{
		DenyList: append([]string(nil), denyList...),
		Approver: approver,
	}
}

// Check applies DENY_LIST first, then workspace path rules, then the approver.
// A non-interactive ask is always denied.
func (p *StaticPermission) Check(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error) {
	if p == nil {
		return PermissionDeny, "permission checker is nil", nil
	}
	haystack := strings.ToLower(req.ToolCall.Name + " " + string(req.ToolCall.Args))
	for _, rawRule := range p.DenyList {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if strings.Contains(haystack, rule) {
			return PermissionDeny, fmt.Sprintf("denied by DENY_LIST rule %q", rawRule), nil
		}
	}

	workspace := strings.TrimSpace(req.Workspace)
	if workspace == "" {
		workspace = strings.TrimSpace(p.Workspace)
	}
	if workspace != "" {
		if outside, path := findOutsideWorkspace(workspace, req.ToolCall.Args); outside {
			return PermissionDeny, fmt.Sprintf("path outside workspace: %s", path), nil
		}
	}

	if p.Approver == nil {
		return PermissionAllow, "", nil
	}
	decision, reason, err := p.Approver(ctx, req)
	if err != nil {
		return PermissionDeny, err.Error(), err
	}
	switch decision {
	case PermissionAllow, PermissionDeny, PermissionAsk:
	default:
		return PermissionDeny, fmt.Sprintf("invalid permission decision %q", decision), nil
	}
	if decision == PermissionAsk && req.NonInteractive {
		return PermissionDeny, "non-interactive mode requires approval; denied", nil
	}
	return decision, reason, nil
}

func findOutsideWorkspace(workspace string, args json.RawMessage) (bool, string) {
	if len(args) == 0 {
		return false, ""
	}
	var decoded any
	if err := json.Unmarshal(args, &decoded); err != nil {
		return false, ""
	}
	return walkWorkspaceArgs(workspace, decoded)
}

func walkWorkspaceArgs(workspace string, value any) (bool, string) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if isPathKey(key) {
				if path, ok := child.(string); ok && strings.TrimSpace(path) != "" {
					if !withinWorkspace(workspace, path) {
						return true, path
					}
					continue
				}
			}
			if outside, path := walkWorkspaceArgs(workspace, child); outside {
				return true, path
			}
		}
	case []any:
		for _, child := range v {
			if outside, path := walkWorkspaceArgs(workspace, child); outside {
				return true, path
			}
		}
	}
	return false, ""
}

func isPathKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "path", "file", "file_path", "filepath", "dir", "directory", "cwd":
		return true
	default:
		return false
	}
}

func withinWorkspace(workspace, candidate string) bool {
	root, err := filepath.Abs(workspace)
	if err != nil {
		root = filepath.Clean(workspace)
	}
	root = filepath.Clean(root)
	candidate = strings.TrimSpace(candidate)
	var target string
	if filepath.IsAbs(candidate) {
		target = filepath.Clean(candidate)
	} else {
		target = filepath.Clean(filepath.Join(root, candidate))
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}
