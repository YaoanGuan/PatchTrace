package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPToolNameNamespaced(t *testing.T) {
	got, err := MCPToolName("github", "create_issue")
	if err != nil {
		t.Fatalf("MCPToolName: %v", err)
	}
	if got != "mcp__github__create_issue" {
		t.Fatalf("MCPToolName = %q, want %q", got, "mcp__github__create_issue")
	}
	got, err = MCPToolName("my-server", "get-file_v2")
	if err != nil {
		t.Fatalf("MCPToolName allowed chars: %v", err)
	}
	if got != "mcp__my-server__get-file_v2" {
		t.Fatalf("MCPToolName = %q", got)
	}
	invalid := [][2]string{
		{"", "tool"},
		{"server", ""},
		{"bad/server", "tool"},
		{"server", "bad/tool"},
		{"bad:server", "tool"},
		{"server", "bad tool"},
		{"bad server", "tool"},
		{"server", "bad:tool"},
		{"server", "bad.tool"},
	}
	for _, pair := range invalid {
		if name, err := MCPToolName(pair[0], pair[1]); err == nil {
			t.Errorf("MCPToolName(%q, %q) = %q, want error", pair[0], pair[1], name)
		}
	}
}

func TestMCPHostPolicyDefaultDeny(t *testing.T) {
	var zero AllowListMCP
	var deny DenyAllMCP
	policies := []MCPPolicy{zero, deny, NewAllowListMCP()}
	for _, policy := range policies {
		for _, pair := range [][2]string{{"github", "create_issue"}, {"", ""}, {"any", "tool"}} {
			if policy.Allow(pair[0], pair[1]) {
				t.Errorf("policy %#v allowed %q/%q, want default deny", policy, pair[0], pair[1])
			}
		}
	}
	allow := NewAllowListMCP([2]string{"github", "create_issue"})
	if !allow.Allow("github", "create_issue") {
		t.Fatal("allowlist should allow configured pair")
	}
	if allow.Allow("github", "delete_repo") {
		t.Fatal("allowlist allowed unconfigured tool")
	}
	if allow.Allow("other", "create_issue") {
		t.Fatal("allowlist allowed unconfigured server")
	}
}

func TestMCPDisallowedToolNotExposed(t *testing.T) {
	reg := NewRegistry()
	policy := NewAllowListMCP([2]string{"github", "create_issue"})
	def := ToolDef{Name: "delete_repo", Description: "delete repo"}
	err := reg.RegisterMCP("github", policy, def, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "deleted", nil
	})
	if err == nil {
		t.Fatal("RegisterMCP with disallowed policy must return error")
	}
	for _, tool := range reg.Tools() {
		if tool.Name == "mcp__github__delete_repo" || strings.Contains(tool.Name, "delete_repo") {
			t.Fatalf("disallowed MCP tool exposed: %q", tool.Name)
		}
	}
	if err := reg.RegisterMCP("github", DenyAllMCP{}, ToolDef{Name: "create_issue"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err == nil {
		t.Fatal("DenyAllMCP must reject registration")
	}
	if err := reg.RegisterMCP("github", nil, ToolDef{Name: "create_issue"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "ok", nil
	}); err == nil {
		t.Fatal("nil policy must fail closed")
	}
	if len(reg.Tools()) != 0 {
		t.Fatalf("registry mutated after denied registrations: %+v", reg.Tools())
	}
}

func TestMCPNameCollisionRejected(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "mcp__github__create_issue"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "original", nil
	}); err != nil {
		t.Fatalf("seed Register: %v", err)
	}
	policy := NewAllowListMCP([2]string{"github", "create_issue"})
	err := reg.RegisterMCP("github", policy, ToolDef{Name: "create_issue"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "overwrite", nil
	})
	if err == nil {
		t.Fatal("MCP registration colliding with existing tool must fail")
	}
	tools := reg.Tools()
	if len(tools) != 1 || tools[0].Name != "mcp__github__create_issue" || tools[0].Description != "" {
		t.Fatalf("existing registration overwritten: %+v", tools)
	}
	res := reg.Dispatch(context.Background(), ToolCall{ID: "c1", Name: "mcp__github__create_issue", Args: json.RawMessage(`{}`)})
	if res.IsError || res.Content != "original" {
		t.Fatalf("collision mutated original tool: %+v", res)
	}

	reg2 := NewRegistry()
	policy2 := NewAllowListMCP([2]string{"github", "create_issue"})
	if err := reg2.RegisterMCP("github", policy2, ToolDef{Name: "create_issue", Description: "first"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "first", nil
	}); err != nil {
		t.Fatalf("first RegisterMCP: %v", err)
	}
	if err := reg2.RegisterMCP("github", policy2, ToolDef{Name: "create_issue", Description: "second"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "second", nil
	}); err == nil {
		t.Fatal("duplicate MCP name registration must fail")
	}
	if got := reg2.Tools(); len(got) != 1 || got[0].Description != "first" {
		t.Fatalf("duplicate MCP overwrote original: %+v", got)
	}
}

func TestMCPAllowedToolDispatch(t *testing.T) {
	reg := NewRegistry()
	policy := NewAllowListMCP([2]string{"github", "create_issue"})
	if err := reg.RegisterMCP("github", policy, ToolDef{
		Name:        "create_issue",
		Description: "create a github issue",
	}, func(ctx context.Context, args json.RawMessage) (string, error) {
		var payload struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(args, &payload); err != nil {
			return "", err
		}
		return "created:" + payload.Title, nil
	}); err != nil {
		t.Fatalf("RegisterMCP allowed: %v", err)
	}
	tools := reg.Tools()
	if len(tools) != 1 || tools[0].Name != "mcp__github__create_issue" {
		t.Fatalf("tools = %+v, want namespaced MCP tool", tools)
	}
	res := reg.Dispatch(context.Background(), ToolCall{
		ID:   "call-1",
		Name: "mcp__github__create_issue",
		Args: json.RawMessage(`{"title":"bug"}`),
	})
	if res.IsError {
		t.Fatalf("allowed MCP dispatch error: %s", res.Content)
	}
	if res.Content != "created:bug" {
		t.Fatalf("dispatch content = %q", res.Content)
	}
}
