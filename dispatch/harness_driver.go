package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"AIxVuln/dispatch/worker"
	"AIxVuln/harness"
	"AIxVuln/llm"
	"AIxVuln/misc"
)

const (
	defaultHarnessName      = "harness"
	defaultHarnessPromptDir = "prompts/graph/default"
	harnessHealthPrompt     = "ping"
)

// HarnessDriverConfig configures the optional harness-backed worker driver.
type HarnessDriverConfig struct {
	Name              string
	PromptDir         string
	Context           func(worker.Task) map[string]string
	Model             harness.Model
	DispatcherFactory func(worker.Task) (harness.ToolDispatcher, error)
	Permissions       harness.PermissionChecker
	Hooks             *harness.HookBus
	Compactor         *harness.Compactor
	Skills            *harness.SkillLoader
	GoalEvaluator     harness.GoalEvaluator
	Background        *harness.BackgroundManager
	Fallback          worker.Driver
	Enabled           func() bool
	Logf              func(format string, args ...any)

	maxTurns          int
	maxStopBlocks     int
	skillsEnabled     bool
	compactionEnabled bool
	backgroundEnabled bool
	goalLoopEnabled   bool
}

// NewHarnessDriver builds a worker.Driver that runs the bounded harness loop
// and feeds its final assistant text through worker.ParseResult. When Enabled
// reports false, every Execute/Conclude delegates immediately to Fallback.
func NewHarnessDriver(cfg HarnessDriverConfig) worker.Driver {
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = defaultHarnessName
	}
	if strings.TrimSpace(cfg.PromptDir) == "" {
		cfg.PromptDir = defaultHarnessPromptDir
	}
	return &harnessDriver{cfg: cfg}
}

type harnessDriver struct {
	cfg HarnessDriverConfig
}

var _ worker.Driver = (*harnessDriver)(nil)

func (d *harnessDriver) Name() string { return d.cfg.Name }

func (d *harnessDriver) Supports(tt worker.TaskType) bool {
	switch tt {
	case worker.TaskBootstrap, worker.TaskReason, worker.TaskExplore:
		return true
	default:
		return false
	}
}

func (d *harnessDriver) SupportsConclude() bool { return true }

func (d *harnessDriver) enabled() bool {
	if d.cfg.Enabled == nil {
		return true
	}
	return d.cfg.Enabled()
}

func (d *harnessDriver) logf(format string, args ...any) {
	if d.cfg.Logf != nil {
		d.cfg.Logf(format, args...)
	}
}

func (d *harnessDriver) HealthCheck(ctx context.Context) error {
	if !d.enabled() {
		if d.cfg.Fallback != nil {
			d.logf("harness driver disabled; delegating HealthCheck to fallback")
			return d.cfg.Fallback.HealthCheck(ctx)
		}
		return fmt.Errorf("dispatch: harness driver disabled and no fallback is configured")
	}
	if d.cfg.Model == nil {
		return fmt.Errorf("dispatch: harness driver model is not configured")
	}
	_, err := d.cfg.Model.Complete(ctx, harness.CompletionRequest{
		Messages: []harness.Message{{Role: harness.RoleUser, Content: harnessHealthPrompt}},
	})
	if err != nil {
		d.logf("harness driver health check failed: %v", err)
		return err
	}
	return nil
}

func (d *harnessDriver) Execute(ctx context.Context, t worker.Task) (worker.Result, error) {
	tt, err := harnessTaskType(t.Type)
	if err != nil {
		return worker.Result{}, err
	}
	if !d.enabled() {
		d.logf("harness driver disabled; delegating execute project=%s intent=%s to fallback", t.ProjectID, t.IntentID)
		return d.delegateExecute(ctx, t)
	}
	prompt, err := d.promptFor(tt, t, false)
	if err != nil {
		return d.initFailureExecute(ctx, t, "prompt", err)
	}
	if d.cfg.DispatcherFactory == nil {
		return d.initFailureExecute(ctx, t, "dispatcher", fmt.Errorf("dispatch: harness dispatcher factory is not configured"))
	}
	dispatcher, err := d.cfg.DispatcherFactory(t)
	if err != nil {
		return d.initFailureExecute(ctx, t, "dispatcher", err)
	}
	if d.cfg.Model == nil {
		return d.initFailureExecute(ctx, t, "model", fmt.Errorf("dispatch: harness driver model is not configured"))
	}
	callCtx, cancel := harnessTimeoutContext(ctx, t.Timeout)
	defer cancel()
	callCtx = worker.WithProjectID(callCtx, t.ProjectID)

	d.logf("harness driver execute project=%s intent=%s type=%s", t.ProjectID, t.IntentID, t.Type)
	raw, err := d.runLoop(callCtx, dispatcher, prompt)
	if err != nil {
		d.logf("harness driver execute failed project=%s intent=%s: %v", t.ProjectID, t.IntentID, err)
		return worker.Result{}, err
	}
	result, err := worker.ParseResult(raw, tt)
	if err != nil {
		d.logf("harness driver result rejected project=%s intent=%s: %v", t.ProjectID, t.IntentID, err)
		return worker.Result{}, err
	}
	d.logf("harness driver execute complete project=%s intent=%s accepted=%t", t.ProjectID, t.IntentID, result.Accepted)
	return result, nil
}

func (d *harnessDriver) runLoop(ctx context.Context, dispatcher harness.ToolDispatcher, prompt string) (string, error) {
	loopCfg := harness.LoopConfig{
		Model:       d.cfg.Model,
		Dispatcher:  dispatcher,
		Permissions: d.cfg.Permissions,
		Hooks:       d.cfg.Hooks,
		MaxTurns:    d.cfg.maxTurns,
		Compactor:   d.cfg.Compactor,
	}
	backgroundEnabled := d.cfg.backgroundEnabled || d.cfg.Background != nil
	if d.cfg.goalLoopEnabled && d.cfg.GoalEvaluator != nil {
		runner, err := harness.NewGoalRunner(harness.GoalRunnerConfig{
			Loop:          loopCfg,
			Evaluator:     d.cfg.GoalEvaluator,
			Goal:          prompt,
			MaxStopBlocks: d.cfg.maxStopBlocks,
			BackgroundRunning: func() bool {
				return backgroundEnabled && d.cfg.Background != nil && d.cfg.Background.Running()
			},
		})
		if err != nil {
			return "", err
		}
		res, err := runner.Run(ctx, harness.RunInput{Goal: prompt})
		if err != nil {
			return "", err
		}
		if !res.Done {
			return "", fmt.Errorf("dispatch: harness goal run did not complete (%s)", res.StopReason)
		}
		return res.Final, nil
	}
	rt, err := harness.NewRuntime(harness.RuntimeConfig{
		LoopConfig:        loopCfg,
		SkillsEnabled:     d.cfg.skillsEnabled || d.cfg.Skills != nil,
		CompactionEnabled: d.cfg.compactionEnabled || d.cfg.Compactor != nil,
		BackgroundEnabled: backgroundEnabled,
		Skills:            d.cfg.Skills,
		Background:        d.cfg.Background,
	})
	if err != nil {
		return "", err
	}
	res, err := rt.Run(ctx, harness.RunInput{Goal: prompt})
	if err != nil {
		return "", err
	}
	if !res.Done {
		return "", fmt.Errorf("dispatch: harness run did not complete (%s)", res.StopReason)
	}
	return res.Final, nil
}

func (d *harnessDriver) initFailureExecute(ctx context.Context, t worker.Task, stage string, cause error) (worker.Result, error) {
	if d.cfg.Fallback != nil {
		d.logf("harness driver init failed at %s before model/tool execution; delegating to fallback: %v", stage, cause)
		return d.delegateExecute(ctx, t)
	}
	return worker.Result{}, cause
}

func (d *harnessDriver) delegateExecute(ctx context.Context, t worker.Task) (worker.Result, error) {
	if d.cfg.Fallback == nil {
		return worker.Result{}, fmt.Errorf("dispatch: harness driver disabled and no fallback is configured")
	}
	return d.cfg.Fallback.Execute(ctx, t)
}

func (d *harnessDriver) Conclude(ctx context.Context, t worker.Task) (worker.Result, error) {
	tt, err := harnessTaskType(t.Type)
	if err != nil {
		return worker.Result{}, err
	}
	if tt == worker.TaskReason {
		return worker.Result{}, fmt.Errorf("worker: reason task has no conclude prompt")
	}
	if !d.enabled() {
		d.logf("harness driver disabled; delegating conclude project=%s intent=%s to fallback", t.ProjectID, t.IntentID)
		return d.delegateConclude(ctx, t, nil)
	}
	prompt, err := d.promptFor(tt, t, true)
	if err != nil {
		if d.cfg.Fallback != nil && d.cfg.Fallback.SupportsConclude() {
			d.logf("harness driver conclude init failed before model call; delegating to fallback: %v", err)
			return d.cfg.Fallback.Conclude(ctx, t)
		}
		return worker.Result{}, err
	}
	if d.cfg.Model == nil {
		if d.cfg.Fallback != nil && d.cfg.Fallback.SupportsConclude() {
			d.logf("harness driver conclude model missing; delegating to fallback")
			return d.cfg.Fallback.Conclude(ctx, t)
		}
		return worker.Result{}, fmt.Errorf("dispatch: harness driver model is not configured")
	}
	timeout := t.ConcludeTimeout
	if timeout <= 0 {
		timeout = t.Timeout
	}
	callCtx, cancel := harnessTimeoutContext(ctx, timeout)
	defer cancel()
	callCtx = worker.WithProjectID(callCtx, t.ProjectID)
	d.logf("harness driver conclude project=%s intent=%s type=%s", t.ProjectID, t.IntentID, t.Type)
	resp, err := d.cfg.Model.Complete(callCtx, harness.CompletionRequest{
		Messages: []harness.Message{{Role: harness.RoleUser, Content: prompt}},
	})
	if err != nil {
		d.logf("harness driver conclude failed project=%s intent=%s: %v", t.ProjectID, t.IntentID, err)
		return worker.Result{}, err
	}
	result, err := worker.ParseResult(resp.Content, tt)
	if err != nil {
		d.logf("harness driver conclude result rejected project=%s intent=%s: %v", t.ProjectID, t.IntentID, err)
		return worker.Result{}, err
	}
	return result, nil
}

func (d *harnessDriver) delegateConclude(ctx context.Context, t worker.Task, cause error) (worker.Result, error) {
	if d.cfg.Fallback == nil {
		if cause != nil {
			return worker.Result{}, cause
		}
		return worker.Result{}, fmt.Errorf("dispatch: harness driver disabled and no fallback is configured")
	}
	if !d.cfg.Fallback.SupportsConclude() {
		return worker.Result{}, fmt.Errorf("dispatch: fallback driver does not support conclude")
	}
	return d.cfg.Fallback.Conclude(ctx, t)
}

func (d *harnessDriver) promptFor(tt worker.TaskType, t worker.Task, conclude bool) (string, error) {
	if !conclude && strings.TrimSpace(t.Prompt) != "" {
		return t.Prompt, nil
	}
	template, err := worker.LoadPrompt(d.cfg.PromptDir, tt, conclude)
	if err != nil {
		return "", err
	}
	var values map[string]string
	if d.cfg.Context != nil {
		values = d.cfg.Context(t)
	}
	rendered := worker.RenderPrompt(template, values)
	for _, name := range []string{"graph_yaml", "fact_ids", "open_intents", "intent_id", "intent_description"} {
		if strings.Contains(rendered, "{"+name+"}") {
			return "", fmt.Errorf("worker: unresolved prompt placeholder {%s}", name)
		}
	}
	return rendered, nil
}

func harnessTaskType(raw string) (worker.TaskType, error) {
	tt := worker.TaskType(strings.TrimSpace(raw))
	switch tt {
	case worker.TaskBootstrap, worker.TaskReason, worker.TaskExplore:
		return tt, nil
	default:
		return "", fmt.Errorf("worker: unknown task type %q", raw)
	}
}

func harnessTimeoutContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

// NewHarnessLLMModel adapts the existing llm provider boundary to harness.Model
// so the production driver uses the same configured client and token accounting
// as the native worker.
func NewHarnessLLMModel(section string) (harness.Model, error) {
	section = strings.TrimSpace(section)
	if section == "" {
		section = "main_setting"
	}
	model := strings.TrimSpace(misc.GetConfigValueDefault(section, "MODEL",
		misc.GetConfigValueDefault("main_setting", "MODEL", "")))
	if model == "" {
		return nil, fmt.Errorf("dispatch: harness model: model is not configured for section %q", section)
	}
	client := llm.GetResponsesClient(section, "main_setting")
	if client == nil {
		return nil, fmt.Errorf("dispatch: harness model: llm client is not configured for section %q", section)
	}
	return &harnessLLMModel{section: section, model: model, client: client}, nil
}

type harnessLLMModel struct {
	section string
	model   string
	client  llm.Client
}

func (m *harnessLLMModel) Complete(ctx context.Context, req harness.CompletionRequest) (harness.CompletionResponse, error) {
	messages := make([]llm.Message, 0, len(req.Messages))
	for _, msg := range req.Messages {
		lm := llm.Message{
			Role:       msg.Role,
			Content:    msg.Content,
			ToolCallID: msg.ToolCallID,
		}
		for _, tc := range msg.ToolCalls {
			args := ""
			if len(tc.Args) > 0 {
				args = string(tc.Args)
			}
			lm.ToolCalls = append(lm.ToolCalls, llm.ToolCall{ID: tc.ID, Name: tc.Name, Arguments: args})
		}
		messages = append(messages, lm)
	}
	tools := make([]llm.ToolDef, 0, len(req.Tools))
	for _, def := range req.Tools {
		tools = append(tools, llm.ToolDef{Name: def.Name, Description: def.Description, Parameters: def.Parameters})
	}
	resp, err := llm.RequestLLMWithOpts(m.client, ctx, m.model, messages, tools, llm.RequestLLMOpts{
		ProjectName: worker.ProjectIDFrom(ctx),
		AgentLabel:  "harness",
	})
	if err != nil {
		return harness.CompletionResponse{}, fmt.Errorf("dispatch: harness model: %w", err)
	}
	out := harness.CompletionResponse{Content: resp.Content}
	for _, tc := range resp.ToolCalls {
		args := json.RawMessage(strings.TrimSpace(tc.Arguments))
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		out.ToolCalls = append(out.ToolCalls, harness.ToolCall{ID: tc.ID, Name: tc.Name, Args: args})
	}
	return out, nil
}
