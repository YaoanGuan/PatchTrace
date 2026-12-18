package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// SummarizeFunc compresses an over-limit conversation history into a summary.
type SummarizeFunc func(ctx context.Context, messages []Message, activeRequest string) (string, error)

const (
	spillPreviewRunes = 500
	spillMarkerPrefix = "\n...[Truncated; full output saved to "
)

// Compactor implements the four-level context reduction ladder: spill large
// tool results to files, snip old messages, micro-compact old tool results and
// finally summarize through an injected model callback.
type Compactor struct {
	Workspace            string
	Summarize            SummarizeFunc
	BatchCharLimit       int
	LargeResultCharLimit int
	TriggerMessages      int
	TargetMessages       int
	ContextCharLimit     int
	KeepRecentResults    int
	NearLimitRatio       float64

	mu      sync.Mutex
	counter int
}

// NewCompactor creates a compactor rooted at workspace with default budgets.
func NewCompactor(workspace string) *Compactor {
	c := &Compactor{Workspace: workspace}
	c.ensureDefaults()
	return c
}

func (c *Compactor) ensureDefaults() {
	if c.BatchCharLimit <= 0 {
		c.BatchCharLimit = DefaultCompactBatchLimit
	}
	if c.LargeResultCharLimit <= 0 {
		c.LargeResultCharLimit = DefaultCompactLargeLimit
	}
	if c.TriggerMessages <= 0 {
		c.TriggerMessages = DefaultCompactTriggerMsgs
	}
	if c.TargetMessages <= 0 {
		c.TargetMessages = DefaultCompactTargetMsgs
	}
	if c.ContextCharLimit <= 0 {
		c.ContextCharLimit = DefaultCompactContextLimit
	}
	if c.KeepRecentResults <= 0 {
		c.KeepRecentResults = DefaultCompactKeepResults
	}
	if c.NearLimitRatio <= 0 {
		c.NearLimitRatio = DefaultCompactNearLimitRate
	}
	if strings.TrimSpace(c.Workspace) == "" {
		c.Workspace = "."
	}
	if abs, err := filepath.Abs(c.Workspace); err == nil {
		c.Workspace = abs
	}
}

func (c *Compactor) toolResultPath(callID string, fallbackIndex int) string {
	name := sanitizeFilePart(callID)
	if name == "" {
		name = fmt.Sprintf("tool-result-%d", fallbackIndex)
	}
	return filepath.Join(c.Workspace, ".task_outputs", "tool-results", name+".txt")
}

func sanitizeFilePart(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" || strings.Contains(out, "..") {
		out = strings.ReplaceAll(b.String(), "..", "_")
	}
	return out
}

func (c *Compactor) spillContent(content, callID string, index int) (string, string, error) {
	path := c.toolResultPath(callID, index)
	if err := atomicWriteFile(path, []byte(content)); err != nil {
		return "", "", err
	}
	runes := []rune(content)
	preview := content
	if len(runes) > spillPreviewRunes {
		preview = string(runes[:spillPreviewRunes])
	}
	replacement := preview + spillMarkerPrefix + path + "]"
	return replacement, path, nil
}

func isSpilled(content string) bool {
	return strings.Contains(content, spillMarkerPrefix)
}

// SpillToolResults writes oversized tool results (or the largest results in a
// batch above BatchCharLimit) to recoverable files and replaces them with a
// preview plus the absolute file path.
func (c *Compactor) SpillToolResults(ctx context.Context, messages []Message) ([]Message, error) {
	if c == nil {
		return nil, fmt.Errorf("harness: compactor is nil")
	}
	c.ensureDefaults()
	out := cloneMessages(messages)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	totalTool := func() int {
		total := 0
		for _, msg := range out {
			if msg.Role == RoleTool {
				total += len(msg.Content)
			}
		}
		return total
	}
	largestIndex := func() (int, int) {
		idx := -1
		maxLen := -1
		for i, msg := range out {
			if msg.Role != RoleTool || isSpilled(msg.Content) {
				continue
			}
			if len(msg.Content) > maxLen {
				maxLen = len(msg.Content)
				idx = i
			}
		}
		return idx, maxLen
	}

	for {
		total := totalTool()
		idx, maxLen := largestIndex()
		if idx < 0 {
			break
		}
		if maxLen <= c.LargeResultCharLimit && total <= c.BatchCharLimit {
			break
		}
		replacement, _, err := c.spillContent(out[idx].Content, out[idx].ToolCallID, idx)
		if err != nil {
			return nil, fmt.Errorf("harness: spill tool result: %w", err)
		}
		out[idx].Content = replacement
	}
	return out, nil
}

// Snip archives the complete history to .transcripts/ and keeps the tail near
// TargetMessages, protecting the active request and tool-call/result pairs.
func (c *Compactor) Snip(ctx context.Context, messages []Message, activeRequest string) ([]Message, error) {
	if c == nil {
		return nil, fmt.Errorf("harness: compactor is nil")
	}
	c.ensureDefaults()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(messages) <= c.TriggerMessages {
		return cloneMessages(messages), nil
	}
	if _, err := c.archiveTranscript(messages); err != nil {
		return nil, err
	}
	cut := len(messages) - c.TargetMessages
	if cut < 0 {
		cut = 0
	}
	if activeRequest != "" {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == RoleUser && strings.TrimSpace(messages[i].Content) == strings.TrimSpace(activeRequest) {
				if cut > i {
					cut = i
				}
				break
			}
		}
	}
	for cut > 0 && messages[cut].Role == RoleTool {
		cut--
	}
	if cut < 0 {
		cut = 0
	}
	return cloneMessages(messages[cut:]), nil
}

// MicroCompact replaces old tool results with recoverable previews until the
// estimated context drops to NearLimitRatio of ContextCharLimit, always keeping
// the most recent KeepRecentResults tool results intact.
func (c *Compactor) MicroCompact(ctx context.Context, messages []Message) ([]Message, error) {
	if c == nil {
		return nil, fmt.Errorf("harness: compactor is nil")
	}
	c.ensureDefaults()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := cloneMessages(messages)
	total := estimateChars(out)
	if total <= c.ContextCharLimit {
		return out, nil
	}
	nearLimit := int(float64(c.ContextCharLimit) * c.NearLimitRatio)
	if nearLimit <= 0 {
		nearLimit = c.ContextCharLimit
	}

	var toolIdx []int
	for i, msg := range out {
		if msg.Role == RoleTool {
			toolIdx = append(toolIdx, i)
		}
	}
	eligible := len(toolIdx) - c.KeepRecentResults
	if eligible < 0 {
		eligible = 0
	}
	for k := 0; k < eligible; k++ {
		if total <= nearLimit {
			break
		}
		idx := toolIdx[k]
		if isSpilled(out[idx].Content) {
			continue
		}
		oldLen := len(out[idx].Content)
		replacement, _, err := c.spillContent(out[idx].Content, out[idx].ToolCallID, idx)
		if err != nil {
			return nil, fmt.Errorf("harness: micro compact: %w", err)
		}
		out[idx].Content = replacement
		total = total - oldLen + len(out[idx].Content)
	}
	return out, nil
}

// SummarizeHistory is the last resort: it archives the transcript, calls the
// injected summarizer and returns a compacted history carrying the marker,
// active request, constraints and archive path.
func (c *Compactor) SummarizeHistory(ctx context.Context, messages []Message, activeRequest string) ([]Message, error) {
	if c == nil {
		return nil, fmt.Errorf("harness: compactor is nil")
	}
	c.ensureDefaults()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Summarize == nil {
		return cloneMessages(messages), nil
	}
	archivePath, err := c.archiveTranscript(messages)
	if err != nil {
		return nil, err
	}
	summary, err := c.Summarize(ctx, cloneMessages(messages), activeRequest)
	if err != nil {
		return nil, fmt.Errorf("harness: summarize history: %w", err)
	}
	constraints := make([]string, 0, 2)
	out := make([]Message, 0, 4)
	for _, msg := range messages {
		if msg.Role == RoleSystem && strings.TrimSpace(msg.Content) != "" {
			out = append(out, Message{Role: RoleSystem, Content: msg.Content})
			constraints = append(constraints, strings.TrimSpace(msg.Content))
		}
	}
	constraintText := "preserve active request, constraints and tool pairing"
	if len(constraints) > 0 {
		constraintText = strings.Join(constraints, " | ")
	}
	var b strings.Builder
	b.WriteString("[Compacted]\n")
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\nActive request: ")
	b.WriteString(activeRequest)
	b.WriteString("\nConstraints: ")
	b.WriteString(constraintText)
	b.WriteString("\nTranscript archive: ")
	b.WriteString(archivePath)
	out = append(out, Message{Role: RoleSystem, Content: b.String()})
	if strings.TrimSpace(activeRequest) != "" {
		out = append(out, Message{Role: RoleUser, Content: activeRequest})
	}
	return out, nil
}

// Compact applies the four-level ladder in cost order: spill, snip, micro,
// then summary. Cheaper levels stop once their limits are satisfied.
func (c *Compactor) Compact(ctx context.Context, messages []Message, activeRequest string) ([]Message, error) {
	if c == nil {
		return nil, fmt.Errorf("harness: compactor is nil")
	}
	c.ensureDefaults()
	cur, err := c.SpillToolResults(ctx, messages)
	if err != nil {
		return nil, err
	}
	if len(cur) <= c.TriggerMessages && estimateChars(cur) <= c.ContextCharLimit {
		return cur, nil
	}
	cur, err = c.Snip(ctx, cur, activeRequest)
	if err != nil {
		return nil, err
	}
	if estimateChars(cur) <= c.ContextCharLimit {
		return cur, nil
	}
	cur, err = c.MicroCompact(ctx, cur)
	if err != nil {
		return nil, err
	}
	if estimateChars(cur) <= c.ContextCharLimit {
		return cur, nil
	}
	if c.Summarize == nil {
		return cur, nil
	}
	return c.SummarizeHistory(ctx, cur, activeRequest)
}

// ValidateToolPairing reports orphan tool_use or tool_result messages.
func (c *Compactor) ValidateToolPairing(messages []Message) error {
	pending := make(map[string]struct{})
	ordered := make([]string, 0)
	flushMissing := func(reason string) error {
		if len(pending) == 0 {
			return nil
		}
		return fmt.Errorf("harness: tool pairing error: %s (missing results for %s)", reason, strings.Join(ordered, ", "))
	}
	for i, msg := range messages {
		switch msg.Role {
		case RoleAssistant:
			if len(msg.ToolCalls) == 0 {
				if err := flushMissing(fmt.Sprintf("assistant message %d before results", i)); err != nil {
					return err
				}
				continue
			}
			if err := flushMissing(fmt.Sprintf("new tool batch at message %d", i)); err != nil {
				return err
			}
			for _, call := range msg.ToolCalls {
				if call.ID == "" {
					return fmt.Errorf("harness: tool pairing error: assistant message %d has tool call without id", i)
				}
				if _, dup := pending[call.ID]; dup {
					return fmt.Errorf("harness: tool pairing error: duplicate tool call id %q", call.ID)
				}
				pending[call.ID] = struct{}{}
				ordered = append(ordered, call.ID)
			}
		case RoleTool:
			if len(pending) == 0 {
				return fmt.Errorf("harness: tool pairing error: orphan tool result %q at message %d", msg.ToolCallID, i)
			}
			if _, ok := pending[msg.ToolCallID]; !ok {
				return fmt.Errorf("harness: tool pairing error: tool result %q at message %d has no matching tool call", msg.ToolCallID, i)
			}
			delete(pending, msg.ToolCallID)
			for j, id := range ordered {
				if id == msg.ToolCallID {
					ordered = append(ordered[:j], ordered[j+1:]...)
					break
				}
			}
		default:
			if err := flushMissing(fmt.Sprintf("message %d", i)); err != nil {
				return err
			}
		}
	}
	return flushMissing("end of transcript")
}

func (c *Compactor) archiveTranscript(messages []Message) (string, error) {
	c.mu.Lock()
	c.counter++
	counter := c.counter
	c.mu.Unlock()
	dir := filepath.Join(c.Workspace, ".transcripts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("harness: create transcript dir: %w", err)
	}
	name := fmt.Sprintf("transcript-%06d.jsonl", counter)
	path := filepath.Join(dir, name)
	var b strings.Builder
	for _, msg := range messages {
		data, err := json.Marshal(msg)
		if err != nil {
			return "", fmt.Errorf("harness: marshal transcript message: %w", err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	if err := atomicWriteFile(path, []byte(b.String())); err != nil {
		return "", fmt.Errorf("harness: write transcript archive: %w", err)
	}
	return path, nil
}

func estimateChars(messages []Message) int {
	total := 0
	for _, msg := range messages {
		total += len(msg.Content)
		for _, call := range msg.ToolCalls {
			total += len(call.Args)
		}
	}
	return total
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".aixvuln-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
