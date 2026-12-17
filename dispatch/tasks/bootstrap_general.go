package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
)

// generalBootstrapFactType is the fact type written by a general-scenario
// bootstrap. It is deliberately not patch_profile: no patch was ingested.
const generalBootstrapFactType = "constraint"

const generalBootstrapPromptFile = "bootstrap_general.md"

// isPatchOrigin reports whether origin names a local patch diff by extension.
// Patch ingest then validates readability; every other origin (lab:, blackbox:,
// source paths, URLs without a patch suffix) uses the general bootstrap path.
func isPatchOrigin(origin string) bool {
	lower := strings.ToLower(strings.TrimSpace(origin))
	return strings.HasSuffix(lower, ".diff") || strings.HasSuffix(lower, ".patch")
}

func loadGeneralBootstrapTemplate(deps bootstrapDeps) (string, error) {
	path := filepath.Join(bootstrapPromptDir, generalBootstrapPromptFile)
	if data, err := os.ReadFile(path); err == nil {
		return string(data), nil
	}
	// Older fixtures only ship bootstrap.md; fall back so offline tests remain
	// runnable while production always ships the general template.
	return deps.loadPrompt(bootstrapPromptDir, worker.TaskBootstrap, false)
}

func generalBootstrapPrompt(p graph.Project, template, graphYAML string) string {
	if strings.TrimSpace(graphYAML) == "" {
		graphYAML = minimalGraphYAML(p)
	}
	rendered := worker.RenderPrompt(template, map[string]string{
		"graph_yaml": graphYAML,
		"fact_ids":   bootstrapFactIDsJSON(),
	})
	var b strings.Builder
	b.WriteString(strings.TrimRight(rendered, "\n"))
	b.WriteString("\n\n## 通用场景上下文\n\n")
	fmt.Fprintf(&b, "- 项目标题: %s\n", p.Title)
	fmt.Fprintf(&b, "- 目标来源（origin）: %s\n", p.Origin)
	fmt.Fprintf(&b, "- 用户目标（goal）: %s\n", p.Goal)
	b.WriteString("\n## 输出要求\n\n")
	b.WriteString("- 本任务不是补丁反演：请基于来源、目标与图谱信息给出目标画像事实与可验证的初始探索意图。\n")
	b.WriteString("- 每条 intent 必须提供非空 `from`（可填写 [\"origin\"] 占位）；Dispatcher 会将其覆盖为随后写入的画像事实 id，请专注于给出可验证的意图描述。\n")
	return b.String()
}

// runGeneralBootstrap handles every non-patch project (the old lab start entry,
// source audits, blackbox targets). It follows the same reserved-intent
// lifecycle as patch bootstrap but asks the worker for a target profile fact
// and initial intents instead of running patch inversion and exploit_idea.
func runGeneralBootstrap(ctx context.Context, c graphserver.Client, d worker.Driver, p graph.Project, deps bootstrapDeps) error {
	export, err := c.ExportYAML(ctx, p.ID)
	if err != nil {
		return fmt.Errorf("bootstrap: read graph for project %s: %w", p.ID, err)
	}
	state, err := inspectBootstrapGraph(export)
	if err != nil {
		return err
	}
	if state.BootstrapClaimed {
		return nil
	}
	if state.BootstrapConcluded {
		if strings.TrimSpace(state.PatchProfileFactID) == "" {
			return errors.New("bootstrap: concluded reserved intent has no profile fact id")
		}
		return nil
	}

	workerName := strings.TrimSpace(d.Name())
	if workerName == "" {
		workerName = bootstrapWorkerName
	}

	bootstrapIntentID := state.BootstrapID
	if bootstrapIntentID == "" {
		intent, err := c.DeclareIntent(ctx, p.ID, graph.Node{
			Content: reservedBootstrapContent,
			From:    []string{reservedOriginFact},
			Creator: reservedBootstrapCreator,
		})
		if err != nil {
			return fmt.Errorf("bootstrap: create reserved intent: %w", err)
		}
		bootstrapIntentID = intent.ID
	}
	if _, err := c.ClaimIntent(ctx, p.ID, bootstrapIntentID, workerName, bootstrapIntentLease); err != nil {
		return fmt.Errorf("bootstrap: claim reserved intent %s: %w", bootstrapIntentID, err)
	}
	fail := func(cause error) error {
		return bootstrapFailure(ctx, c, p.ID, bootstrapIntentID, workerName, cause)
	}

	contract, err := loadGeneralBootstrapTemplate(deps)
	if err != nil {
		return fail(fmt.Errorf("bootstrap: load general prompt: %w", err))
	}
	prompt := generalBootstrapPrompt(p, contract, export)

	stopHeartbeat := startBootstrapHeartbeat(ctx, c, p.ID, bootstrapIntentID, workerName, deps.heartbeatInterval)
	defer stopHeartbeat()

	result, execErr := d.Execute(ctx, worker.Task{
		ProjectID: p.ID,
		IntentID:  bootstrapIntentID,
		Type:      string(worker.TaskBootstrap),
		Prompt:    prompt,
	})
	stopHeartbeat()
	if execErr != nil {
		return fail(fmt.Errorf("bootstrap: execute task: %w", execErr))
	}
	if !result.Accepted {
		return fail(errors.New("bootstrap: worker refused the task"))
	}
	if result.Fact == nil || strings.TrimSpace(*result.Fact) == "" {
		return fail(errors.New("bootstrap: worker returned no fact"))
	}

	fact, _, err := c.ConcludeIntent(ctx, p.ID, bootstrapIntentID, workerName,
		strings.TrimSpace(*result.Fact), generalBootstrapFactType)
	if err != nil {
		return fail(fmt.Errorf("bootstrap: conclude reserved intent %s: %w", bootstrapIntentID, err))
	}
	if strings.TrimSpace(fact.ID) == "" {
		return errors.New("bootstrap: conclude returned no fact id")
	}

	var errs []error
	seen := state.IntentContents
	for i, spec := range result.Intents {
		description := strings.TrimSpace(spec.Description)
		if description == "" {
			continue
		}
		if _, exists := seen[description]; exists {
			continue
		}
		if _, err := c.DeclareIntent(ctx, p.ID, graph.Node{
			Content: description,
			From:    []string{fact.ID},
			Creator: workerName,
		}); err != nil {
			errs = append(errs, fmt.Errorf("bootstrap: declare initial intent %d: %w", i, err))
			continue
		}
		seen[description] = struct{}{}
	}
	return errors.Join(errs...)
}
