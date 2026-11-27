package decision

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Features is the de-identified, structural view of a claim used to derive its
// signature. It must never carry target names, URLs, credentials, response
// bodies or any other secret: only counts, coarse classes and a Hint digest.
type Features struct {
	FactCount, IntentCount, OpenIntents, ObservationCount           int
	TypeHistogram                                                   map[string]int
	IntentClass, ToolClass, CommandClass, ResponseClass, HintDigest string
}

// signatureHexLength is the number of hex characters kept from the SHA-256
// digest. Callers must treat the signature as opaque.
const signatureHexLength = 16

// signaturePayload is the canonical JSON shape hashed by Signature. Keeping an
// explicit payload (rather than marshaling Features directly) makes the on-wire
// keys stable if the Go field names ever change.
type signaturePayload struct {
	TaskType         string         `json:"task_type"`
	FactCount        int            `json:"fact_count"`
	IntentCount      int            `json:"intent_count"`
	OpenIntents      int            `json:"open_intents"`
	ObservationCount int            `json:"observation_count"`
	TypeHistogram    map[string]int `json:"type_histogram"`
	IntentClass      string         `json:"intent_class"`
	ToolClass        string         `json:"tool_class"`
	CommandClass     string         `json:"command_class"`
	ResponseClass    string         `json:"response_class"`
	HintDigest       string         `json:"hint_digest"`
}

// Signature derives the stable claim signature
// sha256(canonical_json(features))[:16]. It depends only on the task type and
// the structural features, so reformatting human text cannot move it, while a
// new fact or a human Hint always does. The result is 16 lowercase hex chars.
func Signature(taskType string, f Features) string {
	histogram := f.TypeHistogram
	if histogram == nil {
		// Normalize nil and empty so both hash identically.
		histogram = map[string]int{}
	}
	payload := signaturePayload{
		TaskType:         strings.TrimSpace(taskType),
		FactCount:        f.FactCount,
		IntentCount:      f.IntentCount,
		OpenIntents:      f.OpenIntents,
		ObservationCount: f.ObservationCount,
		TypeHistogram:    histogram,
		IntentClass:      f.IntentClass,
		ToolClass:        f.ToolClass,
		CommandClass:     f.CommandClass,
		ResponseClass:    f.ResponseClass,
		HintDigest:       f.HintDigest,
	}

	// encoding/json emits map keys sorted and no insignificant whitespace, so
	// this is the canonical JSON encoding. Marshaling the fixed payload cannot
	// fail; the empty-string branch is unreachable defensive code.
	data, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:signatureHexLength]
}
