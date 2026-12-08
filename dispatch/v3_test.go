package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/misc"
	"AIxVuln/safety"
)

// setV3Config writes one [misc] key and restores the previous value on cleanup.
func setV3Config(t *testing.T, key, value string) {
	t.Helper()
	previous := misc.GetConfigValueDefault("misc", key, "")
	if err := misc.SetConfigValue("misc", key, value); err != nil {
		t.Fatalf("SetConfigValue(%s): %v", key, err)
	}
	t.Cleanup(func() {
		_ = misc.SetConfigValue("misc", key, previous)
	})
}

// resetV3Config forces every v3 key to its documented off/default value so a
// test is independent of whatever this process previously persisted.
func resetV3Config(t *testing.T) {
	t.Helper()
	setV3Config(t, "decision_mode", "off")
	setV3Config(t, "jev_base_url", "")
	setV3Config(t, "jev_api_key", "")
	setV3Config(t, "jev_api_mode", "bridge")
	setV3Config(t, "jev_model", "jev-latest")
	setV3Config(t, "jev_allow_threshold", "0.9")
	setV3Config(t, "jev_review_threshold", "0.8")
	setV3Config(t, "jev_timeout_ms", "10000")
	setV3Config(t, "reflex_enabled", "false")
	setV3Config(t, "reflex_generate_threshold", "3")
	setV3Config(t, "reflex_sample_rate", "0.1")
	setV3Config(t, "guardrail_enabled", "false")
	setV3Config(t, "poc_safety_filter", "false")
	setV3Config(t, "fingerprint_router", "false")
	setV3Config(t, "engagement_mode", "validation")
}

// TestLoadV3Settings covers defaults, overrides and invalid-value fallbacks.
func TestLoadV3Settings(t *testing.T) {
	resetV3Config(t)

	defaults := LoadV3Settings()
	if defaults.DecisionMode != "off" || defaults.ReflexEnabled || defaults.GuardrailEnabled || defaults.FingerprintRouter {
		t.Fatalf("defaults = %+v, want every capability off", defaults)
	}
	if defaults.AllowThreshold != 0.9 || defaults.ReviewThreshold != 0.8 {
		t.Fatalf("thresholds = %v/%v, want 0.9/0.8", defaults.AllowThreshold, defaults.ReviewThreshold)
	}
	if defaults.JEVTimeoutMS != v3DefaultJevTimeoutMS {
		t.Fatalf("jev_timeout_ms = %d, want %d", defaults.JEVTimeoutMS, v3DefaultJevTimeoutMS)
	}
	if defaults.JEVAPIMode != "bridge" || defaults.JEVModel != "jev-latest" {
		t.Fatalf("jev api defaults = %q/%q, want bridge/jev-latest", defaults.JEVAPIMode, defaults.JEVModel)
	}
	if defaults.GenerateThreshold != 3 || defaults.SampleRate != 0.1 || defaults.EngagementMode != "validation" {
		t.Fatalf("reserved defaults = %+v", defaults)
	}

	setV3Config(t, "decision_mode", "remote")
	setV3Config(t, "jev_base_url", "http://jev.test")
	setV3Config(t, "jev_api_key", "k")
	setV3Config(t, "jev_api_mode", "systemone")
	setV3Config(t, "jev_model", "jev-preview")
	setV3Config(t, "jev_allow_threshold", "0.95")
	setV3Config(t, "jev_review_threshold", "0.85")
	setV3Config(t, "jev_timeout_ms", "12000")
	setV3Config(t, "reflex_enabled", "true")
	setV3Config(t, "guardrail_enabled", "true")
	setV3Config(t, "fingerprint_router", "true")

	overrides := LoadV3Settings()
	if overrides.DecisionMode != "remote" || overrides.JEVBaseURL != "http://jev.test" || overrides.JEVAPIKey != "k" {
		t.Fatalf("overrides = %+v", overrides)
	}
	if overrides.AllowThreshold != 0.95 || overrides.ReviewThreshold != 0.85 {
		t.Fatalf("thresholds = %v/%v", overrides.AllowThreshold, overrides.ReviewThreshold)
	}
	if overrides.JEVTimeoutMS != 12000 {
		t.Fatalf("jev_timeout_ms = %d, want 12000", overrides.JEVTimeoutMS)
	}
	if overrides.JEVAPIMode != "systemone" || overrides.JEVModel != "jev-preview" {
		t.Fatalf("jev api = %q/%q, want systemone/jev-preview", overrides.JEVAPIMode, overrides.JEVModel)
	}
	if !overrides.ReflexEnabled || !overrides.GuardrailEnabled || !overrides.FingerprintRouter {
		t.Fatalf("flags = %+v, want all on", overrides)
	}

	setV3Config(t, "decision_mode", "bogus")
	setV3Config(t, "jev_allow_threshold", "not-a-number")
	setV3Config(t, "jev_review_threshold", "not-a-number")
	setV3Config(t, "jev_timeout_ms", "0")
	setV3Config(t, "reflex_enabled", "maybe")
	setV3Config(t, "reflex_generate_threshold", "x")
	setV3Config(t, "reflex_sample_rate", "y")
	setV3Config(t, "jev_api_mode", "bogus")

	invalid := LoadV3Settings()
	if invalid.DecisionMode != "off" {
		t.Fatalf("decision_mode = %q, want off for an unknown value", invalid.DecisionMode)
	}
	if invalid.AllowThreshold != 0.9 || invalid.ReviewThreshold != 0.8 {
		t.Fatalf("invalid thresholds = %v/%v, want the defaults", invalid.AllowThreshold, invalid.ReviewThreshold)
	}
	if invalid.JEVTimeoutMS != v3DefaultJevTimeoutMS {
		t.Fatalf("invalid jev_timeout_ms = %d, want %d", invalid.JEVTimeoutMS, v3DefaultJevTimeoutMS)
	}
	if invalid.ReflexEnabled {
		t.Fatal("invalid bool must fall back to false")
	}
	if invalid.JEVAPIMode != "bridge" {
		t.Fatalf("jev_api_mode = %q, want bridge for an unknown value", invalid.JEVAPIMode)
	}
	if invalid.GenerateThreshold != 3 || invalid.SampleRate != 0.1 {
		t.Fatalf("invalid reserved = %+v, want defaults", invalid)
	}
}

// TestComposeV3SetsJevTimeout pins that a remote decider composed from config
// without an injected client gets the configured timeout instead of the
// 1-second test default, which no real model judge can meet.
func TestComposeV3SetsJevTimeout(t *testing.T) {
	resetV3Config(t)
	setV3Config(t, "decision_mode", "remote")
	setV3Config(t, "jev_base_url", "http://jev.test")
	setV3Config(t, "jev_timeout_ms", "12000")

	components, err := ComposeV3(LoadV3Settings(), V3Deps{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("ComposeV3: %v", err)
	}
	t.Cleanup(func() { _ = components.Close() })

	remote, ok := components.Decider.(decision.RemoteDecider)
	if !ok {
		t.Fatalf("decider = %T, want decision.RemoteDecider", components.Decider)
	}
	jev, ok := remote.Client.(*decision.JevClient)
	if !ok {
		t.Fatalf("client = %T, want *decision.JevClient", remote.Client)
	}
	if jev.HTTP == nil {
		t.Fatal("remote client HTTP is nil; the 1s test default would time out a real judge")
	}
	if jev.HTTP.Timeout != 12*time.Second {
		t.Fatalf("timeout = %v, want 12s", jev.HTTP.Timeout)
	}
}

// TestComposeV3SystemOneBackend pins that jev_api_mode=systemone selects the
// official /v1/systemone client and guardrail, with the configured model.
func TestComposeV3SystemOneBackend(t *testing.T) {
	resetV3Config(t)
	setV3Config(t, "decision_mode", "remote")
	setV3Config(t, "jev_base_url", "https://api.typesafe.ai")
	setV3Config(t, "jev_api_key", "k")
	setV3Config(t, "jev_api_mode", "systemone")
	setV3Config(t, "jev_model", "jev-preview")
	setV3Config(t, "guardrail_enabled", "true")

	components, err := ComposeV3(LoadV3Settings(), V3Deps{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("ComposeV3: %v", err)
	}
	t.Cleanup(func() { _ = components.Close() })

	remote, ok := components.Decider.(decision.RemoteDecider)
	if !ok {
		t.Fatalf("decider = %T, want decision.RemoteDecider", components.Decider)
	}
	client, ok := remote.Client.(*decision.SystemOneClient)
	if !ok {
		t.Fatalf("client = %T, want *decision.SystemOneClient", remote.Client)
	}
	if client.BaseURL != "https://api.typesafe.ai" || client.APIKey != "k" || client.Model != "jev-preview" {
		t.Fatalf("client = %+v", client)
	}
	if client.HTTP == nil || client.HTTP.Timeout != 10*time.Second {
		t.Fatalf("client HTTP = %+v, want a 10s configured timeout", client.HTTP)
	}
	if _, ok := components.Guardrail.(*safety.SystemOneGuardrail); !ok {
		t.Fatalf("guardrail = %T, want *safety.SystemOneGuardrail", components.Guardrail)
	}
}

// TestComposeV3FromConfig drives the real config path: misc keys -> settings ->
// ComposeV3 -> Apply, with offline fakes.
func TestComposeV3FromConfig(t *testing.T) {
	resetV3Config(t)
	ctx := context.Background()
	deps := V3Deps{
		DataDir: t.TempDir(),
		Exec: func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
			return "", "", 0, nil
		},
		Resolve: func(context.Context, string) (string, error) { return "container-1", nil },
		HTTP:    &http.Client{Timeout: time.Second},
	}

	t.Run("all off", func(t *testing.T) {
		components, err := ComposeV3(LoadV3Settings(), deps)
		if err != nil {
			t.Fatalf("ComposeV3: %v", err)
		}
		if components != nil {
			t.Fatalf("components = %+v, want nil when everything is off", components)
		}
	})

	t.Run("remote", func(t *testing.T) {
		setV3Config(t, "decision_mode", "remote")
		setV3Config(t, "jev_base_url", "http://jev.test")
		setV3Config(t, "reflex_enabled", "true")
		setV3Config(t, "guardrail_enabled", "true")
		setV3Config(t, "fingerprint_router", "true")
		setV3Config(t, "jev_allow_threshold", "0.91")
		setV3Config(t, "jev_review_threshold", "0.81")

		components, err := ComposeV3(LoadV3Settings(), deps)
		if err != nil {
			t.Fatalf("ComposeV3: %v", err)
		}
		t.Cleanup(func() { _ = components.Close() })

		if components.ClaimStore == nil || components.ReflexStore == nil {
			t.Fatalf("stores = claim:%v reflex:%v, want both open", components.ClaimStore, components.ReflexStore)
		}
		if components.Runner == nil {
			t.Fatal("reflex runner is nil")
		}
		if components.Runner.LookupBuiltin == nil || components.Runner.SelectBuiltin == nil {
			t.Fatal("runner builtin hooks are not wired")
		}
		if components.Router == nil || components.Runner.Router != components.Router {
			t.Fatal("fingerprint router is not wired onto the runner")
		}
		if components.Guardrail == nil || components.Auditor == nil {
			t.Fatal("guardrail/auditor is not wired")
		}
		if _, ok := components.Decider.(decision.RemoteDecider); !ok {
			t.Fatalf("decider = %T, want decision.RemoteDecider", components.Decider)
		}
		if components.Policy.AllowThreshold != 0.91 || components.Policy.ReviewThreshold != 0.81 {
			t.Fatalf("policy = %+v", components.Policy)
		}
		if _, err := components.ReflexStore.Get(ctx, "builtin:http_probe"); err != nil {
			t.Fatalf("builtin not seeded: %v", err)
		}
		var opts LaneOptions
		components.Apply(&opts)
		if opts.Config.Decider == nil || opts.Config.ClaimStore == nil || opts.Config.Guardrail == nil {
			t.Fatalf("Apply did not set config: %+v", opts.Config)
		}
		if opts.Reflex != components.Runner {
			t.Fatal("Apply did not set LaneOptions.Reflex")
		}
	})

	t.Run("remote without url", func(t *testing.T) {
		setV3Config(t, "decision_mode", "remote")
		setV3Config(t, "jev_base_url", "")
		if _, err := ComposeV3(LoadV3Settings(), deps); err == nil {
			t.Fatal("ComposeV3 accepted remote mode without jev_base_url")
		}
	})

	t.Run("reflex without exec", func(t *testing.T) {
		resetV3Config(t)
		setV3Config(t, "reflex_enabled", "true")
		_, err := ComposeV3(LoadV3Settings(), V3Deps{DataDir: t.TempDir()})
		if err == nil {
			t.Fatal("ComposeV3 accepted reflex without an exec primitive")
		}
	})
}

// countingDriver records whether the LLM/worker explore path ran.
type e2eCountingDriver struct {
	*fakeDriver
	executes int
}

func (d *e2eCountingDriver) Execute(context.Context, worker.Task) (worker.Result, error) {
	d.executes++
	return worker.Result{Accepted: true}, nil
}

// TestV3ConfigEndToEndReflexHit is the reviewer's recommendation #9: the real
// config path (misc keys -> LoadV3Settings -> ComposeV3 -> Apply -> StartLane ->
// Executor.tryReflex) produces one builtin reflex hit against an httptest JEV,
// with zero LLM calls and recorded token savings.
func TestV3ConfigEndToEndReflexHit(t *testing.T) {
	resetV3Config(t)

	var (
		judgeMu    sync.Mutex
		judgeCalls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		judgeMu.Lock()
		judgeCalls++
		judgeMu.Unlock()
		var payload struct {
			Questions []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"questions"`
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &payload); err != nil || len(payload.Questions) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		q := payload.Questions[0]
		answer := map[string]any{"id": q.ID, "confidence": 0.99}
		switch q.Type {
		case "score":
			answer["score"] = 0.95
		case "noul":
			answer["bool"] = true
		default:
			answer["choice"] = "allow"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{answer}})
	}))
	defer server.Close()

	setV3Config(t, "decision_mode", "remote")
	setV3Config(t, "reflex_enabled", "true")
	setV3Config(t, "jev_base_url", server.URL)
	setV3Config(t, "jev_api_key", "x")
	setV3Config(t, "guardrail_enabled", "false")
	setV3Config(t, "fingerprint_router", "false")

	var (
		execMu   sync.Mutex
		commands []string
	)
	const httpResponse = "HTTP/1.1 200 OK\r\nServer: nginx/1.25.3\r\n\r\nok"
	deps := V3Deps{
		DataDir: t.TempDir(),
		Exec: func(_ context.Context, containerID, command, _ string, _ time.Duration) (string, string, int, error) {
			if containerID != "container-1" {
				return "", "", -1, fmt.Errorf("exec got container %q, want the resolved container", containerID)
			}
			execMu.Lock()
			commands = append(commands, command)
			execMu.Unlock()
			return httpResponse, "", 0, nil
		},
		Resolve: func(context.Context, string) (string, error) { return "container-1", nil },
		HTTP:    server.Client(),
		Logf:    t.Logf,
	}

	v3, err := ComposeV3(LoadV3Settings(), deps)
	if err != nil {
		t.Fatalf("ComposeV3: %v", err)
	}
	if v3 == nil {
		t.Fatal("ComposeV3 returned nil with v3 enabled")
	}
	defer func() { _ = v3.Close() }()

	driver := &e2eCountingDriver{fakeDriver: newFakeDriver("agent", worker.TaskExplore)}
	sandbox := &countingRuntime{}
	opts := LaneOptions{
		GraphDBPath:  filepath.Join(t.TempDir(), "graph.db"),
		RuleBasePath: filepath.Join(t.TempDir(), "rules.db"),
		Drivers:      []worker.Driver{driver},
		Runtime:      sandbox,
	}
	v3.Apply(&opts)
	d, err := StartLane(context.Background(), opts)
	if err != nil {
		t.Fatalf("StartLane: %v", err)
	}
	defer d.Close()

	ctx := context.Background()
	project, err := d.store.CreateProject(ctx, graph.Project{
		ID:     "p-e2e",
		Title:  "v3 e2e",
		Origin: "/tmp/patch.diff",
		Goal:   "verify",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	const content = "探测 http://127.0.0.1:8080/ 的状态码"
	intent, err := d.store.DeclareIntent(ctx, project.ID, graph.Node{
		Type:    "gap",
		Content: content,
		From:    []string{"origin"},
		Creator: "reason",
	})
	if err != nil {
		t.Fatalf("DeclareIntent: %v", err)
	}

	stats := graphStats{
		FactCount:       2,
		HintCount:       0,
		OrdinaryIntents: 1,
		OpenIntents:     1,
		OpenIntentsList: []openIntent{{ID: intent.ID, Type: "gap", Content: content}},
	}
	dec := Decision{
		ProjectID: project.ID,
		TaskType:  worker.TaskExplore,
		IntentID:  intent.ID,
		stats:     stats,
	}

	executor := d.currentExecutor()
	if executor == nil {
		t.Fatal("lane has no executor")
	}
	if hit := executor.tryReflex(ctx, dec, project); !hit {
		t.Fatal("tryReflex fell through; the HTTP builtin did not run")
	}

	execMu.Lock()
	gotCommands := append([]string(nil), commands...)
	execMu.Unlock()
	if len(gotCommands) != 1 || !strings.Contains(gotCommands[0], "curl") {
		t.Fatalf("sandbox commands = %v, want exactly one curl probe", gotCommands)
	}

	if driver.executes != 0 {
		t.Fatalf("LLM driver executed %d times, want 0", driver.executes)
	}
	if sandbox.calls != 0 {
		t.Fatalf("lane sandbox runtime ran %d commands, want 0 (reflex used the exec primitive)", sandbox.calls)
	}

	judgeMu.Lock()
	calls := judgeCalls
	judgeMu.Unlock()
	if calls < 2 {
		t.Fatalf("JEV calls = %d, want the binding and completion judgements", calls)
	}

	node, err := d.store.GetNode(ctx, project.ID, intent.ID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if node.To == nil {
		t.Fatal("the reflex did not conclude the intent with an observation")
	}

	runs, err := v3.ReflexStore.ListRuns(ctx, "builtin:http_probe")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	saved := int64(0)
	found := false
	for _, run := range runs {
		if run.Success {
			found = true
			saved = run.TokensSaved
		}
	}
	if !found {
		t.Fatalf("runs = %+v, want a successful builtin run", runs)
	}
	if saved <= 0 {
		t.Fatalf("tokens_saved = %d, want > 0", saved)
	}
}
