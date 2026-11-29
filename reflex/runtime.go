package reflex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	"AIxVuln/decision"
	"AIxVuln/evidence"
)

// ExecFunc is the sandbox execution boundary. It is an alias of
// evidence.ExecFunc so a single implementation satisfies both
// evidence.Capture and Runtime.Exec.
type ExecFunc = evidence.ExecFunc

// ToolCall is the harness-neutral description of a tool invocation handed to
// the binding judge. It is intentionally local to reflex so the package does
// not depend on dispatch or any concrete tool runner.
type ToolCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// BindingJudge decides whether a tool call may proceed. Any verdict other than
// decision.VerdictAllow defers the reflex back to the Reason stage without
// executing the tool.
type BindingJudge func(ctx context.Context, call ToolCall) (decision.Verdict, error)

// VerdictInput is the optional verdict a reflex may report to the runner. It is
// kept minimal here; the runner still gates it through evidence checks.
type VerdictInput struct {
	Bool   *bool
	Choice string
	Score  *float64
}

// Input is everything a single reflex invocation needs. ProjectID, SandboxID
// and Workdir are required; Timeout falls back to Runtime.DefaultTimeout and
// then to 5s. Step/Occurrence/Read are passed through to the entry point.
type Input struct {
	ProjectID  string
	SandboxID  string
	Workdir    string
	Timeout    time.Duration
	Args       map[string]any
	Read       bool
	Step       int
	Occurrence map[string]any
}

// Outcome is the result of a reflex run. Evidence holds the last successful
// execute() record (if any); Fact is set by finish(); Stop asks the runner to
// end the current chain; Defer returns control to the Reason stage.
type Outcome struct {
	Evidence   evidence.Record
	Fact       string
	Stop       bool
	Defer      bool
	Verdict    *VerdictInput
	TokensUsed int64
}

// Runtime executes reflex programs. The zero value is usable: Exec is the only
// required field for scripts that call execute().
type Runtime struct {
	Exec           ExecFunc
	Bind           BindingJudge
	MaxOutput      int
	DefaultTimeout time.Duration
	// Guard is the fail-closed command check run before evidence.Capture. A
	// non-nil error aborts the execute() call as a JS TypeError, so no sandbox
	// command runs. A nil value keeps the runtime unchanged.
	Guard func(ctx context.Context, projectID, command string) error
}

// defaultMaxOutput is the per-stream and per-buffer output budget (256 KiB).
const defaultMaxOutput = 256 * 1024

// defaultTimeout is the fallback execution deadline when neither Input nor
// Runtime specify one.
const defaultTimeout = 5 * time.Second

// interruptSentinel is the value used for interrupts the runtime initiates on
// purpose (finish, stop, defer, bind error). It never escapes to callers.
type interruptSentinel struct{}

// runState records why an execution was interrupted. It is shared between the
// main goroutine and the timeout/context watchers.
type runState struct {
	mu          sync.Mutex
	done        bool
	intentional bool
	cause       error
}

func (s *runState) tryInterrupt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.done
}

func (s *runState) markIntentional(cause error) {
	s.mu.Lock()
	s.intentional = true
	s.cause = cause
	s.mu.Unlock()
}

func (s *runState) finish() {
	s.mu.Lock()
	s.done = true
	s.mu.Unlock()
}

func (s *runState) result() (intentional bool, cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intentional, s.cause
}

// Run executes src against in. Every call gets a fresh VM: no JavaScript state
// leaks between invocations.
func (r *Runtime) Run(ctx context.Context, src string, in Input) (Outcome, error) {
	if strings.TrimSpace(in.ProjectID) == "" ||
		strings.TrimSpace(in.SandboxID) == "" ||
		strings.TrimSpace(in.Workdir) == "" {
		return Outcome{}, fmt.Errorf("%w: project id, sandbox id and workdir are required", ErrInvalid)
	}
	return r.run(ctx, src, in)
}

// run is the shared execution path. It skips the project/sandbox/workdir
// preconditions so replay can evaluate a recorded claim: replay supplies its own
// fixed sandbox identity and the claim's ProjectID may be blank. The caller's
// Exec remains the real sandbox binding. Public callers must go through Run.
func (r *Runtime) run(ctx context.Context, src string, in Input) (Outcome, error) {
	var out Outcome
	if ctx == nil {
		ctx = context.Background()
	}

	// Static screen before touching the VM.
	if err := StaticCheck(src); err != nil {
		return out, err
	}
	prog, err := goja.Compile("reflex.js", src, false)
	if err != nil {
		return out, fmt.Errorf("%w: compile: %v", ErrInvalid, err)
	}

	timeout := in.Timeout
	if timeout <= 0 {
		timeout = r.DefaultTimeout
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	maxOutput := r.MaxOutput
	if maxOutput <= 0 {
		maxOutput = defaultMaxOutput
	}

	vm := goja.New()
	st := &runState{}

	// installPrimitives binds exactly the whitelisted callbacks. Built-ins such
	// as Object/Array/JSON/Math come with goja; nothing else is injected.
	installPrimitives(ctx, vm, r, st, &out, in, timeout, maxOutput)

	done := make(chan struct{})
	timer := time.AfterFunc(timeout, func() {
		if st.tryInterrupt() {
			vm.Interrupt(fmt.Errorf("reflex: execution timed out: %w", context.DeadlineExceeded))
		}
	})
	go func() {
		select {
		case <-ctx.Done():
			if st.tryInterrupt() {
				vm.Interrupt(ctx.Err())
			}
		case <-done:
		}
	}()

	// Always release the timer, watcher goroutine and interrupt flag, even if
	// the VM or a host callback panics.
	defer func() {
		st.finish()
		timer.Stop()
		close(done)
		vm.ClearInterrupt()
	}()

	runErr := runProgram(vm, prog, in)

	if runErr == nil {
		return out, nil
	}
	if ir, ok := runErr.(*goja.InterruptedError); ok {
		intentional, cause := st.result()
		if intentional {
			return out, cause
		}
		if v, ok := ir.Value().(error); ok {
			return out, v
		}
		return out, fmt.Errorf("reflex: interrupted: %v", ir.Value())
	}
	return out, fmt.Errorf("reflex: script error: %w", runErr)
}

// runProgram executes the compiled program and then calls the required
// top-level run(a, read, step, occurrence) entry point. The entry point's
// return value is ignored; only finish/stop/defer have meaning.
func runProgram(vm *goja.Runtime, prog *goja.Program, in Input) error {
	if _, err := vm.RunProgram(prog); err != nil {
		return err
	}
	runFn, ok := goja.AssertFunction(vm.Get("run"))
	if !ok {
		return fmt.Errorf("%w: run is not a function", ErrInvalid)
	}

	argA := goja.Undefined()
	if in.Args != nil {
		clean, err := sanitizeInputValue(in.Args)
		if err != nil {
			return err
		}
		argA = vm.ToValue(clean)
	}
	occurrence := goja.Undefined()
	if in.Occurrence != nil {
		clean, err := sanitizeInputValue(in.Occurrence)
		if err != nil {
			return err
		}
		occurrence = vm.ToValue(clean)
	}
	_, err := runFn(goja.Undefined(), argA, vm.ToValue(in.Read), vm.ToValue(in.Step), occurrence)
	return err
}

// sanitizeInputValue deep-copies a host value into JSON-compatible data before
// it is exposed to the VM. goja's ToValue wraps Go maps and structs as live
// host objects: assignments write through to the caller's map, and exported
// fields and methods become reachable from the script. Marshalling and
// re-unmarshalling yields plain JS values with no host identity, closing that
// boundary. A value that cannot be represented as JSON is ErrInvalid.
func sanitizeInputValue(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: script input is not JSON-serialisable: %v", ErrInvalid, err)
	}
	var clean any
	if err := json.Unmarshal(data, &clean); err != nil {
		return nil, fmt.Errorf("%w: script input is not JSON-serialisable: %v", ErrInvalid, err)
	}
	return clean, nil
}

// installPrimitives binds execute/readFile/log/stop/finish onto the VM. These
// are the only host-facing capabilities a reflex receives.
func installPrimitives(ctx context.Context, vm *goja.Runtime, r *Runtime, st *runState, out *Outcome, in Input, timeout time.Duration, maxOutput int) {
	vm.Set("execute", func(call goja.FunctionCall) goja.Value {
		return executeTool(ctx, vm, r, st, out, in, timeout, maxOutput, call)
	})
	vm.Set("readFile", func(call goja.FunctionCall) goja.Value {
		return readFileValue(vm, in.Workdir, maxOutput, call)
	})

	// log is a debugging aid, not an evidence channel. Its buffer is still
	// bounded by the output budget so a script cannot exhaust process memory.
	var logBuf strings.Builder
	logTruncated := false
	vm.Set("log", func(call goja.FunctionCall) goja.Value {
		if logTruncated {
			return goja.Undefined()
		}
		parts := make([]string, len(call.Arguments))
		for i, arg := range call.Arguments {
			parts[i] = arg.String()
		}
		line := strings.Join(parts, " ")
		remaining := maxOutput - logBuf.Len()
		if remaining <= 0 {
			logBuf.WriteString("\n...[truncated]...\n")
			logTruncated = true
			return goja.Undefined()
		}
		if len(line) > remaining {
			logBuf.WriteString(line[:remaining])
			logBuf.WriteString("\n...[truncated]...\n")
			logTruncated = true
			return goja.Undefined()
		}
		logBuf.WriteString(line)
		logBuf.WriteString("\n")
		return goja.Undefined()
	})
	vm.Set("stop", func(call goja.FunctionCall) goja.Value {
		out.Stop = true
		st.markIntentional(nil)
		vm.Interrupt(interruptSentinel{})
		return goja.Undefined()
	})
	vm.Set("finish", func(call goja.FunctionCall) goja.Value {
		// Reuse the stream budget so a reflex cannot return a multi-megabyte
		// fact into graph/prompt state.
		arg := call.Argument(0)

		// Additive structured form: finish({fact: "...", stop: true, verdict:
		// {...}}) reports a fact, optionally asks the runner to end the current
		// chain, and optionally reports a verdict. stop() alone cannot carry a
		// fact, the plain finish(fact) form cannot set Stop or a verdict, and a
		// reflex that must both refute and explain itself needs this. An object
		// opts in when it carries a fact plus a stop or verdict key; any other
		// value keeps the original string-coercion behaviour.
		if obj, ok := arg.(*goja.Object); ok {
			factVal := obj.Get("fact")
			stopVal := obj.Get("stop")
			verdictVal := obj.Get("verdict")
			hasFact := factVal != nil && !goja.IsUndefined(factVal) && !goja.IsNull(factVal)
			hasVerdict := verdictVal != nil && !goja.IsUndefined(verdictVal) && !goja.IsNull(verdictVal)
			if hasFact && (stopVal != nil || hasVerdict) {
				out.Fact, _ = capText(fmt.Sprint(factVal), maxOutput)
				if hasVerdict {
					out.Verdict = verdictFromValue(vm, verdictVal)
				}
				if stopVal != nil && !goja.IsUndefined(stopVal) && !goja.IsNull(stopVal) {
					out.Stop = stopVal.ToBoolean()
				}
				st.markIntentional(nil)
				vm.Interrupt(interruptSentinel{})
				return goja.Undefined()
			}
		}

		out.Fact, _ = capText(fmt.Sprint(arg), maxOutput)
		st.markIntentional(nil)
		vm.Interrupt(interruptSentinel{})
		return goja.Undefined()
	})
}

// verdictFromValue parses the structured finish verdict object. At least one of
// bool, choice or score must be present; a wrong type or an empty object throws
// a JS TypeError so the script fails loudly instead of silently reporting no
// verdict.
func verdictFromValue(vm *goja.Runtime, v goja.Value) *VerdictInput {
	obj, ok := v.(*goja.Object)
	if !ok {
		panic(vm.NewTypeError("%s", "reflex: verdict must be an object"))
	}
	vi := &VerdictInput{}
	found := false
	if bv := obj.Get("bool"); isDefinedValue(bv) {
		b, ok := bv.Export().(bool)
		if !ok {
			panic(vm.NewTypeError("%s", "reflex: verdict.bool must be a boolean"))
		}
		vi.Bool = &b
		found = true
	}
	if cv := obj.Get("choice"); isDefinedValue(cv) {
		s, ok := cv.Export().(string)
		if !ok {
			panic(vm.NewTypeError("%s", "reflex: verdict.choice must be a string"))
		}
		vi.Choice = s
		found = true
	}
	if sv := obj.Get("score"); isDefinedValue(sv) {
		var score float64
		switch n := sv.Export().(type) {
		case int64:
			score = float64(n)
		case float64:
			score = n
		default:
			panic(vm.NewTypeError("%s", "reflex: verdict.score must be a number"))
		}
		vi.Score = &score
		found = true
	}
	if !found {
		panic(vm.NewTypeError("%s", "reflex: verdict requires at least one of bool, choice or score"))
	}
	return vi
}

// isDefinedValue reports whether v is present and neither undefined nor null.
func isDefinedValue(v goja.Value) bool {
	return v != nil && !goja.IsUndefined(v) && !goja.IsNull(v)
}

// executeTool implements execute({name, arguments}): binding judge first, then
// evidence capture, then a {stdout, stderr, exit_code} object for the script.
func executeTool(ctx context.Context, vm *goja.Runtime, r *Runtime, st *runState, out *Outcome, in Input, timeout time.Duration, maxOutput int, call goja.FunctionCall) goja.Value {
	req := call.Argument(0)
	if goja.IsUndefined(req) || goja.IsNull(req) {
		panic(vm.NewTypeError("%s", "reflex: execute requires a request object"))
	}
	reqObj := req.ToObject(vm)

	name := ""
	if nv := reqObj.Get("name"); nv != nil {
		name = nv.String()
	}
	if name != "bash" {
		panic(vm.NewTypeError("%s", "reflex: unsupported tool"))
	}

	args := map[string]any{}
	if av := reqObj.Get("arguments"); av != nil && !goja.IsUndefined(av) && !goja.IsNull(av) {
		exported := av.Export()
		m, ok := exported.(map[string]any)
		if !ok {
			panic(vm.NewTypeError("%s", "reflex: arguments must be an object"))
		}
		args = m
	}

	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		panic(vm.NewTypeError("%s", "reflex: arguments.command must be a non-empty string"))
	}
	workdir := in.Workdir
	if raw, ok := args["workdir"]; ok {
		s, ok := raw.(string)
		if !ok {
			panic(vm.NewTypeError("%s", "reflex: arguments.workdir must be a string"))
		}
		if s != "" {
			workdir = s
		}
	}

	// Binding judge: any non-allow verdict (or a judge error) aborts before the
	// tool runs, with zero side effects.
	if r.Bind != nil {
		verdict, err := r.Bind(ctx, ToolCall{Name: name, Arguments: args})
		if err != nil {
			out.Defer = true
			st.markIntentional(fmt.Errorf("reflex: binding judge: %w", err))
			vm.Interrupt(interruptSentinel{})
			return goja.Undefined()
		}
		if verdict != decision.VerdictAllow {
			out.Defer = true
			st.markIntentional(nil)
			vm.Interrupt(interruptSentinel{})
			return goja.Undefined()
		}
	}

	// Fail-closed guard: a rejected command must never reach the sandbox. The
	// VM panic surfaces as a tool error to the script with zero side effects.
	if r.Guard != nil {
		if err := r.Guard(ctx, in.ProjectID, command); err != nil {
			panic(vm.NewTypeError("reflex: guard rejected command: %s", err.Error()))
		}
	}

	rec, err := evidence.Capture(ctx, r.Exec, in.ProjectID, in.SandboxID, command, workdir, timeout)
	if err != nil {
		panic(vm.NewTypeError("reflex: execute failed: %s", err.Error()))
	}
	changed := false
	if capped, truncated := capText(rec.Stdout, maxOutput); truncated {
		rec.Stdout, changed = capped, true
	}
	if capped, truncated := capText(rec.Stderr, maxOutput); truncated {
		rec.Stderr, changed = capped, true
	}
	if changed {
		rec.Truncated = true
		rec.OutputHash = digestRecord(rec)
	}
	out.Evidence = rec

	result := vm.NewObject()
	_ = result.Set("stdout", rec.Stdout)
	_ = result.Set("stderr", rec.Stderr)
	_ = result.Set("exit_code", rec.ExitCode)
	return result
}

// readFileValue implements readFile(path): resolve against the workdir, refuse
// escapes, and cap the returned content without loading an oversized file.
func readFileValue(vm *goja.Runtime, workdir string, maxOutput int, call goja.FunctionCall) goja.Value {
	raw := call.Argument(0).String()
	path, err := resolveWithin(workdir, raw)
	if err != nil {
		panic(vm.NewTypeError("reflex: readFile: %s", err.Error()))
	}
	content, err := readBounded(path, maxOutput)
	if err != nil {
		panic(vm.NewTypeError("reflex: readFile: %s", err.Error()))
	}
	return vm.ToValue(content)
}

// resolveWithin resolves path against workdir and rejects any result whose real
// location escapes the real workdir. Both the root and the target are resolved
// with EvalSymlinks so a symlink inside the workdir cannot expose a file
// outside it. A missing target cannot be resolved; it falls back to the cleaned
// lexical path so the subsequent open reports the real error.
func resolveWithin(workdir, path string) (string, error) {
	base := filepath.Clean(workdir)
	target := filepath.Clean(filepath.Join(base, path))

	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		// Missing target: it cannot be resolved. Keep the lexical check and
		// let the subsequent open report the real error.
		if err := checkWithin(base, target); err != nil {
			return "", err
		}
		return target, nil
	}

	realBase := base
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		realBase = resolved
	}
	if err := checkWithin(realBase, realTarget); err != nil {
		return "", err
	}
	return realTarget, nil
}

// checkWithin rejects target when it is not base or a descendant of base.
func checkWithin(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path escapes workdir")
	}
	return nil
}

// readBounded opens path and reads at most O(maxOutput) bytes. For files larger
// than the budget it keeps the head and tail halves plus a marker, never the
// middle, so a multi-megabyte file cannot force a whole-file allocation.
func readBounded(path string, maxOutput int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()

	if maxOutput <= 0 {
		data, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}

	if size > int64(maxOutput) {
		half := maxOutput / 2
		head := make([]byte, half)
		if half > 0 {
			if _, err := io.ReadFull(f, head); err != nil {
				return "", err
			}
		}
		tail := make([]byte, half)
		if half > 0 {
			if _, err := f.ReadAt(tail, size-int64(half)); err != nil {
				return "", err
			}
		}
		removed := size - int64(2*half)
		return string(head) + fmt.Sprintf("\n...[truncated %d bytes]...\n", removed) + string(tail), nil
	}

	data, err := io.ReadAll(io.LimitReader(f, int64(maxOutput)+1))
	if err != nil {
		return "", err
	}
	capped, _ := capText(string(data), maxOutput)
	return capped, nil
}

// capText keeps the head and tail of s up to limit bytes, inserting a marker
// that records how many bytes were dropped. limit <= 0 means unlimited.
func capText(s string, limit int) (string, bool) {
	if limit <= 0 || len(s) <= limit {
		return s, false
	}
	half := limit / 2
	head := s[:half]
	tail := s[len(s)-half:]
	removed := len(s) - 2*half
	marker := fmt.Sprintf("\n...[truncated %d bytes]...\n", removed)
	return head + marker + tail, true
}

// digestRecord recomputes the evidence output hash after Runtime-level
// truncation. It mirrors the canonical digest used by evidence.Capture.
func digestRecord(rec evidence.Record) string {
	payload := struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}{rec.ExitCode, rec.Stdout, rec.Stderr}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
