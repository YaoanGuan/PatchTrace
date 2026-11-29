package dispatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"AIxVuln/decision"
	"AIxVuln/fingerprint"
	"AIxVuln/misc"
	"AIxVuln/reflex"
	"AIxVuln/reflex/builtin"
	"AIxVuln/safety"
)

// v3 flags are read from the [misc] config section. Every capability is
// independent and default-off, so an unconfigured install composes nothing and
// the lane keeps its pre-v3 behaviour.
const (
	v3Section = "misc"

	v3DefaultAllowThreshold  = 0.9
	v3DefaultReviewThreshold = 0.8
	v3DefaultGenerateThresh  = 3
	v3DefaultSampleRate      = 0.1
	v3DefaultEngagementMode  = "validation"

	v3ReflexTimeout = 60 * time.Second
)

// V3Settings is the parsed, validated form of the v3 config keys.
type V3Settings struct {
	DecisionMode      string // off | remote | heuristic
	JEVBaseURL        string
	JEVAPIKey         string
	AllowThreshold    float64 // default 0.9
	ReviewThreshold   float64 // default 0.8
	ReflexEnabled     bool
	GenerateThreshold int     // reserved (section K)
	SampleRate        float64 // reserved (section K)
	GuardrailEnabled  bool
	POCSafetyFilter   bool // reserved (section K)
	FingerprintRouter bool
	EngagementMode    string // reserved (section K)
}

// enabled reports whether any v3 capability is switched on. When false the lane
// must behave exactly as before v3.
func (s V3Settings) enabled() bool {
	return s.DecisionMode != "off" || s.ReflexEnabled || s.GuardrailEnabled || s.FingerprintRouter
}

// LoadV3Settings reads and validates the v3 keys. It is pure: it never writes
// config. An invalid value falls back to the documented default with a warning;
// an unknown decision_mode is treated as off.
func LoadV3Settings() V3Settings {
	settings := V3Settings{
		DecisionMode:      normalizeDecisionMode(getV3("decision_mode", "off")),
		JEVBaseURL:        strings.TrimSpace(getV3("jev_base_url", "")),
		JEVAPIKey:         strings.TrimSpace(getV3("jev_api_key", "")),
		AllowThreshold:    getV3Float("jev_allow_threshold", v3DefaultAllowThreshold),
		ReviewThreshold:   getV3Float("jev_review_threshold", v3DefaultReviewThreshold),
		ReflexEnabled:     getV3Bool("reflex_enabled", false),
		GenerateThreshold: getV3Int("reflex_generate_threshold", v3DefaultGenerateThresh),
		SampleRate:        getV3Float("reflex_sample_rate", v3DefaultSampleRate),
		GuardrailEnabled:  getV3Bool("guardrail_enabled", false),
		POCSafetyFilter:   getV3Bool("poc_safety_filter", false),
		FingerprintRouter: getV3Bool("fingerprint_router", false),
		EngagementMode:    strings.TrimSpace(getV3("engagement_mode", v3DefaultEngagementMode)),
	}
	if settings.AllowThreshold <= 0 {
		settings.AllowThreshold = v3DefaultAllowThreshold
	}
	if settings.ReviewThreshold <= 0 {
		settings.ReviewThreshold = v3DefaultReviewThreshold
	}
	return settings
}

func getV3(key, fallback string) string {
	return misc.GetConfigValueDefault(v3Section, key, fallback)
}

func normalizeDecisionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "remote":
		return "remote"
	case "heuristic":
		return "heuristic"
	case "", "off":
		return "off"
	default:
		v3Warn("unknown decision_mode %q; treating as off", raw)
		return "off"
	}
}

func getV3Float(key string, fallback float64) float64 {
	raw := strings.TrimSpace(getV3(key, ""))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		v3Warn("invalid %s=%q; using %v", key, raw, fallback)
		return fallback
	}
	return value
}

func getV3Int(key string, fallback int) int {
	raw := strings.TrimSpace(getV3(key, ""))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		v3Warn("invalid %s=%q; using %d", key, raw, fallback)
		return fallback
	}
	return value
}

func getV3Bool(key string, fallback bool) bool {
	raw := strings.TrimSpace(getV3(key, ""))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		v3Warn("invalid %s=%q; using %t", key, raw, fallback)
		return fallback
	}
	return value
}

func v3Warn(format string, args ...any) {
	misc.Warn("dispatch", "v3 config: "+fmt.Sprintf(format, args...), nil)
}

// V3Deps are the process-level seams the composition needs. Every one that
// touches the outside world is injectable so composition stays offline-testable.
type V3Deps struct {
	DataDir  string
	Exec     reflex.ExecFunc
	Resolve  func(ctx context.Context, projectID string) (string, error)
	Complete func(ctx context.Context, prompt string) (string, error)
	HTTP     *http.Client
	Logf     func(format string, args ...any)
}

// V3Components is one composed v3 stack. It is owned by the caller (main's
// graph lane) and released through Close after the dispatcher stops.
type V3Components struct {
	Settings    V3Settings
	Runner      *ReflexRunner
	Router      *fingerprint.KeywordRouter
	ClaimStore  *decision.SQLiteClaimStore
	ReflexStore *reflex.Store

	// Decider, Policy, Guardrail and Auditor are applied to LaneOptions.Config.
	Decider   decision.Decider
	Policy    decision.Policy
	Guardrail safety.Guardrail
	Auditor   safety.Auditor
}

// ComposeV3 builds the configured v3 stack. It returns (nil, nil) when nothing
// is enabled, so the caller can treat that as the normal default-off path.
func ComposeV3(s V3Settings, deps V3Deps) (*V3Components, error) {
	if !s.enabled() {
		return nil, nil
	}

	dataDir := strings.TrimSpace(deps.DataDir)
	if dataDir == "" {
		dataDir = misc.GetDataDir()
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("dispatch: v3 composition requires a data directory")
	}
	dbPath := filepath.Join(dataDir, "reflex.db")

	// The claim audit store and the reflex store intentionally share one SQLite
	// file (spec §6); each opens its own connection with WAL.
	claimStore, err := decision.OpenClaimStore(dbPath)
	if err != nil {
		return nil, fmt.Errorf("dispatch: open v3 claim store: %w", err)
	}
	components := &V3Components{
		Settings:   s,
		ClaimStore: claimStore,
		Policy: decision.Policy{
			AllowThreshold:  s.AllowThreshold,
			ReviewThreshold: s.ReviewThreshold,
		},
	}
	cleanup := func(cause error) (*V3Components, error) {
		_ = components.Close()
		return nil, cause
	}

	switch s.DecisionMode {
	case "remote":
		if s.JEVBaseURL == "" {
			return cleanup(errors.New("dispatch: remote decision mode requires jev_base_url"))
		}
		components.Decider = decision.RemoteDecider{Client: &decision.JevClient{
			BaseURL: s.JEVBaseURL,
			APIKey:  s.JEVAPIKey,
			HTTP:    deps.HTTP,
		}}
	case "heuristic":
		components.Decider = decision.HeuristicDecider{}
	case "off":
		// No decider: the planner keeps its pure rules.
	}

	if s.FingerprintRouter {
		components.Router = fingerprint.NewDefaultRouter()
	}

	if s.ReflexEnabled {
		if deps.Exec == nil || deps.Resolve == nil {
			return cleanup(errors.New("dispatch: reflex requires an exec primitive and a container resolver"))
		}
		store, err := reflex.OpenStore(dbPath)
		if err != nil {
			return cleanup(fmt.Errorf("dispatch: open v3 reflex store: %w", err))
		}
		components.ReflexStore = store
		if err := builtin.Seed(context.Background(), store); err != nil {
			return cleanup(fmt.Errorf("dispatch: seed builtin reflexes: %w", err))
		}

		// reflex.Runtime.Exec receives the project id, but the underlying exec
		// primitive expects a container id. Resolve the container once per call so
		// the production wiring cannot exec into a container named by project id.
		exec := deps.Exec
		resolve := deps.Resolve
		containerExec := func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			containerID, err := resolve(ctx, projectID)
			if err != nil {
				return "", "", -1, fmt.Errorf("resolve sandbox for project %s: %w", projectID, err)
			}
			return exec(ctx, containerID, command, workdir, timeout)
		}
		components.Runner = &ReflexRunner{
			Runtime:   &reflex.Runtime{Exec: containerExec, DefaultTimeout: v3ReflexTimeout},
			Matcher:   reflex.NewMatcher(store),
			SandboxID: deps.Resolve,
			LookupBuiltin: func(ctx context.Context, name string) (*reflex.Reflex, error) {
				return store.Get(ctx, "builtin:"+name)
			},
			SelectBuiltin: defaultBuiltinSelector,
			Router:        components.Router,
		}
	}

	if s.GuardrailEnabled {
		if s.JEVBaseURL == "" {
			return cleanup(errors.New("dispatch: guardrail requires jev_base_url"))
		}
		guardrail := safety.NewRemoteGuardrail(s.JEVBaseURL)
		if deps.HTTP != nil {
			guardrail.Client = deps.HTTP
		}
		components.Guardrail = guardrail
		components.Auditor = logAuditor{}
	}

	return components, nil
}

// Apply wires the composed components onto the lane. It never clears a caller
// supplied value the composition did not set.
func (c *V3Components) Apply(opts *LaneOptions) {
	if c == nil || opts == nil {
		return
	}
	if c.Decider != nil {
		opts.Config.Decider = c.Decider
	}
	if c.ClaimStore != nil {
		opts.Config.ClaimStore = c.ClaimStore
	}
	opts.Config.Policy = c.Policy
	if c.Guardrail != nil {
		opts.Config.Guardrail = c.Guardrail
	}
	if c.Auditor != nil {
		opts.Config.Auditor = c.Auditor
	}
	if c.Runner != nil {
		opts.Reflex = c.Runner
	}
}

// Close releases both SQLite connections. It is safe on a nil receiver and safe
// to call twice.
func (c *V3Components) Close() error {
	if c == nil {
		return nil
	}
	var errs []error
	if c.ReflexStore != nil {
		if err := c.ReflexStore.Close(); err != nil {
			errs = append(errs, err)
		}
		c.ReflexStore = nil
	}
	if c.ClaimStore != nil {
		if err := c.ClaimStore.Close(); err != nil {
			errs = append(errs, err)
		}
		c.ClaimStore = nil
	}
	return errors.Join(errs...)
}

// logAuditor records each guardrail decision as one structured log line. It adds
// no storage: the graph lane's audit trail is the log stream.
type logAuditor struct{}

func (logAuditor) Record(_ context.Context, e safety.Entry) error {
	misc.Info("guardrail", fmt.Sprintf("class=%s outcome=%s override=%t confidence=%.3f command=%q reason=%q",
		e.Class, e.Outcome, e.Override, e.Confidence, commandLogSummary(e.Command), e.Reason), nil)
	return nil
}

// commandLogSummary bounds the command echoed into the audit log.
func commandLogSummary(command string) string {
	return truncateReflexText(command, reflexSummaryRunes)
}
