package builtin

import (
	"context"
	"strings"
	"testing"
	"time"

	"AIxVuln/reflex"
)

// TestStopOnMarkerHidesURLUserinfo proves the fact never carries credentials
// embedded in the probed URL: only the authority is reported (I6).
func TestStopOnMarkerHidesURLUserinfo(t *testing.T) {
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec:           execFunc("HTTP/1.1 200 OK\r\n\r\nnothing here\n", "", 0, nil, nil),
	}
	b := mustBuiltin(t, "stop_on_marker")
	in := builtinInput(t, map[string]any{
		"command": "echo probe",
		"url":     "http://user:pass@target.test/secret",
		"marker":  "CVE-2026-0001",
	})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Stop {
		t.Fatalf("absent marker must refute, outcome=%+v", out)
	}
	if strings.Contains(out.Fact, "user:pass") {
		t.Fatalf("fact leaked URL userinfo: %q", out.Fact)
	}
	if !strings.Contains(out.Fact, "target.test") {
		t.Fatalf("fact missing probed host: %q", out.Fact)
	}
}

// TestStopOnMarkerProbeFailureState proves a connection failure is reported as
// a failed probe, not as an absent marker: curl produced no status line, so the
// script never observed the target.
func TestStopOnMarkerProbeFailureState(t *testing.T) {
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec:           execFunc("curl: (7) Failed to connect to target.test port 80\n", "", 7, nil, nil),
	}
	b := mustBuiltin(t, "stop_on_marker")
	in := builtinInput(t, map[string]any{
		"command": "echo probe",
		"url":     "http://target.test/secret",
		"marker":  "CVE-2026-0001",
	})
	out, err := rt.Run(context.Background(), b.Source, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.Stop {
		t.Fatalf("failed probe must still refute the chain, outcome=%+v", out)
	}
	if !strings.Contains(out.Fact, "probe failed") {
		t.Fatalf("fact does not report the failed probe: %q", out.Fact)
	}
	if strings.Contains(out.Fact, "not found") {
		t.Fatalf("fact mislabels a failed probe as a missing marker: %q", out.Fact)
	}
}
