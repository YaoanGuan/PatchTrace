package dispatch

import "testing"

// TestHighRiskContentInflections pins the J minor: the high-risk content screen
// matches common inflections of exploit/attack while still ignoring benign words
// that merely share a prefix.
func TestHighRiskContentInflections(t *testing.T) {
	risky := []string{
		"write an exploit for the bug",
		"the exploit works",
		"exploits the parser",
		"exploited in the wild",
		"attacks the auth flow",
		"attacking the login endpoint",
		"craft a PoC",
	}
	for _, content := range risky {
		if !isHighRiskIntent("gap", content) {
			t.Errorf("isHighRiskIntent(gap, %q) = false, want true", content)
		}
	}

	benign := []string{
		"exploitation overview",
		"pocket change",
		"attacker model",
		"verify the patch",
	}
	for _, content := range benign {
		if isHighRiskIntent("gap", content) {
			t.Errorf("isHighRiskIntent(gap, %q) = true, want false", content)
		}
	}
}
