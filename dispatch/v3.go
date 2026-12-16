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
	"AIxVuln/reflexopt"
	"AIxVuln/safety"
)

// v3 flags are read from the [misc] config section. Every capability is
// independent and default-off, so an unconfigured install composes nothing and
// the lane keeps its pre-v3 behaviour.
const (
	v3Section = "misc"

	v3DefaultAllowThreshold  = 0.9
	v3DefaultReviewThreshold = 0.8
	v3DefaultJevTimeoutMS    = 10000
	v3DefaultJEVAPIMode      = "bridge"
	v3DefaultJEVModel        = "jev-latest"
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
	JEVAPIMode        string  // bridge | systemone
	JEVModel          string  // official System One model name
	JEVTimeoutMS      int     // default 10000; a real model judge exceeds the client's 1s test default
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
	return s.DecisionMode != "off" || s.ReflexEnabled || s.GuardrailEnabled || s.FingerprintRouter || s.POCSafetyFilter
}

// LoadV3Settings reads and validates the v3 keys. It is pure: it never writes
// config. An invalid value falls back to the documented default with a warning;
// an unknown decision_mode is treated as off.
func LoadV3Settings() V3Settings {
	settings := V3Settings{
		DecisionMode:      normalizeDecisionMode(getV3("decision_mode", "off")),
		JEVBaseURL:        strings.TrimSpace(getV3("jev_base_url", "")),
		JEVAPIKey:         strings.TrimSpace(getV3("jev_api_key", "")),
		JEVAPIMode:        normalizeJEVAPIMode(getV3("jev_api_mode", v3DefaultJEVAPIMode)),
		JEVModel:          strings.TrimSpace(getV3("jev_model", v3DefaultJEVModel)),
		JEVTimeoutMS:      getV3Int("jev_timeout_ms", v3DefaultJevTimeoutMS),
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
	if settings.JEVTimeoutMS <= 0 {
		settings.JEVTimeoutMS = v3DefaultJevTimeoutMS
	}
	if settings.JEVModel == "" {
		settings.JEVModel = v3DefaultJEVModel
	}
	return settings
}

func normalizeJEVAPIMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "bridge":
		return "bridge"
	case "systemone", "system_one", "official", "typesafe":
		return "systemone"
	default:
		v3Warn("unknown jev_api_mode %q; treating as bridge", raw)
		return "bridge"
	}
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
	// OptimizeJudge builds the optimizer's A/B replay judge. eval imports
	// dispatch, so main injects the eval-backed judge through this factory
	// instead of dispatch importing eval. Nil leaves the optimizer unwired.
	OptimizeJudge func(rt *reflex.Runtime, claims *decision.SQLiteClaimStore) reflexopt.JudgeFunc
}

// V3Components is one composed v3 stack. It is owned by the caller (main's
// graph lane) and released through Close after the dispatcher stops.
type V3Components struct {
	Settings    V3Settings
	Runner      *ReflexRunner
	Router      *fingerprint.KeywordRouter
	ClaimStore  *decision.SQLiteClaimStore
	ReflexStore *reflex.Store
	Optimizer   *reflexopt.Optimizer
	Generation  *ReflexGeneration
	// OptimizeJudge rebuilds the optimizer judge for a given runtime. Apply
	// carries it onto Config so StartLane can bind the judge to the runtime
	// that already carries the guardrail and POC filters.
	OptimizeJudge func(rt *reflex.Runtime) reflexopt.JudgeFunc

	// Decider, Policy, Guardrail, POCGate and Auditor are applied to
	// LaneOptions.Config.
	Decider   decision.Decider
	Policy    decision.Policy
	Guardrail safety.Guardrail
	POCGate   *safety.POCGate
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
		components.Decider = newRemoteDecider(s, jevHTTPClient(s, deps.HTTP))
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
		if deps.Complete != nil && s.GenerateThreshold > 0 {
			components.Generation = &ReflexGeneration{
				Generator: &reflex.Generator{
					Threshold: s.GenerateThreshold,
					Complete:  deps.Complete,
				},
				ClaimStore: claimStore,
				Store:      store,
				Runtime:    components.Runner.Runtime,
			}
		}
		if deps.Complete != nil && deps.OptimizeJudge != nil {
			components.OptimizeJudge = func(rt *reflex.Runtime) reflexopt.JudgeFunc {
				if rt == nil {
					return nil
				}
				return deps.OptimizeJudge(rt, claimStore)
			}
			judge := components.OptimizeJudge(components.Runner.Runtime)
			if judge != nil {
				components.Optimizer = &reflexopt.Optimizer{
					SampleRate: s.SampleRate,
					Complete:   deps.Complete,
					Judge:      judge,
					Store:      store,
				}
			}
		}
	}

	if s.GuardrailEnabled {
		if s.JEVBaseURL == "" {
			return cleanup(errors.New("dispatch: guardrail requires jev_base_url"))
		}
		if s.JEVAPIMode == "systemone" {
			guardrail := safety.NewSystemOneGuardrail(s.JEVBaseURL)
			guardrail.APIKey = s.JEVAPIKey
			guardrail.Model = s.JEVModel
			guardrail.Client = jevHTTPClient(s, deps.HTTP)
			components.Guardrail = guardrail
		} else {
			guardrail := safety.NewRemoteGuardrail(s.JEVBaseURL)
			if deps.HTTP != nil {
				guardrail.Client = deps.HTTP
			}
			components.Guardrail = guardrail
		}
		components.Auditor = logAuditor{}
	}

	if s.POCSafetyFilter {
		if components.Auditor == nil {
			components.Auditor = logAuditor{}
		}
		components.POCGate = &safety.POCGate{Auditor: components.Auditor}
	}

	return components, nil
}

// jevHTTPClient returns the injected client, or one whose timeout matches the
// configured judge budget. The bridge client's 1s default is only suitable for
// httptest fakes; a real model judge needs several seconds.
func jevHTTPClient(s V3Settings, injected *http.Client) *http.Client {
	if injected != nil {
		return injected
	}
	return &http.Client{Timeout: time.Duration(s.JEVTimeoutMS) * time.Millisecond}
}

// newRemoteDecider selects the wire client for the configured backend. The
// default stays the local /v1/judge bridge; jev_api_mode=systemone selects the
// official TypeSafe /v1/systemone contract.
func newRemoteDecider(s V3Settings, client *http.Client) decision.Decider {
	if s.JEVAPIMode == "systemone" {
		return decision.RemoteDecider{Client: &decision.SystemOneClient{
			BaseURL: s.JEVBaseURL,
			APIKey:  s.JEVAPIKey,
			Model:   s.JEVModel,
			HTTP:    client,
		}}
	}
	return decision.RemoteDecider{Client: &decision.JevClient{
		BaseURL: s.JEVBaseURL,
		APIKey:  s.JEVAPIKey,
		HTTP:    client,
	}}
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
	if c.POCGate != nil {
		opts.Config.POCGate = c.POCGate
		opts.Config.POCMode = c.Settings.EngagementMode
	}
	if c.Optimizer != nil {
		opts.Config.ReflexOptimizer = c.Optimizer
		if c.OptimizeJudge != nil {
			opts.Config.ReflexOptimizerJudge = c.OptimizeJudge
		}
	}
	if c.Generation != nil {
		opts.Config.ReflexGeneration = c.Generation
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
