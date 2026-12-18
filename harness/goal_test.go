package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func finalThenToolModel(toolName string) *scriptedModel {
	var mu sync.Mutex
	turn := 0
	return &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		mu.Lock()
		turn++
		cur := turn
		mu.Unlock()
		if cur == 1 {
			return CompletionResponse{ToolCalls: []ToolCall{{
				ID:   "call-1",
				Name: toolName,
				Args: json.RawMessage(`{}`),
			}}}, nil
		}
		return CompletionResponse{Content: "final answer"}, nil
	}}
}

func TestGoalEvaluatorReceivesTranscriptWithoutTools(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(ToolDef{Name: "echo", Description: "echo"}, func(ctx context.Context, args json.RawMessage) (string, error) {
		return "tool-output", nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	model := finalThenToolModel("echo")
	var gotGoal string
	var gotTranscript []Message
	calls := 0
	evaluator := GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
		calls++
		gotGoal = goal
		gotTranscript = cloneMessages(transcript)
		return GoalVerdict{Done: true, Reason: "evidence present"}, nil
	})
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: reg,
			MaxTurns:   4,
		},
		Evaluator: evaluator,
		Goal:      "verify the exploit",
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "final answer" {
		t.Fatalf("result = %+v", res)
	}
	if calls != 1 {
		t.Fatalf("evaluator calls = %d, want 1", calls)
	}
	if gotGoal != "verify the exploit" {
		t.Fatalf("evaluator goal = %q", gotGoal)
	}
	hasToolResult := false
	hasAssistantCall := false
	hasGoal := false
	for _, msg := range gotTranscript {
		if msg.Role == RoleTool && msg.Content == "tool-output" {
			hasToolResult = true
		}
		if msg.Role == RoleAssistant && len(msg.ToolCalls) == 1 && msg.ToolCalls[0].Name == "echo" {
			hasAssistantCall = true
		}
		if msg.Role == RoleUser && msg.Content == "verify the exploit" {
			hasGoal = true
		}
	}
	if !hasToolResult || !hasAssistantCall || !hasGoal {
		t.Fatalf("evaluator transcript incomplete: %+v", gotTranscript)
	}
}

func TestGoalDeferredWhileBackgroundRunning(t *testing.T) {
	model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{Content: "trying to finish"}, nil
	}}
	evaluatorCalls := 0
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: NewRegistry(),
			MaxTurns:   2,
		},
		Evaluator: GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
			evaluatorCalls++
			return GoalVerdict{Done: true}, nil
		}),
		Goal:              "wait for background",
		BackgroundRunning: func() bool { return true },
		MaxStopBlocks:     1,
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err == nil {
		t.Fatalf("background deferral should not report success: %+v", res)
	}
	if res.Done {
		t.Fatalf("Done=true while background task running: %+v", res)
	}
	if evaluatorCalls != 0 {
		t.Fatalf("evaluator called %d times while background running", evaluatorCalls)
	}
}

func TestGoalStopBlockCap(t *testing.T) {
	model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{Content: "stopping"}, nil
	}}
	evaluatorCalls := 0
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: NewRegistry(),
			MaxTurns:   10,
		},
		Evaluator: GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
			evaluatorCalls++
			return GoalVerdict{Done: false, Reason: "still missing evidence"}, nil
		}),
		Goal:          "never finish",
		MaxStopBlocks: 2,
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err == nil {
		t.Fatalf("stop block cap did not return error: %+v", res)
	}
	if res.Done {
		t.Fatalf("Done=true after stop block cap: %+v", res)
	}
	if evaluatorCalls > 3 {
		t.Fatalf("evaluator called %d times for MaxStopBlocks=2", evaluatorCalls)
	}
	if rescalls := model.callCount(); rescalls > 3 {
		t.Fatalf("model called %d times for MaxStopBlocks=2", rescalls)
	}
}

func TestGoalMaxTurnsError(t *testing.T) {
	model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{ToolCalls: []ToolCall{{
			ID:   "loop-call",
			Name: "unknown_tool",
			Args: json.RawMessage(`{}`),
		}}}, nil
	}}
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: NewRegistry(),
			MaxTurns:   2,
		},
		Evaluator: GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
			return GoalVerdict{Done: true}, nil
		}),
		Goal: "tool loop",
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err == nil {
		t.Fatalf("max turns did not return error: %+v", res)
	}
	if res.Done {
		t.Fatalf("max turns returned Done=true: %+v", res)
	}
	if res.Turns != 2 {
		t.Fatalf("turns = %d, want 2", res.Turns)
	}
}

func TestGoalEvaluatorErrorNotSuccess(t *testing.T) {
	model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{Content: "done-ish"}, nil
	}}
	boom := errors.New("evaluator unavailable")
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: NewRegistry(),
		},
		Evaluator: GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
			return GoalVerdict{}, boom
		}),
		Goal: "evaluator failure",
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("error = %v, want evaluator error", err)
	}
	if res.Done {
		t.Fatalf("evaluator error returned Done=true: %+v", res)
	}
}

func TestGoalLoopSuccessOnlyWhenDone(t *testing.T) {
	model := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		if call == 1 {
			return CompletionResponse{Content: "first attempt"}, nil
		}
		return CompletionResponse{Content: "final attempt"}, nil
	}}
	var mu sync.Mutex
	var verdicts []string
	transcripts := 0
	evaluator := GoalEvaluatorFunc(func(ctx context.Context, goal string, transcript []Message) (GoalVerdict, error) {
		mu.Lock()
		defer mu.Unlock()
		// Transcripts must grow across evaluations as the loop continues.
		if len(transcript) <= transcripts {
			t.Errorf("transcript did not grow: len=%d previous=%d", len(transcript), transcripts)
		}
		transcripts = len(transcript)
		if len(verdicts) == 0 {
			verdicts = append(verdicts, "not done")
			return GoalVerdict{Done: false, Reason: "need more evidence"}, nil
		}
		verdicts = append(verdicts, "done")
		return GoalVerdict{Done: true, Reason: "verified"}, nil
	})
	runner, err := NewGoalRunner(GoalRunnerConfig{
		Loop: LoopConfig{
			Model:      model,
			Dispatcher: NewRegistry(),
			MaxTurns:   4,
		},
		Evaluator: evaluator,
		Goal:      "produce verified result",
	})
	if err != nil {
		t.Fatalf("NewGoalRunner: %v", err)
	}
	res, err := runner.Run(context.Background(), RunInput{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Done || res.Final != "final attempt" {
		t.Fatalf("result = %+v, want Done=true final attempt", res)
	}
	if len(verdicts) != 2 || verdicts[1] != "done" {
		t.Fatalf("verdicts = %v, want two evaluations ending done", verdicts)
	}
	if model.callCount() != 2 {
		t.Fatalf("model calls = %d, want 2", model.callCount())
	}
	if !strings.Contains(res.Transcript[len(res.Transcript)-2].Content, "need more evidence") && !strings.Contains(res.Transcript[len(res.Transcript)-1].Content, "need more evidence") {
		// The continuation prompt should carry the evaluator reason into the transcript.
		found := false
		for _, msg := range res.Transcript {
			if strings.Contains(msg.Content, "need more evidence") {
				found = true
			}
		}
		if !found {
			t.Fatalf("continuation prompt did not include evaluator reason: %+v", res.Transcript)
		}
	}
}
