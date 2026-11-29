// Package builtin ships the deterministic penetration reflexes that are
// available before any learned reflex exists. Each .js file is an ordinary
// reflex program run by reflex.Runtime: it validates its own arguments,
// performs at most one bounded execute() call, and reports an objective fact.
//
// The builtins are seeded into the reflex store with a fixed named-program
// signature. That signature is not derived from a decision; T8/T12 choose a
// builtin by name (http_probe, evidence_collect, stop_on_marker,
// fingerprint_lookup) and load it by signature.
package builtin

import (
	"context"
	"embed"
	"fmt"

	"AIxVuln/reflex"
)

//go:embed *.js
var sources embed.FS

// Signature values are fixed named-program keys, one per builtin. They are not
// decision-derived: the v1 suffix lets a future incompatible rewrite be seeded
// alongside the current program instead of silently replacing it.
const (
	HTTPProbeSignature         = "builtin:http_probe:v1"
	EvidenceCollectSignature   = "builtin:evidence_collect:v1"
	StopOnMarkerSignature      = "builtin:stop_on_marker:v1"
	FingerprintLookupSignature = "builtin:fingerprint_lookup:v1"
)

// ArgsSchema documents the (target-free) argument shape each program accepts.
// The scripts still validate at runtime; the schema is advisory metadata for
// the decision layer.
const (
	httpProbeArgsSchema = `{"type":"object","required":["url"],` +
		`"properties":{"url":{"type":"string"},"headers":{"type":"object"}},` +
		`"additionalProperties":false}`
	evidenceCollectArgsSchema = `{"type":"object","required":["command"],` +
		`"properties":{"command":{"type":"string"},"workdir":{"type":"string"}},` +
		`"additionalProperties":false}`
	stopOnMarkerArgsSchema = `{"type":"object","required":["command","marker"],` +
		`"properties":{"command":{"type":"string"},"marker":{"type":"string"},` +
		`"url":{"type":"string"}},` +
		`"additionalProperties":false}`
	fingerprintLookupArgsSchema = `{"type":"object","required":["url"],` +
		`"properties":{"url":{"type":"string"}},` +
		`"additionalProperties":false}`
)

// Builtin is one embedded reflex program before it is written to the store.
type Builtin struct {
	ID         string
	Name       string
	Signature  string
	Version    int
	Entry      string
	ArgsSchema string
	Status     string
	Source     string
}

// builtinLanguage is the runtime language recorded for every embedded program.
const builtinLanguage = "javascript"

// catalog is the ordered, immutable set of builtins. The order is part of the
// package contract: All returns http_probe, evidence_collect, stop_on_marker,
// fingerprint_lookup.
var catalog = []Builtin{
	{
		ID:         "builtin:http_probe",
		Name:       "http_probe",
		Signature:  HTTPProbeSignature,
		Version:    1,
		Entry:      "run",
		ArgsSchema: httpProbeArgsSchema,
		Status:     "active",
		Source:     mustSource("http_probe.js"),
	},
	{
		ID:         "builtin:evidence_collect",
		Name:       "evidence_collect",
		Signature:  EvidenceCollectSignature,
		Version:    1,
		Entry:      "run",
		ArgsSchema: evidenceCollectArgsSchema,
		Status:     "active",
		Source:     mustSource("evidence_collect.js"),
	},
	{
		ID:         "builtin:stop_on_marker",
		Name:       "stop_on_marker",
		Signature:  StopOnMarkerSignature,
		Version:    1,
		Entry:      "run",
		ArgsSchema: stopOnMarkerArgsSchema,
		Status:     "active",
		Source:     mustSource("stop_on_marker.js"),
	},
	{
		ID:         "builtin:fingerprint_lookup",
		Name:       "fingerprint_lookup",
		Signature:  FingerprintLookupSignature,
		Version:    1,
		Entry:      "run",
		ArgsSchema: fingerprintLookupArgsSchema,
		Status:     "active",
		Source:     mustSource("fingerprint_lookup.js"),
	},
}

// mustSource reads an embedded program. The file set is fixed at build time, so
// a missing file is a programming error and panicking at init is appropriate.
func mustSource(name string) string {
	data, err := sources.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("builtin: read embedded %q: %v", name, err))
	}
	return string(data)
}

// All returns a copy of the builtin catalog in stable order: http_probe,
// evidence_collect, stop_on_marker, fingerprint_lookup.
func All() []Builtin {
	out := make([]Builtin, len(catalog))
	copy(out, catalog)
	return out
}

// ByName returns the builtin with the given name. Programs are addressed by
// name, not by the versioned signature.
func ByName(name string) (Builtin, bool) {
	for _, b := range catalog {
		if b.Name == name {
			return b, true
		}
	}
	return Builtin{}, false
}

// Seed writes every builtin to store with Version=1 and Status=active. It is
// idempotent: reflex.Store.Save upserts by ID, so repeated calls converge on the
// embedded source without duplicating rows.
func Seed(ctx context.Context, store *reflex.Store) error {
	if store == nil {
		return fmt.Errorf("%w: reflex store is required", reflex.ErrInvalid)
	}
	for _, b := range catalog {
		r := reflex.Reflex{
			ID:         b.ID,
			Name:       b.Name,
			Signature:  b.Signature,
			Language:   builtinLanguage,
			Entry:      b.Entry,
			ArgsSchema: b.ArgsSchema,
			Source:     b.Source,
			Version:    b.Version,
			Status:     b.Status,
			// Builtins are trusted deterministic programs, so they start fully
			// confident. Learned reflexes start lower and earn confidence from
			// outcomes.
			Confidence: 1.0,
		}
		if err := store.Save(ctx, r); err != nil {
			return fmt.Errorf("builtin: seed %s: %w", b.Name, err)
		}
	}
	return nil
}
