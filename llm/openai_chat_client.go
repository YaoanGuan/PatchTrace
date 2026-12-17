package llm

import (
	"AIxVuln/misc"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/shared"
)

// OpenAIChatClient implements Client using the official openai/openai-go SDK's
// Chat Completions API (/v1/chat/completions).
type OpenAIChatClient struct {
	cli           openai.Client
	configSection string
	baseURL       string
}

// NewOpenAIChatClient creates a client that uses the Chat Completions API.
// configSection is the config.ini section (e.g. "decision", "ops") used to
// read per-section overrides such as STREAM.
func NewOpenAIChatClient(configSection, baseURL string, opts ...option.RequestOption) *OpenAIChatClient {
	return &OpenAIChatClient{
		cli:           openai.NewClient(opts...),
		configSection: configSection,
		baseURL:       baseURL,
	}
}

// requiresReasoningContent reports whether the endpoint expects the
// reasoning_content field to be echoed back on assistant tool-call messages.
// DeepSeek thinking mode rejects histories that omit it, even when the stored
// reasoning trace is empty.
func (c *OpenAIChatClient) requiresReasoningContent(model string) bool {
	if c == nil {
		return false
	}
	if strings.Contains(strings.ToLower(c.baseURL), "deepseek") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "deepseek")
}

// Chat implements Client.Chat via the Chat Completions API.
func (c *OpenAIChatClient) Chat(ctx context.Context, model string, messages []Message, tools []ToolDef) (Response, error) {
	msgs := messagesToChatParamsForProvider(messages, c.requiresReasoningContent(model))
	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(model),
		Messages: msgs,
	}
	maxOutput := c.maxOutputTokens()
	if maxOutput > 0 {
		// Keep both fields for better compatibility with OpenAI-compatible providers.
		params.MaxCompletionTokens = openai.Int(maxOutput)
		params.MaxTokens = openai.Int(maxOutput)
	}

	if len(tools) > 0 {
		params.Tools = toolDefsToChatTools(tools)
	}

	streamVal := misc.GetConfigValueDefault(c.configSection, "STREAM", "")
	if streamVal == "" {
		streamVal = misc.GetConfigValueDefault("main_setting", "STREAM", "false")
	}
	useStream := strings.EqualFold(streamVal, "true")

	if useStream {
		return c.chatStream(ctx, params)
	}
	return c.chatSync(ctx, params)
}

func (c *OpenAIChatClient) maxOutputTokens() int64 {
	return ConfiguredMaxOutputTokens(c.configSection)
}

// chatSync performs a non-streaming Chat Completions request.
func (c *OpenAIChatClient) chatSync(ctx context.Context, params openai.ChatCompletionNewParams) (Response, error) {
	resp, err := c.cli.Chat.Completions.New(ctx, params)
	if err != nil {
		return Response{}, err
	}
	return fromChatCompletion(resp)
}

// chatStream performs a streaming Chat Completions request and accumulates
// the full response before returning.
func (c *OpenAIChatClient) chatStream(ctx context.Context, params openai.ChatCompletionNewParams) (Response, error) {
	stream := c.cli.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()

	var r Response
	// Map of tool-call index → ToolCall being accumulated.
	tcMap := make(map[int]*ToolCall)

	for stream.Next() {
		chunk := stream.Current()
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		r.Content += delta.Content
		r.ReasoningContent += reasoningContentFromExtraFields(delta.JSON.ExtraFields)
		for _, tc := range delta.ToolCalls {
			idx := int(tc.Index)
			existing, ok := tcMap[idx]
			if !ok {
				existing = &ToolCall{}
				tcMap[idx] = existing
			}
			if tc.ID != "" {
				existing.ID = tc.ID
			}
			if tc.Function.Name != "" {
				existing.Name += tc.Function.Name
			}
			existing.Arguments += tc.Function.Arguments
		}
	}
	if err := stream.Err(); err != nil {
		return Response{}, err
	}

	// Collect tool calls in index order.
	if len(tcMap) > 0 {
		r.ToolCalls = make([]ToolCall, 0, len(tcMap))
		for i := 0; i < len(tcMap); i++ {
			if tc, ok := tcMap[i]; ok {
				r.ToolCalls = append(r.ToolCalls, *tc)
			}
		}
	}

	if r.Content == "" && len(r.ToolCalls) == 0 {
		return Response{Content: "empty streaming response"}, nil
	}
	return r, nil
}

// --- conversion helpers: llm types → Chat Completions params ---

func messagesToChatParams(msgs []Message) []openai.ChatCompletionMessageParamUnion {
	return messagesToChatParamsForProvider(msgs, false)
}

func messagesToChatParamsForProvider(msgs []Message, includeEmptyReasoning bool) []openai.ChatCompletionMessageParamUnion {
	out := make([]openai.ChatCompletionMessageParamUnion, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			out = append(out, openai.ChatCompletionMessageParamUnion{
				OfSystem: &openai.ChatCompletionSystemMessageParam{
					Content: openai.ChatCompletionSystemMessageParamContentUnion{
						OfString: openai.String(m.Content),
					},
				},
			})
		case RoleUser:
			out = append(out, openai.ChatCompletionMessageParamUnion{
				OfUser: &openai.ChatCompletionUserMessageParam{
					Content: openai.ChatCompletionUserMessageParamContentUnion{
						OfString: openai.String(m.Content),
					},
				},
			})
		case RoleAssistant:
			asst := &openai.ChatCompletionAssistantMessageParam{
				Content: openai.ChatCompletionAssistantMessageParamContentUnion{
					OfString: openai.String(m.Content),
				},
			}
			if m.ReasoningContent != "" || (includeEmptyReasoning && len(m.ToolCalls) > 0) {
				asst.SetExtraFields(map[string]any{"reasoning_content": m.ReasoningContent})
			}
			if len(m.ToolCalls) > 0 {
				for _, tc := range m.ToolCalls {
					asst.ToolCalls = append(asst.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
						OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
							ID: tc.ID,
							Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
								Name:      tc.Name,
								Arguments: tc.Arguments,
							},
						},
					})
				}
			}
			out = append(out, openai.ChatCompletionMessageParamUnion{
				OfAssistant: asst,
			})
		case RoleTool:
			out = append(out, openai.ChatCompletionMessageParamUnion{
				OfTool: &openai.ChatCompletionToolMessageParam{
					ToolCallID: m.ToolCallID,
					Content: openai.ChatCompletionToolMessageParamContentUnion{
						OfString: openai.String(m.Content),
					},
				},
			})
		}
	}
	return out
}

func toolDefsToChatTools(defs []ToolDef) []openai.ChatCompletionToolUnionParam {
	out := make([]openai.ChatCompletionToolUnionParam, len(defs))
	for i, d := range defs {
		out[i] = openai.ChatCompletionToolUnionParam{
			OfFunction: &openai.ChatCompletionFunctionToolParam{
				Function: shared.FunctionDefinitionParam{
					Name:        d.Name,
					Description: openai.String(d.Description),
					Parameters:  shared.FunctionParameters(d.Parameters),
				},
			},
		}
	}
	return out
}

// --- conversion helpers: Chat Completions output → llm types ---

func fromChatCompletion(resp *openai.ChatCompletion) (Response, error) {
	if len(resp.Choices) == 0 {
		return Response{}, fmt.Errorf("empty response (finish_reason=none)")
	}
	msg := resp.Choices[0].Message
	r := Response{
		Content:          msg.Content,
		ReasoningContent: reasoningContentFromExtraFields(msg.JSON.ExtraFields),
	}
	if resp.Usage.TotalTokens > 0 {
		r.Usage = Usage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		}
	}
	for _, tc := range msg.ToolCalls {
		if tc.Type == "function" {
			fn := tc.AsFunction()
			r.ToolCalls = append(r.ToolCalls, ToolCall{
				ID:        fn.ID,
				Name:      fn.Function.Name,
				Arguments: fn.Function.Arguments,
			})
		}
	}
	return r, nil
}

// reasoningContentFromExtraFields extracts the non-standard reasoning_content
// field returned by DeepSeek and other OpenAI-compatible reasoning models.
func reasoningContentFromExtraFields(fields map[string]respjson.Field) string {
	field, ok := fields["reasoning_content"]
	if !ok {
		return ""
	}
	raw := field.Raw()
	if raw == "" || raw == "null" {
		return ""
	}
	var out string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return ""
	}
	return out
}
