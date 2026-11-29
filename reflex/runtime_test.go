package reflex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"AIxVuln/decision"
)

func testInput(t *testing.T) Input {
	t.Helper()
	return Input{
		ProjectID: "proj",
		SandboxID: "sandbox",
		Workdir:   t.TempDir(),
		Timeout:   time.Second,
	}
}

// TestRuntimeRejectsForbiddenIdentifiers verifies that the static check runs
// before any VM work and rejects every dynamic-eval / host-escape identifier.
func TestRuntimeRejectsForbiddenIdentifiers(t *testing.T) {
	sources := []string{
		`function run(a) { return eval("1 + 1"); }`,
		`function run(a) { return Function("return 1")(); }`,
		`function run(a) { return require("fs"); }`,
		`function run(a) { return process.exit(0); }`,
		`function run(a) { return fetch("http://example.test"); }`,
		`function run(a) { return this.constructor; }`,
	}
	for _, src := range sources {
		t.Run(src, func(t *testing.T) {
			execs := 0
			rt := &Runtime{
				DefaultTimeout: time.Second,
				Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
					execs++
					return "", "", 0, nil
				},
			}
			_, err := rt.Run(context.Background(), src, testInput(t))
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("want ErrForbidden, got %v", err)
			}
			if execs != 0 {
				t.Fatalf("static rejection must not execute tools, got %d", execs)
			}
		})
	}
}

// TestRuntimeTimesOut verifies that a non-terminating script is interrupted and
// that the returned error matches context.DeadlineExceeded.
func TestRuntimeTimesOut(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	in := testInput(t)
	in.Timeout = 25 * time.Millisecond

	start := time.Now()
	_, err := rt.Run(context.Background(), `function run(a) { while (true) {} }`, in)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

// TestRuntimeCapsOutput verifies per-stream evidence truncation and the shared
// output budget for readFile.
func TestRuntimeCapsOutput(t *testing.T) {
	big := strings.Repeat("A", 4096)
	rt := &Runtime{
		MaxOutput:      64,
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			return big, big, 0, nil
		},
	}
	in := testInput(t)
	out, err := rt.Run(context.Background(),
		`function run(a) { execute({name: 'bash', arguments: {command: 'cat big'}}); }`, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Evidence.Truncated {
		t.Fatal("evidence must be marked truncated")
	}
	for name, stream := range map[string]string{"stdout": out.Evidence.Stdout, "stderr": out.Evidence.Stderr} {
		if !strings.Contains(stream, "truncated") {
			t.Fatalf("%s missing truncation marker: %q", name, stream)
		}
		if len(stream) >= len(big) {
			t.Fatalf("%s not capped: %d bytes", name, len(stream))
		}
	}

	if err := os.WriteFile(filepath.Join(in.Workdir, "big.txt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = rt.Run(context.Background(),
		`function run(a) { finish(readFile('big.txt')); }`, in)
	if err != nil {
		t.Fatalf("Run readFile: %v", err)
	}
	if !strings.Contains(out.Fact, "truncated") {
		t.Fatalf("readFile result not capped: %d bytes", len(out.Fact))
	}
	if len(out.Fact) >= len(big) {
		t.Fatalf("readFile result not capped: %d bytes", len(out.Fact))
	}

	if _, err := rt.Run(context.Background(),
		`function run(a) { finish(readFile('../../etc/passwd')); }`, in); err == nil {
		t.Fatal("readFile must reject a path escaping the workdir")
	}
}

// TestRuntimeHasNoHostObjects verifies that no Node/browser host globals are
// exposed to the script.
func TestRuntimeHasNoHostObjects(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	src := `function run(a) {
		var leaks = [];
		if (typeof setTimeout !== 'undefined') { leaks.push('setTimeout'); }
		if (typeof module !== 'undefined') { leaks.push('module'); }
		if (typeof exports !== 'undefined') { leaks.push('exports'); }
		if (typeof global !== 'undefined') { leaks.push('global'); }
		if (typeof Buffer !== 'undefined') { leaks.push('Buffer'); }
		if (typeof XMLHttpRequest !== 'undefined') { leaks.push('XMLHttpRequest'); }
		if (typeof Deno !== 'undefined') { leaks.push('Deno'); }
		finish(leaks.length ? leaks.join(',') : 'clean');
	}`
	out, err := rt.Run(context.Background(), src, testInput(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Fact != "clean" {
		t.Fatalf("host objects leaked: %q", out.Fact)
	}
}

// TestRuntimeExecReturnsEvidence verifies the execute() -> evidence.Capture
// wiring and the {stdout, stderr, exit_code} return object.
func TestRuntimeExecReturnsEvidence(t *testing.T) {
	var gotProject, gotCommand, gotWorkdir string
	var gotTimeout time.Duration
	rt := &Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			gotProject, gotCommand, gotWorkdir, gotTimeout = projectID, command, workdir, timeout
			return "hello\n", "", 7, nil
		},
	}
	in := testInput(t)
	out, err := rt.Run(context.Background(), `function run(a) {
		var r = execute({name: 'bash', arguments: {command: 'echo hello'}});
		finish(String(r.exit_code) + ':' + r.stdout.trim());
	}`, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotProject != in.ProjectID {
		t.Fatalf("project id = %q", gotProject)
	}
	if gotCommand != "echo hello" {
		t.Fatalf("command = %q", gotCommand)
	}
	if gotWorkdir != in.Workdir {
		t.Fatalf("workdir = %q", gotWorkdir)
	}
	if gotTimeout != in.Timeout {
		t.Fatalf("timeout = %s", gotTimeout)
	}
	if out.Evidence.Command != "echo hello" || out.Evidence.Stdout != "hello\n" || out.Evidence.ExitCode != 7 {
		t.Fatalf("unexpected evidence: %+v", out.Evidence)
	}
	if out.Evidence.SandboxID != in.SandboxID {
		t.Fatalf("sandbox id = %q", out.Evidence.SandboxID)
	}
	if out.Fact != "7:hello" {
		t.Fatalf("return object not exposed correctly: %q", out.Fact)
	}
}

// TestRuntimeDeferSkipsExecute verifies that review/deny/error from the binding
// judge aborts the script before any tool execution and sets Defer.
func TestRuntimeDeferSkipsExecute(t *testing.T) {
	src := `function run(a) {
		execute({name: 'bash', arguments: {command: 'rm -rf /tmp/x'}});
		finish('should-not-run');
	}`

	cases := []struct {
		name    string
		verdict decision.Verdict
		bindErr error
	}{
		{name: "review", verdict: decision.VerdictReview},
		{name: "deny", verdict: decision.VerdictDeny},
		{name: "bind-error", verdict: decision.VerdictAllow, bindErr: errors.New("judge unavailable")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			execs := 0
			var gotCall ToolCall
			rt := &Runtime{
				DefaultTimeout: time.Second,
				Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
					execs++
					return "", "", 0, nil
				},
				Bind: func(ctx context.Context, call ToolCall) (decision.Verdict, error) {
					gotCall = call
					return tc.verdict, tc.bindErr
				},
			}
			out, err := rt.Run(context.Background(), src, testInput(t))
			if out.Defer != true {
				t.Fatalf("want Defer, got %+v", out)
			}
			if execs != 0 {
				t.Fatalf("deferred reflex executed %d tools", execs)
			}
			if out.Fact != "" {
				t.Fatalf("script continued after defer: %q", out.Fact)
			}
			if gotCall.Name != "bash" || gotCall.Arguments["command"] != "rm -rf /tmp/x" {
				t.Fatalf("binding judge saw %+v", gotCall)
			}
			if tc.bindErr != nil {
				if !errors.Is(err, tc.bindErr) {
					t.Fatalf("want wrapped bind error, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// TestRuntimeSameProgramDifferentArgs verifies that every Run gets a fresh VM
// so the same program with different arguments is independent.
func TestRuntimeSameProgramDifferentArgs(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	src := `function run(a) { finish(a && a.mode ? a.mode : 'none'); }`

	in := testInput(t)
	in.Args = map[string]any{"mode": "one"}
	first, err := rt.Run(context.Background(), src, in)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	in.Args = map[string]any{"mode": "two"}
	second, err := rt.Run(context.Background(), src, in)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if first.Fact != "one" || second.Fact != "two" {
		t.Fatalf("args leaked between runs: %q then %q", first.Fact, second.Fact)
	}
}

// TestStaticCheckRejectsEscapes exercises StaticCheck directly: escape
// identifiers are forbidden, parse errors and a missing entry point are
// invalid, and a plain program is accepted.
func TestStaticCheckRejectsEscapes(t *testing.T) {
	escapes := []string{
		`function run() { eval("1"); }`,
		`function run() { new Function("return 1")(); }`,
		`function run() { require("fs"); }`,
		`function run() { process.exit(1); }`,
		`function run() { fetch("http://example.test"); }`,
		`function run() { return {import: 1}; }`,
		`function run() { var o = {}; o.__proto__; }`,
		`function run() { return this.constructor; }`,
		`function run() { return Object.prototype; }`,
		`function run() { new Proxy({}, {}); }`,
		`function run() { Reflect.get({}, "x"); }`,
		`function run() { WebAssembly; }`,
		`function run() { globalThis; }`,
	}
	for _, src := range escapes {
		if err := StaticCheck(src); !errors.Is(err, ErrForbidden) {
			t.Fatalf("StaticCheck(%q) = %v, want ErrForbidden", src, err)
		}
	}

	if err := StaticCheck(`function run(a) { return a; }`); err != nil {
		t.Fatalf("valid program rejected: %v", err)
	}
	if err := StaticCheck(`function notrun() {}`); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing entry = %v, want ErrInvalid", err)
	}
	if err := StaticCheck(`function run( {`); !errors.Is(err, ErrInvalid) {
		t.Fatalf("parse error = %v, want ErrInvalid", err)
	}
}

// TestRuntimeSanitizesScriptInputs verifies that Args and Occurrence reach the
// VM as plain JSON copies, not as write-through host objects: a script cannot
// mutate caller state, and the mutation does not persist into a second run.
// Inputs that cannot be represented as JSON are rejected as ErrInvalid.
func TestRuntimeSanitizesScriptInputs(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	ctx := context.Background()

	// The program reports whether a previous run's mutation leaked in, then
	// attempts to mutate both host-supplied objects.
	src := `function run(a, read, step, occurrence) {
		var leaked = a.mutated === true || occurrence.touched === true;
		a.mutated = true;
		occurrence.touched = true;
		finish(leaked ? 'leaked' : a.mode);
	}`

	in := testInput(t)
	in.Args = map[string]any{"mode": "original", "nested": map[string]any{"k": "v"}}
	in.Occurrence = map[string]any{"reason": "trigger"}

	for i := 0; i < 2; i++ {
		out, err := rt.Run(ctx, src, in)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if out.Fact != "original" {
			t.Fatalf("run %d: script saw %q, want the original args", i, out.Fact)
		}
		if _, ok := in.Args["mutated"]; ok {
			t.Fatalf("run %d: script mutated caller Args: %#v", i, in.Args)
		}
		if _, ok := in.Occurrence["touched"]; ok {
			t.Fatalf("run %d: script mutated caller Occurrence: %#v", i, in.Occurrence)
		}
		if in.Args["mode"] != "original" {
			t.Fatalf("run %d: caller Args changed: %#v", i, in.Args)
		}
		nested, ok := in.Args["nested"].(map[string]any)
		if !ok || nested["k"] != "v" {
			t.Fatalf("run %d: caller nested Args changed: %#v", i, in.Args["nested"])
		}
	}

	in.Args = map[string]any{"bad": make(chan int)}
	if _, err := rt.Run(ctx, `function run(a) { finish('ok'); }`, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-JSON Args = %v, want ErrInvalid", err)
	}
}

// TestRuntimeCapsFinishFact verifies that finish() applies the same head/tail
// output budget as streams and readFile, so a huge fact cannot exhaust memory
// or flood graph/prompt state.
func TestRuntimeCapsFinishFact(t *testing.T) {
	const maxOut = 64
	rt := &Runtime{MaxOutput: maxOut, DefaultTimeout: time.Second}

	out, err := rt.Run(context.Background(),
		`function run(a) { finish('A'.repeat(1000000)); }`, testInput(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.Fact, "truncated") {
		t.Fatalf("fact missing truncation marker: %d bytes", len(out.Fact))
	}
	// Head/tail budget plus one marker line, with a little slack.
	if len(out.Fact) > maxOut+64 {
		t.Fatalf("fact = %d bytes, want <= %d", len(out.Fact), maxOut+64)
	}
}

// TestRuntimeFinishCanStop verifies the additive structured finish form:
// finish({fact, stop}) reports a fact and asks the runner to stop in one call,
// while finish(fact) and finish({fact, stop:false}) leave Stop false.
func TestRuntimeFinishCanStop(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	ctx := context.Background()

	out, err := rt.Run(ctx, `function run(a) { finish({fact: 'refuted', stop: true}); }`, testInput(t))
	if err != nil {
		t.Fatalf("Run structured stop: %v", err)
	}
	if out.Fact != "refuted" {
		t.Fatalf("Fact = %q, want refuted", out.Fact)
	}
	if !out.Stop {
		t.Fatal("finish({fact, stop:true}) must set Stop")
	}

	out, err = rt.Run(ctx, `function run(a) { finish({fact: 'plain', stop: false}); }`, testInput(t))
	if err != nil {
		t.Fatalf("Run structured no-stop: %v", err)
	}
	if out.Fact != "plain" || out.Stop {
		t.Fatalf("finish({fact, stop:false}) = %+v, want fact plain and Stop false", out)
	}

	out, err = rt.Run(ctx, `function run(a) { finish('legacy'); }`, testInput(t))
	if err != nil {
		t.Fatalf("Run legacy finish: %v", err)
	}
	if out.Fact != "legacy" || out.Stop {
		t.Fatalf("finish(string) = %+v, want fact legacy and Stop false", out)
	}
}

// TestRuntimeFinishEmitsVerdict verifies the structured finish form accepts an
// optional verdict object and maps bool/choice/score onto Outcome.Verdict. A
// verdict object with none of the three fields is a JS error.
func TestRuntimeFinishEmitsVerdict(t *testing.T) {
	rt := &Runtime{DefaultTimeout: time.Second}
	ctx := context.Background()

	t.Run("bool-only", func(t *testing.T) {
		out, err := rt.Run(ctx,
			`function run(a) { finish({fact: "checked", verdict: {bool: true}}); }`, testInput(t))
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Fact != "checked" {
			t.Fatalf("Fact = %q, want checked", out.Fact)
		}
		if out.Verdict == nil || out.Verdict.Bool == nil || !*out.Verdict.Bool {
			t.Fatalf("Verdict = %+v, want Bool true", out.Verdict)
		}
		if out.Verdict.Choice != "" || out.Verdict.Score != nil {
			t.Fatalf("Verdict = %+v, want choice/score absent", out.Verdict)
		}
	})

	t.Run("choice-only", func(t *testing.T) {
		out, err := rt.Run(ctx,
			`function run(a) { finish({fact: "checked", verdict: {choice: "allow"}}); }`, testInput(t))
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Verdict == nil || out.Verdict.Choice != "allow" {
			t.Fatalf("Verdict = %+v, want choice allow", out.Verdict)
		}
		if out.Verdict.Bool != nil || out.Verdict.Score != nil {
			t.Fatalf("Verdict = %+v, want bool/score absent", out.Verdict)
		}
	})

	t.Run("score-only", func(t *testing.T) {
		out, err := rt.Run(ctx,
			`function run(a) { finish({fact: "checked", verdict: {score: 0.9}}); }`, testInput(t))
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Verdict == nil || out.Verdict.Score == nil || *out.Verdict.Score != 0.9 {
			t.Fatalf("Verdict = %+v, want score 0.9", out.Verdict)
		}
		if out.Verdict.Bool != nil || out.Verdict.Choice != "" {
			t.Fatalf("Verdict = %+v, want bool/choice absent", out.Verdict)
		}
	})

	t.Run("all-fields-and-stop", func(t *testing.T) {
		out, err := rt.Run(ctx,
			`function run(a) { finish({fact: "checked", verdict: {bool: false, choice: "defer", score: 0.25}, stop: true}); }`, testInput(t))
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.Verdict == nil || out.Verdict.Bool == nil || *out.Verdict.Bool ||
			out.Verdict.Choice != "defer" || out.Verdict.Score == nil || *out.Verdict.Score != 0.25 {
			t.Fatalf("Verdict = %+v, want all three fields", out.Verdict)
		}
		if !out.Stop {
			t.Fatal("structured finish must still honour stop:true")
		}
	})

	t.Run("missing-verdict-fields", func(t *testing.T) {
		_, err := rt.Run(ctx,
			`function run(a) { finish({fact: "checked", verdict: {}}); }`, testInput(t))
		if err == nil {
			t.Fatal("finish with an empty verdict object must be a JS error")
		}
	})
}

// canonicalDigest independently recomputes the canonical evidence output
// digest, mirroring evidence's fixed struct so the test does not depend on
// reflex's private helper.
func canonicalDigest(exitCode int, stdout, stderr string) string {
	payload := struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}{exitCode, stdout, stderr}
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestRuntimeEvidenceHashCoversTruncatedOutput verifies that when the runtime
// truncates a stream after evidence.Capture, Outcome.Evidence.OutputHash is
// recomputed over the stored (truncated) exit code/stdout/stderr.
func TestRuntimeEvidenceHashCoversTruncatedOutput(t *testing.T) {
	const bigLen = 4096
	big := strings.Repeat("A", bigLen)
	rt := &Runtime{
		MaxOutput:      64,
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			return big, "err", 3, nil
		},
	}

	out, err := rt.Run(context.Background(),
		`function run(a) { execute({name: 'bash', arguments: {command: 'cat big'}}); }`, testInput(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Evidence.Truncated {
		t.Fatal("evidence must be marked truncated")
	}
	want := canonicalDigest(out.Evidence.ExitCode, out.Evidence.Stdout, out.Evidence.Stderr)
	if out.Evidence.OutputHash != want {
		t.Fatalf("OutputHash = %q, want digest over stored output %q", out.Evidence.OutputHash, want)
	}
	if out.Evidence.OutputHash == canonicalDigest(3, big, "err") {
		t.Fatal("OutputHash was not recomputed after runtime truncation")
	}
}

// TestRuntimeReadFileRejectsSymlinkEscape verifies that readFile resolves
// symbolic links and refuses a link inside the workdir that points outside it,
// while a normal relative file still reads.
func TestRuntimeReadFileRejectsSymlinkEscape(t *testing.T) {
	workdir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(workdir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(workdir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "ok.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{DefaultTimeout: time.Second}
	in := Input{ProjectID: "proj", SandboxID: "sandbox", Workdir: workdir, Timeout: time.Second}
	ctx := context.Background()

	for _, path := range []string{"link", "dirlink/secret.txt"} {
		out, err := rt.Run(ctx, `function run(a) { finish(readFile('`+path+`')); }`, in)
		if err == nil {
			t.Fatalf("readFile(%q) followed an escaping symlink; fact=%q", path, out.Fact)
		}
		if strings.Contains(out.Fact, "TOP-SECRET") {
			t.Fatalf("readFile(%q) leaked host content: %q", path, out.Fact)
		}
	}

	out, err := rt.Run(ctx, `function run(a) { finish(readFile('ok.txt')); }`, in)
	if err != nil {
		t.Fatalf("normal relative file failed: %v", err)
	}
	if out.Fact != "ok" {
		t.Fatalf("normal relative file fact = %q", out.Fact)
	}
}

// TestRuntimeReadFileBoundsAllocation verifies that a large file is capped
// without reading the whole file into memory. It checks the returned length and
// a coarse allocation bound (the file is far larger than the budget).
func TestRuntimeReadFileBoundsAllocation(t *testing.T) {
	const (
		fileSize = 16 << 20
		maxOut   = 64
	)
	workdir := t.TempDir()
	big := filepath.Join(workdir, "big.txt")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(fileSize); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{MaxOutput: maxOut, DefaultTimeout: time.Second}
	in := Input{ProjectID: "proj", SandboxID: "sandbox", Workdir: workdir, Timeout: time.Second}

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out, err := rt.Run(context.Background(), `function run(a) { finish(readFile('big.txt')); }`, in)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.Fact, "truncated") {
		t.Fatalf("large file not truncated: %d bytes", len(out.Fact))
	}
	// Head/tail budget plus one marker line, with a little slack.
	if len(out.Fact) > maxOut+64 {
		t.Fatalf("readFile result = %d bytes, want <= %d", len(out.Fact), maxOut+64)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("readFile allocated %d bytes for a %d-byte file; want O(maxOutput)", allocated, fileSize)
	}
}

// TestRuntimeGuardBlocksExec verifies that the pre-exec guard rejects a command
// before evidence capture, so the sandbox Exec is never called and the script
// observes a tool error.
func TestRuntimeGuardBlocksExec(t *testing.T) {
	execs := 0
	sentinel := errors.New("command requires approval")
	var gotProject, gotCommand string
	rt := &Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			execs++
			return "", "", 0, nil
		},
		Guard: func(ctx context.Context, projectID, command string) error {
			gotProject, gotCommand = projectID, command
			return sentinel
		},
	}
	in := testInput(t)
	_, err := rt.Run(context.Background(), `function run() {
		execute({name: 'bash', arguments: {command: 'make install'}});
		finish('should-not-run');
	}`, in)
	if err == nil {
		t.Fatal("Run returned no error for a guard-blocked command")
	}
	if !strings.Contains(err.Error(), sentinel.Error()) {
		t.Fatalf("Run error = %v, want it to carry the guard error", err)
	}
	if execs != 0 {
		t.Fatalf("guarded command reached Exec %d times, want 0", execs)
	}
	if gotProject != in.ProjectID || gotCommand != "make install" {
		t.Fatalf("guard saw (%q, %q), want (%q, %q)", gotProject, gotCommand, in.ProjectID, "make install")
	}
}
