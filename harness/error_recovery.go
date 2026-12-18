package harness

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// HTTPError is a transport/API error carrying an HTTP status code.
type HTTPError struct {
	StatusCode int
	Message    string
}

// Error implements error.
func (e HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("http %d", e.StatusCode)
	}
	return fmt.Sprintf("http %d: %s", e.StatusCode, e.Message)
}

// IsRetryableError reports whether err is an HTTP 429 or 529 error. All other
// errors are non-retryable by default.
func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	var value HTTPError
	if errors.As(err, &value) {
		return value.StatusCode == 429 || value.StatusCode == 529
	}
	var ptr *HTTPError
	if errors.As(err, &ptr) && ptr != nil {
		return ptr.StatusCode == 429 || ptr.StatusCode == 529
	}
	return false
}

// RetryPolicy controls bounded retries for RetryModel.
type RetryPolicy struct {
	MaxRetries int
	BaseDelay  time.Duration
	Sleep      func(time.Duration)
	Retryable  func(error) bool
}

// RetryModel retries only retryable errors (429/529 by default), up to
// MaxRetries retries after the initial attempt.
type RetryModel struct {
	Inner  Model
	Policy RetryPolicy
}

// Complete calls Inner and retries retryable failures with exponential backoff.
func (m *RetryModel) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if m == nil || m.Inner == nil {
		return CompletionResponse{}, fmt.Errorf("harness: retry model has no inner model")
	}
	retryable := m.Policy.Retryable
	if retryable == nil {
		retryable = IsRetryableError
	}
	maxRetries := m.Policy.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	var lastResp CompletionResponse
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return lastResp, err
		}
		resp, err := m.Inner.Complete(ctx, req)
		if err == nil {
			return resp, nil
		}
		lastResp = resp
		if !retryable(err) || attempt >= maxRetries {
			return resp, err
		}
		delay := m.Policy.BaseDelay
		for i := 0; i < attempt; i++ {
			delay *= 2
		}
		if m.Policy.Sleep != nil {
			m.Policy.Sleep(delay)
		} else if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastResp, ctx.Err()
			case <-timer.C:
			}
		}
		if err := ctx.Err(); err != nil {
			return lastResp, err
		}
	}
}

// FallbackModel calls Fallback at most once after a retryable Primary error.
// Non-retryable errors and successful calls never touch Fallback.
type FallbackModel struct {
	Primary   Model
	Fallback  Model
	Retryable func(error) bool
}

// Complete calls Primary, optionally falling back once on a retryable error.
func (m *FallbackModel) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if m == nil || m.Primary == nil {
		return CompletionResponse{}, fmt.Errorf("harness: fallback model has no primary model")
	}
	resp, err := m.Primary.Complete(ctx, req)
	if err == nil {
		return resp, nil
	}
	retryable := m.Retryable
	if retryable == nil {
		retryable = IsRetryableError
	}
	if !retryable(err) || m.Fallback == nil {
		return resp, err
	}
	return m.Fallback.Complete(ctx, req)
}
