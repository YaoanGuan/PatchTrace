package misc

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// configDB is the singleton SQLite database for configuration.
var (
	configDB   *sql.DB
	configOnce sync.Once
)

// configDefault defines a single default config entry.
type configDefault struct {
	Section  string
	Key      string
	Value    string
	Required bool   // if true, value must be set by user (empty default)
	Label    string // user-friendly display name (used in error messages)
}

// allDefaults lists every known config key with its default value.
// Required entries have empty Value and Required=true — the system will
// insert them with empty value on first run so the user knows to fill them.
var allDefaults = []configDefault{
	// [misc]
	{Section: "misc", Key: "MessageMaximum", Value: "10240"},
	{Section: "misc", Key: "MaxTryCount", Value: "5"},
	{Section: "misc", Key: "PROJECT_TASK_MAX_CONCURRENCY", Value: "2"},
	{Section: "misc", Key: "DATA_DIR", Value: "./data"},
	{Section: "misc", Key: "FeiShuAPI", Value: ""},
	{Section: "misc", Key: "DEBUG", Value: "false"},
	{Section: "misc", Key: "AGENT_TOOLS_BASE_URL", Value: ""},
	{Section: "misc", Key: "AUTO_MODE", Value: "off"},
	{Section: "misc", Key: "EMPTY_PROJECT_SKIP_OVERVIEW", Value: "false"},
	// graph_lane_enabled gates the optional Cairn-style graph dispatcher lane.
	// It is off by default so enabling it is an explicit opt-in.
	{Section: "misc", Key: "graph_lane_enabled", Value: "false"},
	// graph_lane_config is the dispatch.yaml path read when the lane is on.
	{Section: "misc", Key: "graph_lane_config", Value: "dispatch.yaml"},

	// v3 decision/reflex flags. Every capability is independently gated and
	// defaults off, so baseline lane behavior is unchanged unless opted in.
	// decision_mode selects the planner decision layer: off | remote | heuristic.
	{Section: "misc", Key: "decision_mode", Value: "off"},
	// jev_* configure the remote JEV judge used by the remote decision mode.
	{Section: "misc", Key: "jev_base_url", Value: ""},
	{Section: "misc", Key: "jev_api_key", Value: ""},
	// jev_api_mode selects the wire contract: bridge (local /v1/judge) or
	// systemone (official TypeSafe /v1/systemone). jev_model names the official
	// model; the bridge ignores it.
	{Section: "misc", Key: "jev_api_mode", Value: "bridge"},
	{Section: "misc", Key: "jev_model", Value: "jev-latest"},
	{Section: "misc", Key: "jev_allow_threshold", Value: "0.9"},
	{Section: "misc", Key: "jev_review_threshold", Value: "0.8"},
	// jev_timeout_ms bounds one remote judge call. The client's built-in 1s
	// default fits httptest fakes; a real model judge needs several seconds.
	{Section: "misc", Key: "jev_timeout_ms", Value: "10000"},
	// reflex_enabled gates the learned-shortcut closed loop.
	{Section: "misc", Key: "reflex_enabled", Value: "false"},
	// reflex_generate_threshold / reflex_sample_rate：已定义；车道接线待 T15/T0。
	// 车道尚未调用 reflex.Generator/reflexopt.Optimizer；保留键以免未来启用时迁移。
	{Section: "misc", Key: "reflex_generate_threshold", Value: "3"},
	{Section: "misc", Key: "reflex_sample_rate", Value: "0.1"},
	// Remaining v3 safety/routing flags.
	{Section: "misc", Key: "guardrail_enabled", Value: "false"},
	// poc_safety_filter / engagement_mode：已定义；车道接线待 T15/T0。
	// 图车道没有 POC 制品执行路径，safety.POCGate 暂无调用点。
	{Section: "misc", Key: "poc_safety_filter", Value: "false"},
	{Section: "misc", Key: "fingerprint_router", Value: "false"},
	{Section: "misc", Key: "engagement_mode", Value: "validation"},

	// C3 Harness flags. Every mechanism is opt-in and defaults off, so the
	// legacy graph lane keeps its native driver and behavior unless enabled.
	{Section: "misc", Key: "harness_enabled", Value: "false"},
	{Section: "misc", Key: "harness_driver_enabled", Value: "false"},
	{Section: "misc", Key: "harness_skills_enabled", Value: "false"},
	{Section: "misc", Key: "harness_compaction_enabled", Value: "false"},
	{Section: "misc", Key: "harness_background_enabled", Value: "false"},
	{Section: "misc", Key: "harness_workflow_enabled", Value: "false"},
	{Section: "misc", Key: "harness_goal_loop_enabled", Value: "false"},
	{Section: "misc", Key: "harness_max_turns", Value: "12"},
	{Section: "misc", Key: "harness_max_stop_blocks", Value: "3"},

	// [skills] — local skill discovery roots
	// Empty means "use runtime defaults": ./skills and <DATA_DIR>/skills.
	{Section: "skills", Key: "SEARCH_PATHS", Value: ""},

	// [main_setting] — global LLM defaults
	{Section: "main_setting", Key: "BASE_URL", Value: "", Required: true, Label: "API 地址 (BASE_URL)"},
	{Section: "main_setting", Key: "OPENAI_API_KEY", Value: "", Required: true, Label: "API 密钥 (OPENAI_API_KEY，Claude 也复用此字段)"},
	{Section: "main_setting", Key: "MODEL", Value: "", Required: true, Label: "模型名称 (MODEL)"},
	{Section: "main_setting", Key: "MaxContext", Value: "100"},
	{Section: "main_setting", Key: "MaxRequest", Value: "5"},
	{Section: "main_setting", Key: "USER_AGENT", Value: "AIxVuln"},
	{Section: "main_setting", Key: "STREAM", Value: "false"},
	{Section: "main_setting", Key: "API_MODE", Value: "chat"},
}

// initConfigDB opens (or creates) the SQLite config database and inserts
// default rows for any key that does not yet exist.
func initConfigDB() {
	configOnce.Do(func() {
		// Determine DB path: data/AIxVuln.db
		dataDir := "./data"
		// If DATA_DIR was set via environment, honour it.
		if env := os.Getenv("AIXVULN_DATA_DIR"); env != "" {
			dataDir = env
		}
		absDir, _ := filepath.Abs(dataDir)
		if err := os.MkdirAll(absDir, 0755); err != nil {
			panic(fmt.Sprintf("cannot create data dir %s: %v", absDir, err))
		}
		dbPath := filepath.Join(absDir, "AIxVuln.db")

		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			panic(fmt.Sprintf("cannot open config db %s: %v", dbPath, err))
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)

		// Create table.
		_, err = db.Exec(`
			PRAGMA journal_mode=WAL;
			CREATE TABLE IF NOT EXISTS config (
				section TEXT NOT NULL,
				key     TEXT NOT NULL,
				value   TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (section, key)
			);
		`)
		if err != nil {
			panic(fmt.Sprintf("cannot create config table: %v", err))
		}

		// Insert defaults for keys that don't exist yet.
		stmt, err := db.Prepare(`INSERT OR IGNORE INTO config (section, key, value) VALUES (?, ?, ?)`)
		if err != nil {
			panic(fmt.Sprintf("cannot prepare default insert: %v", err))
		}
		defer stmt.Close()
		for _, d := range allDefaults {
			_, _ = stmt.Exec(d.Section, d.Key, d.Value)
		}

		configDB = db
	})
}

// CheckRequiredConfig returns a list of missing required config entries.
// Each entry is formatted as "section.key".
// Returns nil if all required config is set.
func CheckRequiredConfig() []string {
	var missing []string
	for _, d := range allDefaults {
		if !d.Required {
			continue
		}
		val := strings.TrimSpace(dbGet(d.Section, d.Key))
		if val == "" {
			if d.Label != "" {
				missing = append(missing, d.Label)
			} else {
				missing = append(missing, d.Section+"."+d.Key)
			}
		}
	}
	return missing
}

// dbGet reads a single config value from SQLite.
// Returns empty string if not found.
func dbGet(section, key string) string {
	initConfigDB()
	var value string
	err := configDB.QueryRow(`SELECT value FROM config WHERE section = ? AND key = ?`, section, key).Scan(&value)
	if err != nil {
		return ""
	}
	return value
}

// dbSet writes a single config value to SQLite.
func dbSet(section, key, value string) error {
	initConfigDB()
	_, err := configDB.Exec(`INSERT INTO config (section, key, value) VALUES (?, ?, ?)
		ON CONFLICT(section, key) DO UPDATE SET value = excluded.value`, section, key, value)
	return err
}

// dbDelete removes a single config key from SQLite.
func dbDelete(section, key string) error {
	initConfigDB()
	_, err := configDB.Exec(`DELETE FROM config WHERE section = ? AND key = ?`, section, key)
	return err
}

// dbDeleteSection removes all keys in a section from SQLite.
func dbDeleteSection(section string) error {
	initConfigDB()
	_, err := configDB.Exec(`DELETE FROM config WHERE section = ?`, section)
	return err
}

// dbGetAll returns all config as map[section]map[key]value.
func dbGetAll() map[string]map[string]string {
	initConfigDB()
	rows, err := configDB.Query(`SELECT section, key, value FROM config ORDER BY section, key`)
	if err != nil {
		return make(map[string]map[string]string)
	}
	defer rows.Close()
	result := make(map[string]map[string]string)
	for rows.Next() {
		var section, key, value string
		if err := rows.Scan(&section, &key, &value); err != nil {
			continue
		}
		if result[section] == nil {
			result[section] = make(map[string]string)
		}
		result[section][key] = value
	}
	return result
}

// dbSetAll replaces all config with the provided data.
// It deletes all existing rows and inserts the new ones, then re-inserts
// any missing defaults.
func dbSetAll(data map[string]map[string]string) error {
	initConfigDB()
	tx, err := configDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Clear all.
	if _, err := tx.Exec(`DELETE FROM config`); err != nil {
		return err
	}

	// Insert new data.
	stmt, err := tx.Prepare(`INSERT INTO config (section, key, value) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for section, kv := range data {
		for k, v := range kv {
			if _, err := stmt.Exec(section, k, v); err != nil {
				return err
			}
		}
	}

	// Re-insert defaults for any missing keys (INSERT OR IGNORE).
	stmtDef, err := tx.Prepare(`INSERT OR IGNORE INTO config (section, key, value) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtDef.Close()
	for _, d := range allDefaults {
		_, _ = stmtDef.Exec(d.Section, d.Key, d.Value)
	}

	return tx.Commit()
}
