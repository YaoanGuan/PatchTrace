package harness

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type scriptedModel struct {
	mu    sync.Mutex
	calls int
	reqs  []CompletionRequest
	fn    func(call int, req CompletionRequest) (CompletionResponse, error)
}

func (m *scriptedModel) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	m.reqs = append(m.reqs, CompletionRequest{
		Messages: cloneMessages(req.Messages),
		Tools:    cloneToolDefs(req.Tools),
	})
	fn := m.fn
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return CompletionResponse{}, err
	}
	if fn == nil {
		return CompletionResponse{Content: "ok"}, nil
	}
	return fn(call, req)
}

func (m *scriptedModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *scriptedModel) requests() []CompletionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]CompletionRequest, len(m.reqs))
	copy(out, m.reqs)
	return out
}

func TestRetry429ThenSuccess(t *testing.T) {
	inner := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		if call <= 2 {
			return CompletionResponse{}, HTTPError{StatusCode: 429, Message: "rate limited"}
		}
		return CompletionResponse{Content: "recovered"}, nil
	}}
	var sleeps []time.Duration
	model := &RetryModel{
		Inner: inner,
		Policy: RetryPolicy{
			MaxRetries: 2,
			BaseDelay:  time.Millisecond,
			Sleep: func(d time.Duration) {
				sleeps = append(sleeps, d)
			},
		},
	}
	resp, err := model.Complete(context.Background(), CompletionRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "recovered" {
		t.Fatalf("content = %q", resp.Content)
	}
	if inner.callCount() != 3 {
		t.Fatalf("inner calls = %d, want 3", inner.callCount())
	}
	if len(sleeps) != 2 {
		t.Fatalf("sleeps = %v, want 2 calls", sleeps)
	}
}

func TestRetry529ExhaustedReturnsError(t *testing.T) {
	inner := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{}, HTTPError{StatusCode: 529, Message: "overloaded"}
	}}
	sleepCount := 0
	model := &RetryModel{
		Inner: inner,
		Policy: RetryPolicy{
			MaxRetries: 2,
			BaseDelay:  time.Millisecond,
			Sleep: func(d time.Duration) {
				sleepCount++
			},
		},
	}
	resp, err := model.Complete(context.Background(), CompletionRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err == nil {
		t.Fatalf("expected error, got response %+v", resp)
	}
	if inner.callCount() != 3 {
		t.Fatalf("inner calls = %d, want 3 (initial + 2 retries)", inner.callCount())
	}
	if sleepCount != 2 {
		t.Fatalf("sleep count = %d, want 2", sleepCount)
	}
	if resp.Content != "" {
		t.Fatalf("failed retry returned content %q", resp.Content)
	}
}

func TestFallbackModelOnlyOnRetryableError(t *testing.T) {
	primary := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{}, HTTPError{StatusCode: 529, Message: "overloaded"}
	}}
	fallback := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{Content: "fallback answer"}, nil
	}}
	model := &FallbackModel{Primary: primary, Fallback: fallback}
	resp, err := model.Complete(context.Background(), CompletionRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "fallback answer" {
		t.Fatalf("content = %q", resp.Content)
	}
	if primary.callCount() != 1 {
		t.Fatalf("primary calls = %d, want 1", primary.callCount())
	}
	if fallback.callCount() != 1 {
		t.Fatalf("fallback calls = %d, want 1", fallback.callCount())
	}
}

func TestFallbackNotUsedOnNonRetryable(t *testing.T) {
	cases := []error{
		HTTPError{StatusCode: 400, Message: "bad request"},
		errors.New("plain failure"),
	}
	for i, cause := range cases {
		t.Run(fmt.Sprintf("case-%d", i), func(t *testing.T) {
			primary := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
				return CompletionResponse{}, cause
			}}
			fallback := &scriptedModel{fn: func(call int, req CompletionRequest) (CompletionResponse, error) {
				return CompletionResponse{Content: "should not run"}, nil
			}}
			model := &FallbackModel{Primary: primary, Fallback: fallback}
			resp, err := model.Complete(context.Background(), CompletionRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
			if err == nil {
				t.Fatalf("expected error, got %+v", resp)
			}
			if fallback.callCount() != 0 {
				t.Fatalf("fallback called %d times on non-retryable error", fallback.callCount())
			}
		})
	}
}

func TestIsRetryableErrorOnly429And529(t *testing.T) {
	if !IsRetryableError(HTTPError{StatusCode: 429}) || !IsRetryableError(HTTPError{StatusCode: 529}) {
		t.Fatal("429 and 529 must be retryable")
	}
	for _, status := range []int{400, 401, 404, 500, 503} {
		if IsRetryableError(HTTPError{StatusCode: status}) {
			t.Fatalf("status %d must not be retryable", status)
		}
	}
	if IsRetryableError(errors.New("plain")) {
		t.Fatal("plain errors must not be retryable")
	}
}
