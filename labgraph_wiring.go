package main

import (
	"AIxVuln/dispatch"
	"AIxVuln/graph"
	"AIxVuln/labgraph"
	"AIxVuln/safety"
)

// configureLabGraph connects the legacy lab pipeline to the running graph lane.
// The store is always shared with the dispatcher so both lanes write to one
// provenance graph. v3 safety components are wired only when composed and
// enabled; a nil store disables the bridge.
func configureLabGraph(store *graph.Store, v3 *dispatch.V3Components) {
	if store == nil {
		labgraph.Reset()
		return
	}
	cfg := labgraph.Config{Client: store}
	if v3 != nil {
		if v3.Guardrail != nil {
			cfg.Checker = &safety.Checker{Guardrail: v3.Guardrail, Auditor: v3.Auditor}
		}
		if v3.POCGate != nil {
			cfg.POCGate = v3.POCGate
			cfg.EngagementMode = v3.Settings.EngagementMode
		}
	}
	labgraph.Configure(cfg)
}
