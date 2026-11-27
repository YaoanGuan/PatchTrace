package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// wantOutputHash independently recomputes the canonical output digest the
// package is required to produce. It uses its own fixed struct so the test
// does not depend on the implementation's private helper.
func wantOutputHash(exitCode int, stdout, stderr string) string {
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

func staticExec(stdout, stderr string, exitCode int) ExecFunc {
	return func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
		return stdout, stderr, exitCode, nil
	}
}

func recordsEqual(a, b Record) bool {
	if a.Command != b.Command ||
		a.ExitCode != b.ExitCode ||
		a.Stdout != b.Stdout ||
		a.Stderr != b.Stderr ||
		a.SandboxID != b.SandboxID ||
		a.OutputHash != b.OutputHash ||
		a.Truncated != b.Truncated {
		return false
	}
	if !a.StartedAt.Equal(b.StartedAt) || !a.EndedAt.Equal(b.EndedAt) {
		return false
	}
	if len(a.Redacted) != len(b.Redacted) {
		return false
	}
	for i := range a.Redacted {
		if a.Redacted[i] != b.Redacted[i] {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestCaptureRecordsExitAndHash covers the raw evidence path: a non-zero exit
// code returned by exec is valid, the record self-validates, timestamps are
// populated, and OutputHash matches an independently computed canonical digest.
func TestCaptureRecordsExitAndHash(t *testing.T) {
	rec, err := Capture(
		context.Background(),
		staticExec("hello world\n", "", 3),
		"proj-1", "sbx-1", "echo hello", "/work", time.Second,
	)
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}
	if rec.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", rec.ExitCode)
	}
	if rec.SandboxID != "sbx-1" {
		t.Errorf("SandboxID = %q, want sbx-1", rec.SandboxID)
	}
	if rec.Truncated {
		t.Error("Truncated = true, want false")
	}
	if rec.StartedAt.IsZero() || rec.EndedAt.IsZero() {
		t.Errorf("timestamps not set: started=%v ended=%v", rec.StartedAt, rec.EndedAt)
	}
	if rec.EndedAt.Before(rec.StartedAt) {
		t.Errorf("EndedAt %v is before StartedAt %v", rec.EndedAt, rec.StartedAt)
	}

	want := wantOutputHash(rec.ExitCode, rec.Stdout, rec.Stderr)
	if rec.OutputHash != want {
		t.Errorf("OutputHash = %q, want %q", rec.OutputHash, want)
	}
	if rec.OutputHash == wantOutputHash(4, rec.Stdout, rec.Stderr) {
		t.Error("OutputHash did not change with a different exit code")
	}
	if err := rec.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
}

// TestCaptureRedactsSecrets asserts header and key/value secrets are removed
// from command, stdout, and stderr, that match names are reported once in a
// stable order, and that non-secret prose/values are left intact.
func TestCaptureRedactsSecrets(t *testing.T) {
	command := `curl -H "Authorization: Bearer top-secret" https://example.test`
	stdout := strings.Join([]string{
		"HTTP/1.1 200 OK",
		"Authorization: Bearer supersecret",
		"Cookie: session=abc123",
		"Set-Cookie: token=xyz789; Path=/",
		"password=hunter2",
		"API_KEY=key-abc",
		"--user=admin",
		"The password must be strong.",
	}, "\n")

	rec, err := Capture(
		context.Background(),
		staticExec(stdout, "error: PASSWORD=stderr-secret", 0),
		"proj-1", "sbx-1", command, "/work", time.Second,
	)
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}

	for _, secret := range []string{
		"top-secret", "supersecret", "abc123", "xyz789",
		"hunter2", "key-abc", "stderr-secret",
	} {
		if strings.Contains(rec.Command, secret) {
			t.Errorf("command leaked secret %q: %q", secret, rec.Command)
		}
		if strings.Contains(rec.Stdout, secret) {
			t.Errorf("stdout leaked secret %q: %q", secret, rec.Stdout)
		}
		if strings.Contains(rec.Stderr, secret) {
			t.Errorf("stderr leaked secret %q: %q", secret, rec.Stderr)
		}
	}
	if !strings.Contains(rec.Stdout, "[REDACTED]") {
		t.Errorf("stdout missing [REDACTED]: %q", rec.Stdout)
	}
	if !strings.Contains(rec.Stderr, "[REDACTED]") {
		t.Errorf("stderr missing [REDACTED]: %q", rec.Stderr)
	}

	// Do not over-redact: an unrelated --key=value and prose mentioning
	// "password" without a value marker must survive unchanged.
	if !strings.Contains(rec.Stdout, "--user=admin") {
		t.Errorf("stdout over-redacted --user=admin: %q", rec.Stdout)
	}
	if !strings.Contains(rec.Stdout, "The password must be strong.") {
		t.Errorf("stdout over-redacted prose: %q", rec.Stdout)
	}

	want := []string{"Authorization", "Cookie", "Set-Cookie", "password", "api_key"}
	if !equalStrings(rec.Redacted, want) {
		t.Errorf("Redacted = %v, want %v", rec.Redacted, want)
	}
	if err := rec.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
}

// TestCaptureRedactsEnvStyleAndCredentialHeaders covers env-style secret keys
// whose names are separated by '_' or '-', credential headers beyond the bare
// Authorization header, and several secrets sharing one line.
func TestCaptureRedactsEnvStyleAndCredentialHeaders(t *testing.T) {
	stdout := strings.Join([]string{
		"DB_PASSWORD=hunter2",
		"MYSQL_PASSWORD=hunter3",
		"MY_API_KEY=abc-123",
		"my-api-key=abc-456",
		"X-API-Key: header-key-1",
		"Proxy-Authorization: Bearer proxy-secret",
		"Cookie: session=cookieval; Authorization: Bearer shared-secret",
		"--user=admin",
		"The password must be strong.",
	}, "\n")

	rec, err := Capture(
		context.Background(),
		staticExec(stdout, "", 0),
		"proj-1", "sbx-1", "env", "/work", time.Second,
	)
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}

	for _, secret := range []string{
		"hunter2", "hunter3", "abc-123", "abc-456",
		"header-key-1", "proxy-secret", "cookieval", "shared-secret",
	} {
		if strings.Contains(rec.Stdout, secret) {
			t.Errorf("stdout leaked secret %q: %q", secret, rec.Stdout)
		}
	}
	if !strings.Contains(rec.Stdout, "[REDACTED]") {
		t.Errorf("stdout missing [REDACTED]: %q", rec.Stdout)
	}

	// Do not over-redact: an unrelated --key=value and prose mentioning
	// "password" without a value marker must survive unchanged.
	if !strings.Contains(rec.Stdout, "--user=admin") {
		t.Errorf("stdout over-redacted --user=admin: %q", rec.Stdout)
	}
	if !strings.Contains(rec.Stdout, "The password must be strong.") {
		t.Errorf("stdout over-redacted prose: %q", rec.Stdout)
	}

	// Both secrets on the shared Cookie/Authorization line must be reported.
	want := []string{"Authorization", "Proxy-Authorization", "Cookie", "X-API-Key", "password", "api_key"}
	if !equalStrings(rec.Redacted, want) {
		t.Errorf("Redacted = %v, want %v", rec.Redacted, want)
	}
	if err := rec.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
}

// TestParseRoundTrips embeds an encoded record inside a human-readable Chinese
// summary and requires it to parse back to an equal record.
func TestParseRoundTrips(t *testing.T) {
	rec := Record{
		Command:    "nmap -sV 10.0.0.1",
		ExitCode:   0,
		Stdout:     "PORT 80/tcp open http\n",
		Stderr:     "",
		SandboxID:  "sandbox-123",
		StartedAt:  time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EndedAt:    time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
		OutputHash: "deadbeef",
		Truncated:  false,
		Redacted:   []string{"Authorization"},
	}

	content := "扫描完成，结果如下：\n" + rec.Encode() + "\n结论：目标开放 80 端口。"
	parsed, found, err := Parse(content)
	if !found {
		t.Fatal("Parse() found = false, want true")
	}
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}
	if !recordsEqual(rec, parsed) {
		t.Errorf("Parse() = %+v, want %+v", parsed, rec)
	}

	// No evidence block at all is not an error.
	if got, found, err := Parse("没有任何证据块"); found || err != nil || !recordsEqual(got, Record{}) {
		t.Errorf("Parse(no block) = (%+v, %v, %v), want zero record, false, nil", got, found, err)
	}

	// A present but undecodable block is reported as found with an error.
	if _, found, err := Parse("```aix-evidence\n{not json}\n```"); !found || err == nil {
		t.Errorf("Parse(malformed) = found %v, err %v; want found true, err non-nil", found, err)
	}
}

// TestParseRejectsMissingSandboxID requires validation on decode: a block that
// decodes but lacks a sandbox id or command is ErrInvalid.
func TestParseRejectsMissingSandboxID(t *testing.T) {
	cases := []Record{
		{Command: "id", ExitCode: 0},                      // missing sandbox id
		{Command: "   ", SandboxID: "sbx-1", ExitCode: 0}, // missing command
	}
	for _, rec := range cases {
		_, found, err := Parse(rec.Encode())
		if !found {
			t.Errorf("Parse(%+v) found = false, want true", rec)
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%+v) error = %v, want ErrInvalid", rec, err)
		}
	}
}

// TestCaptureTruncatesLargeOutput requires head/tail retention with a marker
// once a stream exceeds the 32 KiB cap.
func TestCaptureTruncatesLargeOutput(t *testing.T) {
	stdout := "STDOUT-HEAD-MARKER\n" + strings.Repeat("A", 100*1024) + "\nSTDOUT-TAIL-MARKER"

	rec, err := Capture(
		context.Background(),
		staticExec(stdout, "", 0),
		"proj-1", "sbx-1", "cat big.log", "/work", time.Second,
	)
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}
	if !rec.Truncated {
		t.Error("Truncated = false, want true")
	}
	if !strings.Contains(rec.Stdout, "STDOUT-HEAD-MARKER") {
		t.Error("stdout lost head content")
	}
	if !strings.Contains(rec.Stdout, "STDOUT-TAIL-MARKER") {
		t.Error("stdout lost tail content")
	}
	if !strings.Contains(rec.Stdout, "...[truncated ") {
		t.Errorf("stdout missing truncation marker: %q", rec.Stdout)
	}
	if len(rec.Stdout) > 32*1024+64 {
		t.Errorf("len(Stdout) = %d, want <= %d", len(rec.Stdout), 32*1024+64)
	}
	if rec.OutputHash != wantOutputHash(rec.ExitCode, rec.Stdout, rec.Stderr) {
		t.Errorf("OutputHash was not computed over the truncated output")
	}
	if err := rec.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
}

// TestCaptureRejectsInvalidInput covers the pre-exec guards and the
// negative-exit-code rule.
func TestCaptureRejectsInvalidInput(t *testing.T) {
	noop := staticExec("ok", "", 0)
	negative := staticExec("ok", "", -1)

	cases := []struct {
		name    string
		exec    ExecFunc
		sandbox string
		command string
	}{
		{"nil exec", nil, "sbx-1", "id"},
		{"empty command", noop, "sbx-1", "   "},
		{"empty sandbox", noop, "", "id"},
		{"negative exit", negative, "sbx-1", "id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Capture(context.Background(), tc.exec, "proj-1", tc.sandbox, tc.command, "/work", time.Second)
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("Capture() error = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestCapturePropagatesExecError requires an exec failure to produce an error
// and never a fabricated record. The returned error must not echo a secret
// from the failing command, while errors.Is still reaches the underlying error.
func TestCapturePropagatesExecError(t *testing.T) {
	sentinel := errors.New("boom")
	exec := func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
		return "", "", 0, sentinel
	}
	command := `curl -H "Authorization: Bearer leak-me" https://example.test`
	rec, err := Capture(context.Background(), exec, "proj-1", "sbx-1", command, "/work", time.Second)
	if err == nil {
		t.Fatal("Capture() error = nil, want non-nil")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("Capture() error = %v, want wrapped %v", err, sentinel)
	}
	if strings.Contains(err.Error(), "leak-me") {
		t.Errorf("Capture() error leaked command secret: %v", err)
	}
	if !recordsEqual(rec, Record{}) {
		t.Errorf("Capture() record = %+v, want zero record on exec error", rec)
	}
}
