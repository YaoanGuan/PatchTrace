package reflex

import (
	"context"
	"testing"
	"time"

	"AIxVuln/decision"
)

// TestReplayUsesClaimArgs pins the I2 fix: replay feeds the recorded
// invocation Args (url/command/marker), not the structural Features, so a
// generated reflex that reads a.url reproduces instead of throwing.
func TestReplayUsesClaimArgs(t *testing.T) {
	ctx := context.Background()
	const src = `function run(a) {
		if (!a.url) throw new Error("no url");
		finish({fact: "url=" + a.url, verdict: {choice: "allow"}});
	}`

	record := replayClaim("c1", "proj", map[string]any{"intent_class": "gap"}, decision.Result{Choice: "allow"})
	record.Claim.Args = map[string]any{"url": "http://target.test/", "intent_class": "gap"}

	rt := &Runtime{DefaultTimeout: time.Second, Exec: fakeExec("", "", 0)}
	parity, err := Replay(ctx, rt, src, []decision.Record{record})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if parity.Matched != 1 || parity.Mismatched != 0 {
		t.Fatalf("Parity = %+v, want matched=1 mismatched=0 (Args must reach the script)", parity)
	}
}

// TestReplayFallsBackToFeatures pins backward compatibility: a record with no
// Args (older rows) still feeds Features as the script arguments.
func TestReplayFallsBackToFeatures(t *testing.T) {
	ctx := context.Background()
	const src = `function run(a) { finish({fact: "m=" + a.marker, verdict: {choice: "hit"}}); }`
	record := replayClaim("c1", "proj", map[string]any{"marker": "x"}, decision.Result{Choice: "hit"})

	rt := &Runtime{DefaultTimeout: time.Second, Exec: fakeExec("", "", 0)}
	parity, err := Replay(ctx, rt, src, []decision.Record{record})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if parity.Matched != 1 || parity.Mismatched != 0 {
		t.Fatalf("Parity = %+v, want matched=1 via Features", parity)
	}
}
