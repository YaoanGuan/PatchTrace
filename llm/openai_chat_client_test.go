package llm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/respjson"
)

func TestMessagesToChatParamsPassesReasoningContentBack(t *testing.T) {
	msgs := []Message{
		{
			Role:             RoleAssistant,
			Content:          "calling tool",
			ReasoningContent: "I should inspect the login endpoint first.",
			ToolCalls: []ToolCall{{
				ID:        "call-1",
				Name:      "Tool-ReadFile",
				Arguments: `{"path":"app.py"}`,
			}},
		},
		{
			Role:       RoleTool,
			Content:    "ok",
			ToolCallID: "call-1",
		},
	}

	params := messagesToChatParams(msgs)
	if len(params) != 2 || params[0].OfAssistant == nil {
		t.Fatalf("unexpected params: %#v", params)
	}
	raw, err := json.Marshal(params[0].OfAssistant)
	if err != nil {
		t.Fatalf("marshal assistant param: %v", err)
	}
	if !strings.Contains(string(raw), `"reasoning_content":"I should inspect the login endpoint first."`) {
		t.Fatalf("assistant message missing reasoning_content: %s", raw)
	}

	plain := messagesToChatParams([]Message{{Role: RoleAssistant, Content: "hi"}})
	plainRaw, err := json.Marshal(plain[0].OfAssistant)
	if err != nil {
		t.Fatalf("marshal plain assistant param: %v", err)
	}
	if strings.Contains(string(plainRaw), "reasoning_content") {
		t.Fatalf("empty reasoning_content must be omitted: %s", plainRaw)
	}
}

func TestFromChatCompletionCapturesReasoningContent(t *testing.T) {
	var resp openai.ChatCompletion
	payload := `{
		"id":"chatcmpl-1",
		"object":"chat.completion",
		"created":1,
		"model":"deepseek-flash",
		"choices":[{
			"index":0,
			"finish_reason":"tool_calls",
			"message":{
				"role":"assistant",
				"content":"",
				"reasoning_content":"thinking trace",
				"tool_calls":[{
					"id":"call-1",
					"type":"function",
					"function":{"name":"Tool-ReadFile","arguments":"{}"}
				}]
			}
		}],
		"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}
	}`
	if err := json.Unmarshal([]byte(payload), &resp); err != nil {
		t.Fatalf("unmarshal chat completion: %v", err)
	}
	got, err := fromChatCompletion(&resp)
	if err != nil {
		t.Fatalf("fromChatCompletion: %v", err)
	}
	if got.ReasoningContent != "thinking trace" {
		t.Fatalf("reasoning_content = %q, want %q", got.ReasoningContent, "thinking trace")
	}
	if msg := ResponseToMessage(got); msg.ReasoningContent != "thinking trace" {
		t.Fatalf("ResponseToMessage reasoning_content = %q, want %q", msg.ReasoningContent, "thinking trace")
	}
}

func TestReasoningContentFromExtraFields(t *testing.T) {
	fields := map[string]respjson.Field{
		"reasoning_content": respjson.NewField(`"step by step"`),
	}
	if got := reasoningContentFromExtraFields(fields); got != "step by step" {
		t.Fatalf("reasoningContentFromExtraFields = %q, want %q", got, "step by step")
	}
	if got := reasoningContentFromExtraFields(nil); got != "" {
		t.Fatalf("nil fields = %q, want empty", got)
	}
}

func TestMessagesToChatParamsPreservesEmptyReasoningForDeepSeekToolCalls(t *testing.T) {
	msgs := []Message{{
		Role:      RoleAssistant,
		ToolCalls: []ToolCall{{ID: "call-1", Name: "Tool-ReadFile", Arguments: "{}"}},
	}}
	raw, err := json.Marshal(messagesToChatParamsForProvider(msgs, true)[0].OfAssistant)
	if err != nil {
		t.Fatalf("marshal assistant param: %v", err)
	}
	if !strings.Contains(string(raw), `"reasoning_content":""`) {
		t.Fatalf("deepseek tool-call assistant message must carry reasoning_content even when empty: %s", raw)
	}
	rawDefault, err := json.Marshal(messagesToChatParams(msgs)[0].OfAssistant)
	if err != nil {
		t.Fatalf("marshal default assistant param: %v", err)
	}
	if strings.Contains(string(rawDefault), "reasoning_content") {
		t.Fatalf("non-deepseek provider must not receive reasoning_content: %s", rawDefault)
	}
}

func TestOpenAIChatClientRequiresReasoningContent(t *testing.T) {
	if !(&OpenAIChatClient{baseURL: "https://api.deepseek.com"}).requiresReasoningContent("deepseek-flash") {
		t.Fatal("api.deepseek.com must require reasoning_content")
	}
	if !(&OpenAIChatClient{baseURL: "https://gateway.example.com/v1"}).requiresReasoningContent("deepseek-reasoner") {
		t.Fatal("deepseek model on custom gateway must require reasoning_content")
	}
	if (&OpenAIChatClient{baseURL: "https://api.openai.com/v1"}).requiresReasoningContent("gpt-4o-mini") {
		t.Fatal("openai model must not require reasoning_content")
	}
}
