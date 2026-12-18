package harness_test

import (
	"testing"

	"AIxVuln/dispatch"
	"AIxVuln/misc"
)

// TestHarnessConfigDefaults verifies that the Harness keys are declared in the
// config defaults and load as default-off with the documented turn budgets.
func TestHarnessConfigDefaults(t *testing.T) {
	t.Setenv("AIXVULN_DATA_DIR", t.TempDir())

	settings := dispatch.LoadHarnessSettings()
	if settings.Enabled || settings.DriverEnabled || settings.SkillsEnabled ||
		settings.CompactionEnabled || settings.BackgroundEnabled ||
		settings.WorkflowEnabled || settings.GoalLoopEnabled {
		t.Fatalf("default HarnessSettings = %+v, want every mechanism off", settings)
	}
	if settings.MaxTurns != 12 || settings.MaxStopBlocks != 3 {
		t.Fatalf("default budgets = turns %d stop-blocks %d, want 12/3", settings.MaxTurns, settings.MaxStopBlocks)
	}
	if len(settings.Warnings) != 0 {
		t.Fatalf("unexpected default warnings: %v", settings.Warnings)
	}

	wantDefaults := map[string]string{
		"harness_enabled":            "false",
		"harness_driver_enabled":     "false",
		"harness_skills_enabled":     "false",
		"harness_compaction_enabled": "false",
		"harness_background_enabled": "false",
		"harness_workflow_enabled":   "false",
		"harness_goal_loop_enabled":  "false",
		"harness_max_turns":          "12",
		"harness_max_stop_blocks":    "3",
	}
	for key, want := range wantDefaults {
		if got := misc.GetConfigValueDefault("misc", key, "MISSING"); got != want {
			t.Errorf("config default %s = %q, want %q", key, got, want)
		}
	}
}
