package evidence

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewRecordRedactsTruncatesAndHashes(t *testing.T) {
	started := time.Now().Add(-time.Second)
	ended := time.Now()
	rec, err := NewRecord(
		`curl -H 'Authorization: Bearer topsecret' http://127.0.0.1/`,
		"Authorization: Bearer topsecret\n"+strings.Repeat("a", maxStreamBytes+64),
		"",
		"sb-1",
		0,
		started,
		ended,
	)
	if err != nil {
		t.Fatalf("NewRecord: %v", err)
	}
	if strings.Contains(rec.Command, "topsecret") || strings.Contains(rec.Stdout, "topsecret") {
		t.Fatalf("secret leaked into record: %+v", rec)
	}
	if !rec.Truncated {
		t.Fatal("oversized stdout must be marked truncated")
	}
	if len(rec.OutputHash) != 64 {
		t.Fatalf("output hash = %q, want sha256 hex", rec.OutputHash)
	}
	if rec.SandboxID != "sb-1" || rec.ExitCode != 0 {
		t.Fatalf("unexpected record identity: %+v", rec)
	}
	if err := rec.Validate(); err != nil {
		t.Fatalf("record invalid: %v", err)
	}
}

func TestNewRecordRejectsInvalidInput(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name      string
		command   string
		sandboxID string
		exitCode  int
	}{
		{name: "blank command", command: " ", sandboxID: "sb", exitCode: 0},
		{name: "blank sandbox", command: "id", sandboxID: " ", exitCode: 0},
		{name: "negative exit", command: "id", sandboxID: "sb", exitCode: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewRecord(tc.command, "", "", tc.sandboxID, tc.exitCode, now, now); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}
