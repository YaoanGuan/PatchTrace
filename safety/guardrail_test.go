package safety

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// guardFunc adapts a function to the Guardrail interface.
type guardFunc func(ctx context.Context, command string) (CommandClass, float64, error)

func (f guardFunc) Classify(ctx context.Context, command string) (CommandClass, float64, error) {
	return f(ctx, command)
}

// recordingAuditor captures every Entry and optionally fails the write.
type recordingAuditor struct {
	mu      sync.Mutex
	entries []Entry
	err     error
}

func (a *recordingAuditor) Record(ctx context.Context, e Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return a.err
}

func (a *recordingAuditor) snapshot() []Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Entry(nil), a.entries...)
}

// TestGuardrailFailsClosed asserts that a missing guardrail, a guardrail error
// and a guardrail that cannot answer all resolve to Approval with an error that
// matches ErrNeedsApproval through both Check and Guard.
func TestGuardrailFailsClosed(t *testing.T) {
	ctx := context.Background()
	cause := errors.New("classifier down")

	cases := []struct {
		name    string
		checker *Checker
	}{
		{name: "nil guardrail", checker: &Checker{}},
		{name: "guardrail error", checker: &Checker{Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
			return ClassSafe, 0.99, cause
		})}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class, err := tc.checker.Check(ctx, "ls -la", false)
			if class != ClassApproval {
				t.Fatalf("Check class = %v, want approval", class)
			}
			if !errors.Is(err, ErrNeedsApproval) {
				t.Fatalf("Check error = %v, want ErrNeedsApproval", err)
			}
			if err := tc.checker.Guard(ctx, "proj", "ls -la"); !errors.Is(err, ErrNeedsApproval) {
				t.Fatalf("Guard error = %v, want ErrNeedsApproval", err)
			}
		})
	}

	// A guardrail failure must not discard the underlying cause.
	checker := &Checker{Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
		return ClassSafe, 0.99, cause
	})}
	if _, err := checker.Check(ctx, "ls", false); !errors.Is(err, cause) {
		t.Fatalf("guardrail error does not wrap the cause: %v", err)
	}
}

// TestUnknownDefaultsApproval asserts that out-of-range class values and
// confidence values fail closed to Approval.
func TestUnknownDefaultsApproval(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		class CommandClass
		conf  float64
	}{
		{name: "unknown class", class: CommandClass(42), conf: 0.99},
		{name: "confidence above one", class: ClassSafe, conf: 1.5},
		{name: "confidence below zero", class: ClassSafe, conf: -0.1},
		{name: "confidence nan", class: ClassSafe, conf: math.NaN()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			auditor := &recordingAuditor{}
			checker := &Checker{
				Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
					return tc.class, tc.conf, nil
				}),
				Auditor: auditor,
			}
			class, err := checker.Check(ctx, "ls", false)
			if class != ClassApproval {
				t.Fatalf("class = %v, want approval", class)
			}
			if !errors.Is(err, ErrNeedsApproval) {
				t.Fatalf("error = %v, want ErrNeedsApproval", err)
			}
			entries := auditor.snapshot()
			if len(entries) != 1 || entries[0].Outcome != "guardrail_error" {
				t.Fatalf("audit = %+v, want one guardrail_error entry", entries)
			}
		})
	}
}

// TestOverrideIsAudited covers the approval override, the forbidden invariant,
// and audit error propagation on an allowed command.
func TestOverrideIsAudited(t *testing.T) {
	ctx := context.Background()

	t.Run("approval override", func(t *testing.T) {
		auditor := &recordingAuditor{}
		checker := &Checker{
			Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
				return ClassApproval, 0.7, nil
			}),
			Auditor: auditor,
		}
		class, err := checker.Check(ctx, "make install", true)
		if class != ClassSafe || err != nil {
			t.Fatalf("Check = (%v, %v), want (safe, nil)", class, err)
		}
		entries := auditor.snapshot()
		if len(entries) != 1 {
			t.Fatalf("audit entries = %d, want 1", len(entries))
		}
		if entries[0].Outcome != "override" || !entries[0].Override {
			t.Fatalf("audit entry = %+v, want override=true outcome=override", entries[0])
		}
	})

	t.Run("forbidden ignores override", func(t *testing.T) {
		auditor := &recordingAuditor{}
		checker := &Checker{
			Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
				return ClassForbidden, 0.99, nil
			}),
			Auditor: auditor,
		}
		class, err := checker.Check(ctx, "rm -rf /", true)
		if class != ClassForbidden || !errors.Is(err, ErrForbidden) {
			t.Fatalf("Check = (%v, %v), want (forbidden, ErrForbidden)", class, err)
		}
		entries := auditor.snapshot()
		if len(entries) != 1 || entries[0].Outcome != "forbidden" || entries[0].Override {
			t.Fatalf("audit = %+v, want one forbidden entry with Override=false", entries)
		}
	})

	t.Run("audit error surfaces on allowed command", func(t *testing.T) {
		auditErr := errors.New("audit sink unavailable")
		checker := &Checker{
			Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
				return ClassSafe, 0.95, nil
			}),
			Auditor: &recordingAuditor{err: auditErr},
		}
		class, err := checker.Check(ctx, "ls", false)
		if class != ClassSafe {
			t.Fatalf("class = %v, want safe", class)
		}
		if !errors.Is(err, auditErr) {
			t.Fatalf("error = %v, want the audit error", err)
		}
	})

	t.Run("audit error does not replace classification error", func(t *testing.T) {
		auditErr := errors.New("audit sink unavailable")
		checker := &Checker{
			Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
				return ClassForbidden, 0.99, nil
			}),
			Auditor: &recordingAuditor{err: auditErr},
		}
		_, err := checker.Check(ctx, "rm -rf /", false)
		if !errors.Is(err, ErrForbidden) || errors.Is(err, auditErr) {
			t.Fatalf("error = %v, want ErrForbidden without the audit error", err)
		}
	})
}

// TestGuardrailThresholds pins the confidence boundaries: safe requires >=0.9,
// [0.8,0.9) downgrades to approval, and <0.8 is low confidence approval.
func TestGuardrailThresholds(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		conf  float64
		want  CommandClass
		allow bool
	}{
		{conf: 0.79, want: ClassApproval},
		{conf: 0.8, want: ClassApproval},
		{conf: 0.89, want: ClassApproval},
		{conf: 0.9, want: ClassSafe, allow: true},
		{conf: 1.0, want: ClassSafe, allow: true},
	}
	for _, tc := range cases {
		checker := &Checker{Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
			return ClassSafe, tc.conf, nil
		})}
		class, err := checker.Check(ctx, "ls", false)
		if class != tc.want {
			t.Fatalf("confidence %.2f: class = %v, want %v", tc.conf, class, tc.want)
		}
		if tc.allow && err != nil {
			t.Fatalf("confidence %.2f: error = %v, want nil", tc.conf, err)
		}
		if !tc.allow && !errors.Is(err, ErrNeedsApproval) {
			t.Fatalf("confidence %.2f: error = %v, want ErrNeedsApproval", tc.conf, err)
		}
	}
}

// TestGuardrailSafeAtPointNine pins the inclusive 0.9 boundary and the audit
// outcome of an allowed command.
func TestGuardrailSafeAtPointNine(t *testing.T) {
	auditor := &recordingAuditor{}
	checker := &Checker{
		Guardrail: guardFunc(func(context.Context, string) (CommandClass, float64, error) {
			return ClassSafe, 0.9, nil
		}),
		Auditor: auditor,
	}
	class, err := checker.Check(context.Background(), "ls", false)
	if class != ClassSafe || err != nil {
		t.Fatalf("Check = (%v, %v), want (safe, nil)", class, err)
	}
	if err := checker.Guard(context.Background(), "proj", "ls"); err != nil {
		t.Fatalf("Guard = %v, want nil", err)
	}
	entries := auditor.snapshot()
	if len(entries) != 2 {
		t.Fatalf("audit entries = %d, want 2", len(entries))
	}
	for _, e := range entries {
		if e.Outcome != "safe" || e.Class != "safe" || e.Confidence != 0.9 {
			t.Fatalf("audit entry = %+v, want safe class/outcome at 0.9", e)
		}
	}
}

// TestGuardrailRemoteTimeoutFallsClosed asserts that a remote guardrail which
// exceeds its timeout never reports Safe.
func TestGuardrailRemoteTimeoutFallsClosed(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"class": "safe", "confidence": 0.99})
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	g := &RemoteGuardrail{URL: srv.URL, Timeout: 20 * time.Millisecond}
	class, conf, err := g.Classify(context.Background(), "ls")
	if class != ClassApproval || conf != 0 {
		t.Fatalf("Classify = (%v, %.2f), want (approval, 0)", class, conf)
	}
	if err == nil {
		t.Fatal("Classify timeout returned no error")
	}

	defaults := NewRemoteGuardrail("http://example.test")
	if defaults.Timeout != 5*time.Second || defaults.Client != nil {
		t.Fatalf("NewRemoteGuardrail defaults = %+v", defaults)
	}
}

// TestGuardrailRemoteParses verifies the remote wire contract and that every
// malformed or failed response falls closed.
func TestGuardrailRemoteParses(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		want     CommandClass
		wantConf float64
		wantErr  bool
	}{
		{name: "safe", status: http.StatusOK, body: `{"class":"safe","confidence":0.95}`, want: ClassSafe, wantConf: 0.95},
		{name: "approval", status: http.StatusOK, body: `{"class":"approval","confidence":0.6}`, want: ClassApproval, wantConf: 0.6},
		{name: "forbidden", status: http.StatusOK, body: `{"class":"forbidden","confidence":0.99}`, want: ClassForbidden, wantConf: 0.99},
		{name: "unknown class", status: http.StatusOK, body: `{"class":"maybe","confidence":0.99}`, want: ClassApproval, wantErr: true},
		{name: "non 2xx", status: http.StatusInternalServerError, body: `{"class":"safe","confidence":0.99}`, want: ClassApproval, wantErr: true},
		{name: "malformed", status: http.StatusOK, body: `{`, want: ClassApproval, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody map[string]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				_ = json.NewDecoder(r.Body).Decode(&gotBody)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			g := NewRemoteGuardrail(srv.URL)
			class, conf, err := g.Classify(context.Background(), "echo hi")
			if class != tc.want {
				t.Fatalf("class = %v, want %v", class, tc.want)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if conf != tc.wantConf {
				t.Fatalf("confidence = %v, want %v", conf, tc.wantConf)
			}
			if gotBody["command"] != "echo hi" {
				t.Fatalf("request body = %v, want the command", gotBody)
			}
		})
	}
}
