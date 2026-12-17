package toolCalling

import (
	"context"

	"AIxVuln/labgraph"
)

// guardSandboxCommand runs a v2 sandbox tool command through the v3 fail-closed
// guardrail and POC gate when the graph lane is configured. It returns a tool
// failure JSON string when blocked and "" when the command may run.
func guardSandboxCommand(command string) string {
	if err := labgraph.GuardCommand(context.Background(), command); err != nil {
		return Fail(err.Error())
	}
	return ""
}
