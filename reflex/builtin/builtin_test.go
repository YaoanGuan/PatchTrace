package builtin

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"AIxVuln/reflex"
)

// execFunc builds a fake sandbox boundary that records how many times it was
// called. Tests never touch Docker or the network.
func execFunc(stdout, stderr string, code int, err error, calls *int) reflex.ExecFunc {
	return func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
		if calls != nil {
			*calls = *calls + 1
		}
		return stdout, stderr, code, err
	}
}

func builtinInput(t *testing.T, args map[string]any) reflex.Input {
	t.Helper()
	return reflex.Input{
		ProjectID: "proj-1",
		SandboxID: "sandbox-1",
		Workdir:   t.TempDir(),
		Timeout:   time.Second,
		Args:      args,
	}
}

func mustBuiltin(t *testing.T, name string) Builtin {
	t.Helper()
	b, ok := ByName(name)
	if !ok {
		t.Fatalf("ByName(%q) = false", name)
	}
	return b
}

// TestBuiltinHTTPProbeCapturesEvidence drives http_probe end to end. It checks
// the exact curl command shape, that evidence is bound to the input sandbox, and
// that the reported fact carries a bounded summary rather than the body.
func TestBuiltinHTTPProbeCapturesEvidence(t *testing.T) {
	body := "BODY-PREFIX-" + strings.Repeat("x", 140) + "-TAIL-LEAK-CHECK"
	stdout := "HTTP/1.1 200 OK\r\n" +
		"Content-Type: text/html\r\n" +
		"X-Edge: a\r\n" +
		"Set-Cookie: sid=SECRETCOOKIE\r\n" +
		"\r\n" + body

	var gotCommand string
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			gotCommand = command
			return stdout, "", 0, nil
		},
	}

	b := mustBuiltin(t, "http_probe")
	in := builtinInput(t, map[string]any{
		"url":     "https://example.com:8443/path?q=1",
		"headers": map[string]any{"X-Test": "yes"},
	})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if !strings.HasPrefix(gotCommand, "curl -sS -D -") {
		t.Fatalf("command = %q, want prefix %q", gotCommand, "curl -sS -D -")
	}
	if !strings.Contains(gotCommand, "--max-redirs 0") {
		t.Fatalf("command missing --max-redirs 0: %q", gotCommand)
	}
	if !strings.Contains(gotCommand, "https://example.com:8443/path?q=1") {
		t.Fatalf("command missing url: %q", gotCommand)
	}
	if !strings.Contains(gotCommand, "-H 'X-Test: yes'") {
		t.Fatalf("command missing header: %q", gotCommand)
	}

	if out.Evidence.OutputHash == "" {
		t.Fatal("evidence output hash is empty")
	}
	if out.Evidence.SandboxID != in.SandboxID {
		t.Fatalf("evidence sandbox = %q, want %q", out.Evidence.SandboxID, in.SandboxID)
	}
	if out.Stop {
		t.Fatal("http_probe must not set Stop")
	}

	if !strings.Contains(out.Fact, "example.com") {
		t.Fatalf("fact missing host: %q", out.Fact)
	}
	if !strings.Contains(out.Fact, "200") {
		t.Fatalf("fact missing status: %q", out.Fact)
	}
	if !strings.Contains(out.Fact, "headers=3") {
		t.Fatalf("fact missing header count: %q", out.Fact)
	}
	if strings.Contains(out.Fact, "/path") {
		t.Fatalf("fact leaked the url path: %q", out.Fact)
	}
	if strings.Contains(out.Fact, body) {
		t.Fatalf("fact leaked the full body: %q", out.Fact)
	}
	if strings.Contains(out.Fact, "-TAIL-LEAK-CHECK") {
		t.Fatalf("fact leaked body tail: %q", out.Fact)
	}
	if strings.Contains(out.Fact, "SECRETCOOKIE") {
		t.Fatalf("fact leaked cookie value: %q", out.Fact)
	}
}

// TestBuiltinHTTPProbeQuotesURL is the regression test for shell-quoting the
// URL. A URL carrying &, ;, a space and # must reach execute as one shell
// argument; otherwise bash would split it, background curl, run an assignment,
// or comment out the rest of the command.
func TestBuiltinHTTPProbeQuotesURL(t *testing.T) {
	rawURL := "https://x.test/?a=1&b=2;echo pwned #frag"
	var gotCommand string
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			gotCommand = command
			return "HTTP/1.1 200 OK\r\n\r\nok", "", 0, nil
		},
	}

	b := mustBuiltin(t, "http_probe")
	in := builtinInput(t, map[string]any{"url": rawURL})
	if _, err := rt.Run(context.Background(), b.Source, in); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := "curl -sS -D - --max-redirs 0 --max-time 20 '" + rawURL + "'"
	if gotCommand != want {
		t.Fatalf("command = %q, want %q", gotCommand, want)
	}
	if !strings.Contains(gotCommand, rawURL) {
		t.Fatalf("fake exec did not receive the full url: %q", gotCommand)
	}
}

// TestBuiltinEvidenceCollectOnFailure verifies that a non-zero command exit is
// still reported as objective evidence: no error, no Stop, and a fact that
// names the exit code and a stderr excerpt.
func TestBuiltinEvidenceCollectOnFailure(t *testing.T) {
	calls := 0
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec:           execFunc("", "bash: id: command not found\nsecond diagnostic line\n", 2, nil, &calls),
	}

	b := mustBuiltin(t, "evidence_collect")
	in := builtinInput(t, map[string]any{"command": "id"})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 1 {
		t.Fatalf("execute called %d times, want 1", calls)
	}
	if out.Stop {
		t.Fatal("evidence_collect must not set Stop")
	}
	if !strings.Contains(out.Fact, "exit=2") {
		t.Fatalf("fact missing exit code: %q", out.Fact)
	}
	if !strings.Contains(out.Fact, "command not found") {
		t.Fatalf("fact missing stderr excerpt: %q", out.Fact)
	}
	if out.Evidence.Command != "id" || out.Evidence.OutputHash == "" {
		t.Fatalf("missing evidence: %+v", out.Evidence)
	}
}

// TestBuiltinStopOnMarkerRefutes verifies the refutation triggers keyed on the
// real HTTP status in url mode and on the marker in command mode.
//
//   - url mode: a fake curl response carrying HTTP/1.1 404 and a body that does
//     contain the marker must refute on the status, not claim the marker is
//     missing.
//   - command mode with the marker absent must refute and say "not found".
//   - command mode with the marker present must not refute and say "found".
func TestBuiltinStopOnMarkerRefutes(t *testing.T) {
	t.Run("url-404-marker-present", func(t *testing.T) {
		calls := 0
		var gotCommand string
		rt := &reflex.Runtime{
			DefaultTimeout: time.Second,
			Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
				calls++
				gotCommand = command
				return "HTTP/1.1 404 Not Found\r\n" +
					"Content-Type: text/plain\r\n" +
					"\r\n" +
					"flag{CVE-2026-0001}\n", "", 0, nil
			},
		}
		b := mustBuiltin(t, "stop_on_marker")
		in := builtinInput(t, map[string]any{
			"command": "curl -s http://target.test/probe",
			"url":     "http://target.test/missing",
			"marker":  "CVE-2026-0001",
		})
		out, err := rt.Run(context.Background(), b.Source, in)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if calls != 1 {
			t.Fatalf("execute called %d times, want 1", calls)
		}
		wantCommand := "curl -sS -D - --max-redirs 0 --max-time 20 'http://target.test/missing'"
		if gotCommand != wantCommand {
			t.Fatalf("probe command = %q, want %q", gotCommand, wantCommand)
		}
		if !out.Stop {
			t.Fatalf("want Stop=true, outcome=%+v", out)
		}
		if !strings.Contains(out.Fact, "status=404") {
			t.Fatalf("fact does not name the real 404 status: %q", out.Fact)
		}
		if strings.Contains(out.Fact, "not found") {
			t.Fatalf("404 refutation must not claim the marker is missing: %q", out.Fact)
		}
		if !strings.Contains(out.Fact, "refuted") {
			t.Fatalf("fact does not say refuted: %q", out.Fact)
		}
	})

	t.Run("command-marker-absent", func(t *testing.T) {
		calls := 0
		rt := &reflex.Runtime{
			DefaultTimeout: time.Second,
			Exec:           execFunc("service reachable\nno matching banner\n", "", 0, nil, &calls),
		}
		b := mustBuiltin(t, "stop_on_marker")
		in := builtinInput(t, map[string]any{
			"command": "curl -s http://target.test/probe",
			"marker":  "CVE-2026-0001",
		})
		out, err := rt.Run(context.Background(), b.Source, in)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if calls != 1 {
			t.Fatalf("execute called %d times, want 1", calls)
		}
		if !out.Stop {
			t.Fatalf("want Stop=true, outcome=%+v", out)
		}
		if !strings.Contains(out.Fact, "not found") {
			t.Fatalf("fact does not say not found: %q", out.Fact)
		}
		if !strings.Contains(out.Fact, "refuted") {
			t.Fatalf("fact does not say refuted: %q", out.Fact)
		}
		if !strings.Contains(out.Fact, "exit=0") {
			t.Fatalf("fact missing exit code: %q", out.Fact)
		}
	})

	t.Run("command-marker-present", func(t *testing.T) {
		calls := 0
		rt := &reflex.Runtime{
			DefaultTimeout: time.Second,
			Exec:           execFunc("banner says CVE-2026-0001 here\n", "", 0, nil, &calls),
		}
		b := mustBuiltin(t, "stop_on_marker")
		in := builtinInput(t, map[string]any{
			"command": "curl -s http://target.test/probe",
			"marker":  "CVE-2026-0001",
		})
		out, err := rt.Run(context.Background(), b.Source, in)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if calls != 1 {
			t.Fatalf("execute called %d times, want 1", calls)
		}
		if out.Stop {
			t.Fatalf("present marker must not set Stop, outcome=%+v", out)
		}
		if !strings.Contains(out.Fact, "found") {
			t.Fatalf("fact does not say found: %q", out.Fact)
		}
		if strings.Contains(out.Fact, "not found") {
			t.Fatalf("fact claims the present marker is missing: %q", out.Fact)
		}
	})
}

// TestBuiltinRequiresExplicitCommand verifies every script validates its
// arguments before touching the sandbox boundary. A missing arg is an error and
// must never execute a command.
func TestBuiltinRequiresExplicitCommand(t *testing.T) {
	cases := []struct {
		name    string
		builtin string
		args    map[string]any
	}{
		{name: "http-probe-no-url", builtin: "http_probe", args: map[string]any{}},
		{name: "http-probe-empty-url", builtin: "http_probe", args: map[string]any{"url": "   "}},
		{name: "http-probe-bad-scheme", builtin: "http_probe", args: map[string]any{"url": "ftp://target.test/x"}},
		{name: "evidence-collect-no-command", builtin: "evidence_collect", args: map[string]any{}},
		{name: "evidence-collect-empty-command", builtin: "evidence_collect", args: map[string]any{"command": "  "}},
		{name: "stop-on-marker-no-command", builtin: "stop_on_marker", args: map[string]any{"marker": "M"}},
		{name: "stop-on-marker-no-marker", builtin: "stop_on_marker", args: map[string]any{"command": "echo M"}},
		{name: "stop-on-marker-empty-marker", builtin: "stop_on_marker", args: map[string]any{"command": "echo M", "marker": ""}},
		{name: "stop-on-marker-bad-url", builtin: "stop_on_marker", args: map[string]any{"command": "echo M", "marker": "M", "url": "ftp://target.test/x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rt := &reflex.Runtime{
				DefaultTimeout: time.Second,
				Exec:           execFunc("found\n", "", 0, nil, &calls),
			}
			b := mustBuiltin(t, tc.builtin)
			in := builtinInput(t, tc.args)
			if _, err := rt.Run(context.Background(), b.Source, in); err == nil {
				t.Fatal("expected an argument validation error")
			}
			if calls != 0 {
				t.Fatalf("invalid args executed a command %d time(s)", calls)
			}
		})
	}
}

// TestBuiltinStopOnMarkerFindsMarker verifies the non-refuting branch: a marker
// present with a normal exit reports the find and does not stop the chain.
func TestBuiltinStopOnMarkerFindsMarker(t *testing.T) {
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec:           execFunc("banner says CVE-2026-0001 here\n", "", 0, nil, nil),
	}
	b := mustBuiltin(t, "stop_on_marker")
	in := builtinInput(t, map[string]any{
		"command": "curl -s http://target.test/probe",
		"marker":  "CVE-2026-0001",
	})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Stop {
		t.Fatal("found marker must not set Stop")
	}
	if !strings.Contains(out.Fact, "found") {
		t.Fatalf("fact does not say found: %q", out.Fact)
	}
}

// TestBuiltincatalogAndSeed verifies the builtin catalog is stable and Seed
// writes four version-1 active rows idempotently.
func TestBuiltinCatalogAndSeed(t *testing.T) {
	all := All()
	if len(all) != 4 {
		t.Fatalf("All() returned %d builtins, want 4", len(all))
	}
	wantOrder := []string{"http_probe", "evidence_collect", "stop_on_marker", "fingerprint_lookup"}
	for i, b := range all {
		if b.Name != wantOrder[i] {
			t.Fatalf("All()[%d].Name = %q, want %q", i, b.Name, wantOrder[i])
		}
		if b.Version != 1 {
			t.Fatalf("%s version = %d, want 1", b.Name, b.Version)
		}
		if b.Status != "active" {
			t.Fatalf("%s status = %q, want active", b.Name, b.Status)
		}
		if b.Entry != "run" {
			t.Fatalf("%s entry = %q, want run", b.Name, b.Entry)
		}
		if strings.TrimSpace(b.Source) == "" {
			t.Fatalf("%s source is empty", b.Name)
		}
		var schema map[string]any
		if err := json.Unmarshal([]byte(b.ArgsSchema), &schema); err != nil {
			t.Fatalf("%s args schema is not JSON: %v", b.Name, err)
		}
	}
	if all[0].Signature != HTTPProbeSignature ||
		all[1].Signature != EvidenceCollectSignature ||
		all[2].Signature != StopOnMarkerSignature ||
		all[3].Signature != FingerprintLookupSignature {
		t.Fatalf("signatures = %q/%q/%q/%q",
			all[0].Signature, all[1].Signature, all[2].Signature, all[3].Signature)
	}
	if _, ok := ByName("does_not_exist"); ok {
		t.Fatal("ByName matched an unknown name")
	}

	store, err := reflex.OpenStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := Seed(ctx, store); err != nil {
			t.Fatalf("Seed pass %d: %v", i, err)
		}
	}
	for _, b := range all {
		got, err := store.Get(ctx, b.ID)
		if err != nil {
			t.Fatalf("Get(%s): %v", b.ID, err)
		}
		if got == nil {
			t.Fatalf("%s missing after Seed", b.Name)
		}
		if got.Version != 1 || got.Status != "active" || got.Signature != b.Signature {
			t.Fatalf("%s row = version %d status %q signature %q", b.Name, got.Version, got.Status, got.Signature)
		}
	}
}

// TestFingerprintLookupBuiltin drives the fourth builtin end to end. It checks
// the exact bounded curl shape, that the reported fact carries the Server and
// X-Powered-By headers for the Go router to classify, and that invalid input
// throws before the sandbox boundary. The script itself must not claim a
// product: it only reports objective header facts.
func TestFingerprintLookupBuiltin(t *testing.T) {
	stdout := "HTTP/1.1 200 OK\r\n" +
		"Server: nginx/1.18.0\r\n" +
		"X-Powered-By: PHP/8.1.2\r\n" +
		"\r\n" +
		"<body/>"

	var gotCommand string
	calls := 0
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			calls++
			gotCommand = command
			return stdout, "", 0, nil
		},
	}

	b := mustBuiltin(t, "fingerprint_lookup")
	in := builtinInput(t, map[string]any{"url": "http://target.test/"})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 1 {
		t.Fatalf("execute called %d times, want 1", calls)
	}

	wantCommand := "curl -sS -D - --max-redirs 0 --max-time 20 'http://target.test/'"
	if gotCommand != wantCommand {
		t.Fatalf("command = %q, want %q", gotCommand, wantCommand)
	}

	for _, want := range []string{
		`server="nginx/1.18.0"`,
		`x_powered_by="PHP/8.1.2"`,
		"status=200",
	} {
		if !strings.Contains(out.Fact, want) {
			t.Fatalf("fact %q missing %q", out.Fact, want)
		}
	}
	if strings.Contains(out.Fact, "<body/>") {
		t.Fatalf("fact leaked body content: %q", out.Fact)
	}
	if out.Stop {
		t.Fatal("fingerprint_lookup must not set Stop")
	}

	invalid := []struct {
		name string
		args map[string]any
	}{
		{name: "missing-url", args: map[string]any{}},
		{name: "empty-url", args: map[string]any{"url": "   "}},
		{name: "bad-scheme", args: map[string]any{"url": "ftp://target.test/x"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			execCalls := 0
			rt := &reflex.Runtime{
				DefaultTimeout: time.Second,
				Exec:           execFunc("", "", 0, nil, &execCalls),
			}
			in := builtinInput(t, tc.args)
			if _, err := rt.Run(context.Background(), b.Source, in); err == nil {
				t.Fatal("expected an argument validation error")
			}
			if execCalls != 0 {
				t.Fatalf("invalid args executed a command %d time(s)", execCalls)
			}
		})
	}
}
