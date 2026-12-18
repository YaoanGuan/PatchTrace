package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("walk %s: %v", dir, err)
	}
	return files
}

func findToolMessage(msgs []Message, callID string) (Message, bool) {
	for _, msg := range msgs {
		if msg.Role == RoleTool && msg.ToolCallID == callID {
			return msg, true
		}
	}
	return Message{}, false
}

func TestCompactSpillBudgets(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	c := NewCompactor(workspace)

	// Single tool result larger than LargeResultCharLimit is spilled.
	origLarge := strings.Repeat("A", DefaultCompactLargeLimit+5000)
	msgs := []Message{
		{Role: RoleUser, Content: "run"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call-large", Name: "big"}}},
		{Role: RoleTool, ToolCallID: "call-large", Content: origLarge},
	}
	out, err := c.SpillToolResults(ctx, msgs)
	if err != nil {
		t.Fatalf("SpillToolResults single: %v", err)
	}
	toolMsg, ok := findToolMessage(out, "call-large")
	if !ok {
		t.Fatal("call-large tool message missing after spill")
	}
	if strings.Contains(toolMsg.Content, origLarge) || len(toolMsg.Content) >= DefaultCompactLargeLimit {
		t.Fatalf("large tool result was not truncated: len=%d", len(toolMsg.Content))
	}
	largePath := filepath.Join(workspace, ".task_outputs", "tool-results", "call-large.txt")
	if !strings.Contains(toolMsg.Content, largePath) {
		t.Fatalf("spill preview missing recoverable path %q: %q", largePath, toolMsg.Content)
	}
	if got := readFileString(t, largePath); got != origLarge {
		t.Fatalf("spilled file content mismatch: got %d bytes want %d", len(got), len(origLarge))
	}
	if err := c.ValidateToolPairing(out); err != nil {
		t.Fatalf("pairing broken after spill: %v", err)
	}

	// Batch over BatchCharLimit: the largest result is spilled, smaller ones stay.
	ids := make([]string, 0, 9)
	contents := make([]string, 0, 9)
	contents = append(contents, strings.Repeat("L", 26000))
	for i := 1; i < 9; i++ {
		contents = append(contents, strings.Repeat(string(rune('a'+i)), 22000))
	}
	// Total = 26000 + 8*22000 = 202000 > 200000.
	calls := make([]ToolCall, 0, 9)
	batch := []Message{{Role: RoleUser, Content: "batch"}}
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("batch-%d", i)
		ids = append(ids, id)
		calls = append(calls, ToolCall{ID: id, Name: "t"})
	}
	batch = append(batch, Message{Role: RoleAssistant, ToolCalls: calls})
	for i := 0; i < 9; i++ {
		batch = append(batch, Message{Role: RoleTool, ToolCallID: ids[i], Content: contents[i]})
	}
	if err := c.ValidateToolPairing(batch); err != nil {
		t.Fatalf("batch fixture invalid: %v", err)
	}
	outBatch, err := c.SpillToolResults(ctx, batch)
	if err != nil {
		t.Fatalf("SpillToolResults batch: %v", err)
	}
	largestMsg, _ := findToolMessage(outBatch, ids[0])
	largestPath := filepath.Join(workspace, ".task_outputs", "tool-results", ids[0]+".txt")
	if !strings.Contains(largestMsg.Content, largestPath) || len(largestMsg.Content) >= len(contents[0]) {
		t.Fatalf("largest batch result not spilled: len=%d", len(largestMsg.Content))
	}
	if got := readFileString(t, largestPath); got != contents[0] {
		t.Fatalf("largest spilled file mismatch: %d vs %d bytes", len(got), len(contents[0]))
	}
	otherMsg, _ := findToolMessage(outBatch, ids[1])
	if otherMsg.Content != contents[1] {
		t.Fatalf("small result below budgets should not be spilled: len=%d", len(otherMsg.Content))
	}
	if err := c.ValidateToolPairing(outBatch); err != nil {
		t.Fatalf("pairing broken after batch spill: %v", err)
	}
}

func TestCompactPreservesToolPairs(t *testing.T) {
	c := NewCompactor(t.TempDir())
	valid := []Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "t"},
			{ID: "c2", Name: "t"},
		}},
		{Role: RoleTool, ToolCallID: "c1", Content: "r1"},
		{Role: RoleTool, ToolCallID: "c2", Content: "r2"},
		{Role: RoleAssistant, Content: "done"},
	}
	if err := c.ValidateToolPairing(valid); err != nil {
		t.Fatalf("valid transcript rejected: %v", err)
	}
	orphanResult := []Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleTool, ToolCallID: "ghost", Content: "r"},
	}
	if err := c.ValidateToolPairing(orphanResult); err == nil {
		t.Fatal("orphan tool result must be rejected")
	}
	orphanUse := []Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "t"}}},
	}
	if err := c.ValidateToolPairing(orphanUse); err == nil {
		t.Fatal("assistant tool_calls without tool result must be rejected")
	}
	missingSecond := []Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "t"}, {ID: "c2", Name: "t"}}},
		{Role: RoleTool, ToolCallID: "c1", Content: "r1"},
	}
	if err := c.ValidateToolPairing(missingSecond); err == nil {
		t.Fatal("partially answered tool batch must be rejected")
	}
}

func TestCompactSnipArchivesAndProtectsActive(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	c := NewCompactor(workspace)

	// 60 messages with an assistant tool batch straddling the 50/30 cut point.
	msgs := make([]Message, 0, 60)
	for i := 0; i < 29; i++ {
		role := RoleUser
		if i%2 == 1 {
			role = RoleAssistant
		}
		msgs = append(msgs, Message{Role: role, Content: fmt.Sprintf("MSG-%02d %s", i, strings.Repeat("x", 40))})
	}
	msgs = append(msgs,
		Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "pair-1", Name: "t"},
			{ID: "pair-2", Name: "t"},
		}},
		Message{Role: RoleTool, ToolCallID: "pair-1", Content: "pair result one"},
		Message{Role: RoleTool, ToolCallID: "pair-2", Content: "pair result two"},
	)
	for i := len(msgs); i < 59; i++ {
		msgs = append(msgs, Message{Role: RoleAssistant, Content: fmt.Sprintf("TAIL-%02d", i)})
	}
	msgs = append(msgs, Message{Role: RoleUser, Content: "ACTIVE_REQUEST_KEEP"})
	if len(msgs) != 60 {
		t.Fatalf("fixture length = %d, want 60", len(msgs))
	}
	if err := c.ValidateToolPairing(msgs); err != nil {
		t.Fatalf("fixture invalid: %v", err)
	}

	snipped, err := c.Snip(ctx, msgs, "ACTIVE_REQUEST_KEEP")
	if err != nil {
		t.Fatalf("Snip: %v", err)
	}
	if len(snipped) >= len(msgs) || len(snipped) > c.TargetMessages+2 {
		t.Fatalf("Snip kept %d messages, want near target %d", len(snipped), c.TargetMessages)
	}
	if err := c.ValidateToolPairing(snipped); err != nil {
		t.Fatalf("Snip broke tool pairing: %v", err)
	}
	if _, ok := findToolMessage(snipped, "pair-1"); !ok {
		t.Fatal("Snip dropped pair-1 result")
	}
	if _, ok := findToolMessage(snipped, "pair-2"); !ok {
		t.Fatal("Snip dropped pair-2 result")
	}
	joined := ""
	for _, m := range snipped {
		joined += m.Content + "\n"
	}
	if !strings.Contains(joined, "ACTIVE_REQUEST_KEEP") {
		t.Fatal("Snip dropped active request")
	}
	archives := filesUnder(t, filepath.Join(workspace, ".transcripts"))
	if len(archives) == 0 {
		t.Fatal("Snip did not archive transcript to .transcripts/")
	}
	if !strings.HasSuffix(archives[0], ".jsonl") {
		t.Fatalf("archive file is not .jsonl: %s", archives[0])
	}
	archived := readFileString(t, archives[0])
	if !strings.Contains(archived, "MSG-00") || !strings.Contains(archived, "ACTIVE_REQUEST_KEEP") {
		t.Fatal("archive does not contain full original history")
	}

	// An older active request must not be cut away even if it precedes target window.
	early := make([]Message, 0, 60)
	for i := 0; i < 60; i++ {
		role := RoleUser
		if i%2 == 1 {
			role = RoleAssistant
		}
		content := fmt.Sprintf("EARLY-%02d", i)
		if i == 25 {
			role = RoleUser
			content = "EARLY_ACTIVE_KEEP"
		}
		early = append(early, Message{Role: role, Content: content})
	}
	keptEarly, err := c.Snip(ctx, early, "EARLY_ACTIVE_KEEP")
	if err != nil {
		t.Fatalf("Snip early active: %v", err)
	}
	foundActive := false
	for _, m := range keptEarly {
		if m.Content == "EARLY_ACTIVE_KEEP" {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatal("Snip cut away protected active request")
	}
	if err := c.ValidateToolPairing(keptEarly); err != nil {
		t.Fatalf("Snip early broke pairing: %v", err)
	}
}

func TestCompactMicroKeepsRecentThree(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	c := NewCompactor(workspace)
	c.Summarize = func(ctx context.Context, messages []Message, activeRequest string) (string, error) {
		t.Fatal("micro compaction should not fall through to Summarize")
		return "", nil
	}

	// 6 * 9000 = 54000 > 50000. Replacing the two oldest results brings the
	// estimate below 40000 (80%), so the third oldest must stay intact.
	calls := make([]ToolCall, 0, 6)
	orig := make([]string, 0, 6)
	msgs := []Message{{Role: RoleUser, Content: "read six files"}}
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("micro-%d", i)
		calls = append(calls, ToolCall{ID: id, Name: "read"})
		orig = append(orig, strings.Repeat(string(rune('m'+i)), 9000))
	}
	msgs = append(msgs, Message{Role: RoleAssistant, ToolCalls: calls})
	for i := 0; i < 6; i++ {
		msgs = append(msgs, Message{Role: RoleTool, ToolCallID: fmt.Sprintf("micro-%d", i), Content: orig[i]})
	}

	out, err := c.Compact(ctx, msgs, "read six files")
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if err := c.ValidateToolPairing(out); err != nil {
		t.Fatalf("micro broke pairing: %v", err)
	}
	// Oldest two are replaced and recoverable.
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("micro-%d", i)
		msg, ok := findToolMessage(out, id)
		if !ok {
			t.Fatalf("%s missing after micro", id)
		}
		if msg.Content == orig[i] || len(msg.Content) > 2000 {
			t.Fatalf("%s not compacted: len=%d", id, len(msg.Content))
		}
		path := filepath.Join(workspace, ".task_outputs", "tool-results", id+".txt")
		if !strings.Contains(msg.Content, path) {
			t.Fatalf("%s preview missing recoverable path %q", id, path)
		}
		if got := readFileString(t, path); got != orig[i] {
			t.Fatalf("%s recoverable file mismatch", id)
		}
	}
	// Third oldest (still older than recent three) stops at 80% and stays intact.
	// Recent three always stay intact.
	for i := 2; i < 6; i++ {
		id := fmt.Sprintf("micro-%d", i)
		msg, _ := findToolMessage(out, id)
		if msg.Content != orig[i] {
			t.Fatalf("%s should stay intact under 80%% stop / recent-three rule: len=%d", id, len(msg.Content))
		}
	}
}

func TestCompactSummaryLastResort(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	c := NewCompactor(workspace)
	active := "current request: finish audit"
	msgs := []Message{
		{Role: RoleSystem, Content: "CONSTRAINT_KEEP_NO_NETWORK"},
		{Role: RoleUser, Content: "HISTORY_START"},
		{Role: RoleAssistant, Content: strings.Repeat("H", 25000)},
		{Role: RoleAssistant, Content: strings.Repeat("J", 25000)},
		{Role: RoleAssistant, Content: strings.Repeat("K", 15000)},
		{Role: RoleUser, Content: active},
	}
	summarizeCalls := 0
	var summarizeActive string
	var summarizeLen int
	c.Summarize = func(ctx context.Context, messages []Message, activeRequest string) (string, error) {
		summarizeCalls++
		summarizeActive = activeRequest
		summarizeLen = len(messages)
		return "SUMMARY_TOKEN_DECISIONS", nil
	}
	out, err := c.Compact(ctx, msgs, active)
	if err != nil {
		t.Fatalf("Compact summary: %v", err)
	}
	if summarizeCalls != 1 {
		t.Fatalf("Summarize calls = %d, want 1", summarizeCalls)
	}
	if summarizeActive != active || summarizeLen != len(msgs) {
		t.Fatalf("Summarize args = (active=%q len=%d), want (%q len=%d)", summarizeActive, summarizeLen, active, len(msgs))
	}
	joined := ""
	for _, m := range out {
		joined += m.Content + "\n"
	}
	for _, want := range []string{"[Compacted]", "SUMMARY_TOKEN_DECISIONS", active, "CONSTRAINT_KEEP_NO_NETWORK", ".transcripts"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("summary output missing %q: %q", want, joined)
		}
	}
	if err := c.ValidateToolPairing(out); err != nil {
		t.Fatalf("summary broke pairing: %v", err)
	}
	archives := filesUnder(t, filepath.Join(workspace, ".transcripts"))
	if len(archives) == 0 {
		t.Fatal("summary did not archive full transcript")
	}
	archived := readFileString(t, archives[0])
	if !strings.Contains(archived, "HISTORY_START") {
		t.Fatal("archive missing original history")
	}
}

type scriptStep struct {
	resp CompletionResponse
	err  error
}

type scriptModel struct {
	mu       sync.Mutex
	steps    []scriptStep
	calls    int
	requests [][]Message
}

func (m *scriptModel) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.requests = append(m.requests, cloneMessages(req.Messages))
	if len(m.steps) == 0 {
		return CompletionResponse{}, errors.New("no scripted step")
	}
	idx := m.calls - 1
	if idx >= len(m.steps) {
		idx = len(m.steps) - 1
	}
	return m.steps[idx].resp, m.steps[idx].err
}

func TestReactiveCompactAtMostOnce(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	errCtxLimit := errors.New("context limit exceeded")
	c := NewCompactor(workspace)
	summarizeCalls := 0
	c.Summarize = func(ctx context.Context, messages []Message, activeRequest string) (string, error) {
		summarizeCalls++
		return "REACTIVE_SUMMARY", nil
	}
	model := &scriptModel{steps: []scriptStep{
		{err: errCtxLimit},
		{err: errCtxLimit},
		{resp: CompletionResponse{Content: "should never be reached"}},
	}}
	loop, err := NewLoop(LoopConfig{
		Model:          model,
		Dispatcher:     &countingDispatcher{registry: NewRegistry()},
		Compactor:      c,
		IsContextLimit: func(err error) bool { return errors.Is(err, errCtxLimit) },
		MaxTurns:       5,
	})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	initial := []Message{
		{Role: RoleUser, Content: "active request"},
		{Role: RoleAssistant, Content: strings.Repeat("X", 60000)},
	}
	res, err := loop.Run(ctx, RunInput{Messages: initial})
	if err == nil {
		t.Fatal("expected error after second context-limit failure")
	}
	if res.Done {
		t.Fatal("context-limit failure must not be Done")
	}
	if model.calls != 2 {
		t.Fatalf("model calls = %d, want exactly 2 (initial + one retry)", model.calls)
	}
	if summarizeCalls != 1 {
		t.Fatalf("reactive compact ran %d times, want 1", summarizeCalls)
	}
	if len(model.requests) < 2 {
		t.Fatalf("recorded requests = %d, want >=2", len(model.requests))
	}
	first := model.requests[0]
	second := model.requests[1]
	firstJoined := ""
	for _, m := range first {
		firstJoined += m.Content
	}
	secondJoined := ""
	for _, m := range second {
		secondJoined += m.Content
	}
	if !strings.Contains(firstJoined, strings.Repeat("X", 100)) {
		t.Fatal("first request should carry original uncompacted context")
	}
	if !strings.Contains(secondJoined, "[Compacted]") {
		t.Fatal("retry request should be built from compacted transcript")
	}
}

func TestCompactWritesSameBatchAfterResults(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	errCtxLimit := errors.New("context limit exceeded")
	c := NewCompactor(workspace)
	c.Summarize = func(ctx context.Context, messages []Message, activeRequest string) (string, error) {
		t.Fatal("same-batch spill should not require summary")
		return "", nil
	}
	bigContent := strings.Repeat("B", 35000)
	reg := NewRegistry()
	reg.MaxToolOutputChars = 100000
	if err := reg.Register(ToolDef{Name: "small"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "first-small-result", nil
	}); err != nil {
		t.Fatalf("register small: %v", err)
	}
	if err := reg.Register(ToolDef{Name: "big"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return bigContent, nil
	}); err != nil {
		t.Fatalf("register big: %v", err)
	}
	model := &scriptModel{steps: []scriptStep{
		{resp: CompletionResponse{ToolCalls: []ToolCall{
			{ID: "call-small", Name: "small"},
			{ID: "call-big", Name: "big"},
		}}},
		{err: errCtxLimit},
		{resp: CompletionResponse{Content: "batch complete"}},
	}}
	loop, err := NewLoop(LoopConfig{
		Model:          model,
		Dispatcher:     reg,
		Compactor:      c,
		IsContextLimit: func(err error) bool { return errors.Is(err, errCtxLimit) },
		MaxTurns:       5,
	})
	if err != nil {
		t.Fatalf("NewLoop: %v", err)
	}
	res, err := loop.Run(ctx, RunInput{Goal: "batch goal"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "batch complete" {
		t.Fatalf("result = %+v, want Done Final=batch complete", res)
	}
	if model.calls != 3 {
		t.Fatalf("model calls = %d, want 3", model.calls)
	}
	// Request 2 was sent after the whole batch was appended and before compaction.
	preCompact := model.requests[1]
	smallMsg, ok := findToolMessage(preCompact, "call-small")
	if !ok || smallMsg.Content != "first-small-result" {
		t.Fatalf("first batch result missing before compact: %+v", preCompact)
	}
	bigMsg, ok := findToolMessage(preCompact, "call-big")
	if !ok || bigMsg.Content != bigContent {
		t.Fatal("second batch result missing before compact")
	}
	// Retry request after reactive compact still carries both paired results.
	retryReq := model.requests[2]
	if err := c.ValidateToolPairing(retryReq); err != nil {
		t.Fatalf("retry request broke tool pairing: %v", err)
	}
	smallAfter, ok := findToolMessage(retryReq, "call-small")
	if !ok || smallAfter.Content != "first-small-result" {
		t.Fatal("first batch result lost after compact")
	}
	bigAfter, ok := findToolMessage(retryReq, "call-big")
	if !ok {
		t.Fatal("second batch result lost after compact")
	}
	bigPath := filepath.Join(workspace, ".task_outputs", "tool-results", "call-big.txt")
	if len(bigAfter.Content) >= len(bigContent) || !strings.Contains(bigAfter.Content, bigPath) {
		t.Fatalf("second batch result was not spilled with recoverable path: len=%d", len(bigAfter.Content))
	}
	if got := readFileString(t, bigPath); got != bigContent {
		t.Fatal("spilled second result file mismatch")
	}
}
