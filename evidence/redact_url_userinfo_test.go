package evidence

import (
	"strings"
	"testing"
)

// TestRedactStripsURLUserinfo pins the URL credential leak fix (I6): userinfo
// embedded in a URL is replaced while the scheme is preserved. A URL without
// userinfo is left untouched.
func TestRedactStripsURLUserinfo(t *testing.T) {
	got, names := Redact("curl https://user:pass@host.example/x")
	if want := "curl https://[REDACTED]@host.example/x"; got != want {
		t.Fatalf("Redact = %q, want %q", got, want)
	}
	if !containsName(names, "url_userinfo") {
		t.Fatalf("Redact names = %v, want url_userinfo", names)
	}

	plain := "curl http://host.example/x"
	if got, names := Redact(plain); got != plain || len(names) != 0 {
		t.Fatalf("plain URL Redact = %q/%v, want unchanged/no names", got, names)
	}
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// TestRedactURLUserinfoKeepsScheme is a narrow check that the scheme survives
// and the replacement is exactly [REDACTED]@.
func TestRedactURLUserinfoKeepsScheme(t *testing.T) {
	got, _ := Redact("see ftp://alice:secret@files.example/path")
	if !strings.HasPrefix(got, "see ftp://[REDACTED]@files.example/path") {
		t.Fatalf("Redact = %q, want the ftp scheme preserved", got)
	}
}
