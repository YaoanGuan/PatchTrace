package worker

import "context"

// projectIDKey is the context key carrying the graph project id for one
// driver call. It is unexported so only this package's accessors can set or
// read it.
type projectIDKey struct{}

// WithProjectID returns a context that associates the call with projectID.
// The dispatcher uses it so completion closures built outside the driver
// (NativeComplete) can attribute LLM token usage without changing the
// completion function signature.
func WithProjectID(ctx context.Context, projectID string) context.Context {
	if projectID == "" {
		return ctx
	}
	return context.WithValue(ctx, projectIDKey{}, projectID)
}

// ProjectIDFrom returns the project id associated with ctx, or "".
func ProjectIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(projectIDKey{}).(string)
	return value
}
