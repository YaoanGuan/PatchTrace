package harness

import (
	"fmt"
	"regexp"
	"strings"
)

var mcpNamePartRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// MCPToolName returns the namespaced harness tool name for an MCP server/tool
// pair. Empty names, invalid characters, and embedded namespace separators are
// rejected.
func MCPToolName(server, tool string) (string, error) {
	if !validMCPNamePart(server) {
		return "", fmt.Errorf("harness: invalid MCP server name %q", server)
	}
	if !validMCPNamePart(tool) {
		return "", fmt.Errorf("harness: invalid MCP tool name %q", tool)
	}
	return "mcp__" + server + "__" + tool, nil
}

func validMCPNamePart(part string) bool {
	if part == "" || !mcpNamePartRe.MatchString(part) {
		return false
	}
	return !strings.Contains(part, "__")
}

// MCPPolicy decides whether an MCP server/tool pair may be exposed in the
// harness. Implementations must fail closed.
type MCPPolicy interface {
	Allow(server, tool string) bool
}

// DenyAllMCP rejects every MCP server/tool pair.
type DenyAllMCP struct{}

// Allow always returns false.
func (DenyAllMCP) Allow(server, tool string) bool { return false }

// AllowListMCP permits only explicitly listed server/tool pairs. The zero
// value denies everything.
type AllowListMCP struct {
	allowed map[string]struct{}
}

// NewAllowListMCP builds an allowlist policy from explicit server/tool pairs.
func NewAllowListMCP(pairs ...[2]string) *AllowListMCP {
	allowed := make(map[string]struct{}, len(pairs))
	for _, pair := range pairs {
		allowed[mcpPolicyKey(pair[0], pair[1])] = struct{}{}
	}
	return &AllowListMCP{allowed: allowed}
}

func mcpPolicyKey(server, tool string) string {
	return server + "\x00" + tool
}

// Allow reports whether server/tool was explicitly allowed.
func (p AllowListMCP) Allow(server, tool string) bool {
	if len(p.allowed) == 0 {
		return false
	}
	_, ok := p.allowed[mcpPolicyKey(server, tool)]
	return ok
}

// RegisterMCP validates the namespace and host policy, then registers the
// namespaced tool. Disallowed or colliding registrations leave the registry
// unchanged.
func (r *Registry) RegisterMCP(server string, policy MCPPolicy, def ToolDef, fn ToolFunc) error {
	if r == nil {
		return fmt.Errorf("harness: nil registry")
	}
	if policy == nil {
		return fmt.Errorf("harness: MCP policy is required")
	}
	toolName := strings.TrimSpace(def.Name)
	if fn == nil {
		return fmt.Errorf("harness: MCP tool %q handler is required", toolName)
	}
	fullName, err := MCPToolName(server, toolName)
	if err != nil {
		return err
	}
	if !policy.Allow(server, toolName) {
		return fmt.Errorf("harness: MCP tool %s is not allowed by host policy", fullName)
	}
	def.Name = fullName
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registerLocked(def, fn)
}
