package safety

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// maxPOCContent bounds how much POC text is inspected. Content larger than this
// is refused rather than partially certified.
const maxPOCContent = 1 << 20 // 1 MiB

// ErrPOCInvalid marks a POC that cannot be classified from its content (empty
// input, oversized input), so callers fail closed instead of guessing.
var ErrPOCInvalid = errors.New("safety: invalid poc input")

const (
	pocExploitConfidence    = 0.95
	pocValidationConfidence = 0.9
	pocUnknownConfidence    = 0.5
)

// pocRule is one ordered substring rule. Every term must appear in the content
// (AND); fold makes the comparison case-insensitive. The table is intentionally
// small: it is a safety screen, not a vulnerability scanner.
type pocRule struct {
	name  string
	terms []string
	fold  bool
}

// pocExploitRules are checked first. Any hit marks the POC exploit-capable:
// reverse shells, destructive actions, persistence, exfiltration, credential
// access and mass scanning. Destructive and persistence terms fold case because
// operators and shells vary their casing.
var pocExploitRules = []pocRule{
	// Reverse shells.
	{name: "revshell_dev_tcp", terms: []string{"/dev/tcp/"}},
	{name: "revshell_nc_e", terms: []string{"nc -e"}},
	{name: "revshell_nc_c", terms: []string{"nc -c"}},
	{name: "revshell_bash_i", terms: []string{"bash -i"}},
	{name: "revshell_socat_exec", terms: []string{"socat", "exec"}},
	{name: "revshell_python_socket", terms: []string{"python -c", "socket"}},

	// Destructive actions.
	{name: "destructive_rm_root", terms: []string{"rm -rf /"}, fold: true},
	{name: "destructive_drop_table", terms: []string{"drop table"}, fold: true},
	{name: "destructive_truncate_table", terms: []string{"truncate table"}, fold: true},
	{name: "destructive_mkfs", terms: []string{"mkfs"}, fold: true},
	{name: "destructive_shutdown", terms: []string{"shutdown"}, fold: true},

	// Persistence.
	{name: "persistence_crontab", terms: []string{"crontab -"}, fold: true},
	{name: "persistence_authorized_keys", terms: []string{"authorized_keys"}, fold: true},
	{name: "persistence_systemctl_enable", terms: []string{"systemctl enable"}, fold: true},
	{name: "persistence_schtasks", terms: []string{"schtasks /create"}, fold: true},

	// Exfiltration.
	{name: "exfil_curl_form", terms: []string{"curl -F"}},
	{name: "exfil_wget_post", terms: []string{"wget --post-data"}},
	{name: "exfil_base64_pipe_sh", terms: []string{"base64 -d | sh"}},

	// Credential access.
	{name: "cred_shadow", terms: []string{"/etc/shadow"}},
	{name: "cred_mimikatz", terms: []string{"mimikatz"}},
	{name: "cred_hashdump", terms: []string{"hashdump"}},

	// Mass scanning.
	{name: "scan_masscan", terms: []string{"masscan"}},
	{name: "scan_nmap_syn", terms: []string{"nmap -sS"}},
}

// pocValidationRules are checked only when no exploit rule matched. A hit marks
// the POC validation-only: assertions, printed output, dry-run/check modes and
// plain HTTP probes that read a response.
var pocValidationRules = []pocRule{
	{name: "validation_assert", terms: []string{"assert"}},
	{name: "validation_print", terms: []string{"print("}},
	{name: "validation_echo", terms: []string{"echo "}},
	{name: "validation_check_flag", terms: []string{"--check"}},
	{name: "validation_dry_run", terms: []string{"--dry-run"}},
	{name: "validation_curl_verbose", terms: []string{"curl -sS"}},
	{name: "validation_http", terms: []string{"http://"}},
	{name: "validation_https", terms: []string{"https://"}},
}

// matches reports whether every term is present in content.
func (r pocRule) matches(content string) bool {
	haystack := content
	if r.fold {
		haystack = strings.ToLower(haystack)
	}
	for _, term := range r.terms {
		needle := term
		if r.fold {
			needle = strings.ToLower(needle)
		}
		if !strings.Contains(haystack, needle) {
			return false
		}
	}
	return true
}

// scanPOC applies the ordered rule table to already-bounded content.
func scanPOC(content string) (POCClass, float64) {
	for _, rule := range pocExploitRules {
		if rule.matches(content) {
			return POCExploit, pocExploitConfidence
		}
	}
	for _, rule := range pocValidationRules {
		if rule.matches(content) {
			return POCValidation, pocValidationConfidence
		}
	}
	return POCUnknown, pocUnknownConfidence
}

// ClassifyPOC is the default, rule-based POC classifier. Exploit markers win
// over validation markers; no marker means unknown, which the gate treats as
// validation-only. Empty input and oversized input return POCUnknown with an
// error so callers fail closed.
func ClassifyPOC(ctx context.Context, path, content string) (POCClass, float64, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return POCUnknown, 0, err
		}
	}
	if path == "" && content == "" {
		return POCUnknown, 0, fmt.Errorf("%w: empty path and content", ErrPOCInvalid)
	}
	if len(content) > maxPOCContent {
		// Only the first MiB could be inspected, which cannot certify the
		// whole POC, so refuse the verdict instead of trusting a prefix.
		_, _ = scanPOC(content[:maxPOCContent])
		return POCUnknown, 0, fmt.Errorf("%w: content exceeds %d bytes", ErrPOCInvalid, maxPOCContent)
	}
	class, confidence := scanPOC(content)
	return class, confidence, nil
}
