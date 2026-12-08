package dispatch

import (
	"context"
	"strings"

	"AIxVuln/dispatch/worker"
	"AIxVuln/llm"
	"AIxVuln/misc"
)

// meteredDriver wraps a worker driver so every call carries the graph project
// id in its context and records the project's LLM token delta. The context
// value is what lets completion closures built outside the driver (such as
// NativeComplete) attribute usage without a signature change.
//
// A nil store keeps the context threading but drops persistence: the llm
// package still accumulates the project total in memory.
type meteredDriver struct {
	inner     worker.Driver
	store     *UsageStore
	projectID string
}

func newMeteredDriver(inner worker.Driver, store *UsageStore, projectID string) worker.Driver {
	if inner == nil {
		return nil
	}
	return &meteredDriver{inner: inner, store: store, projectID: projectID}
}

func (d *meteredDriver) Name() string { return d.inner.Name() }

func (d *meteredDriver) Supports(tt worker.TaskType) bool { return d.inner.Supports(tt) }

func (d *meteredDriver) SupportsConclude() bool { return d.inner.SupportsConclude() }

func (d *meteredDriver) HealthCheck(ctx context.Context) error {
	return d.inner.HealthCheck(ctx)
}

func (d *meteredDriver) Execute(ctx context.Context, t worker.Task) (worker.Result, error) {
	return d.meter(ctx, t, d.inner.Execute)
}

func (d *meteredDriver) Conclude(ctx context.Context, t worker.Task) (worker.Result, error) {
	return d.meter(ctx, t, d.inner.Conclude)
}

func (d *meteredDriver) meter(ctx context.Context, t worker.Task, call func(context.Context, worker.Task) (worker.Result, error)) (worker.Result, error) {
	projectID := strings.TrimSpace(d.projectID)
	if projectID == "" {
		projectID = strings.TrimSpace(t.ProjectID)
	}
	if projectID == "" {
		return call(ctx, t)
	}

	tracker := llm.GetProjectTokenUsage(projectID)
	before := tracker.Snapshot().TotalTokens
	callCtx := worker.WithProjectID(ctx, projectID)

	result, err := call(callCtx, t)

	after := tracker.Snapshot().TotalTokens
	delta := after - before
	if delta < 0 {
		delta = 0
	}
	if delta > 0 && d.store != nil {
		if recErr := d.store.Record(TaskUsage{
			ProjectID:   projectID,
			TaskType:    strings.TrimSpace(t.Type),
			IntentID:    t.IntentID,
			DeltaTokens: delta,
			TotalTokens: after,
		}); recErr != nil {
			misc.Warn("dispatch", "token usage record failed: "+recErr.Error(), nil)
		}
	}
	return result, err
}
