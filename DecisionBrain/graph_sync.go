package DecisionBrain

import (
	"context"
	"fmt"
	"strings"
	"time"

	"AIxVuln/labgraph"
	"AIxVuln/misc"
	"AIxVuln/taskManager"
)

const graphSyncTimeout = 5 * time.Second

// syncExploitIdeaToGraph mirrors a v2 exploit idea into the provenance graph as
// an exploit_idea fact. It is best-effort: graph availability never blocks or
// fails v2 idea submission.
func (db *DecisionBrain) syncExploitIdeaToGraph(idea *taskManager.ExploitIdea) {
	if db == nil || idea == nil || !labgraph.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), graphSyncTimeout)
	defer cancel()
	if _, err := labgraph.RecordExploitIdea(ctx, db.projectName, formatExploitIdeaFact(idea)); err != nil {
		misc.Warn("DecisionBrain.graph", fmt.Sprintf("sync exploit idea %s: %v", idea.ExploitIdeaId, err), nil)
	}
}

// syncFindingToGraph mirrors a confirmed v2 finding into the provenance graph
// as a finding fact. It is best-effort.
func (db *DecisionBrain) syncFindingToGraph(content string) {
	if db == nil || !labgraph.Enabled() || strings.TrimSpace(content) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), graphSyncTimeout)
	defer cancel()
	if _, err := labgraph.RecordFinding(ctx, db.projectName, content); err != nil {
		misc.Warn("DecisionBrain.graph", fmt.Sprintf("sync finding: %v", err), nil)
	}
}

func formatExploitIdeaFact(idea *taskManager.ExploitIdea) string {
	var b strings.Builder
	fmt.Fprintf(&b, "利用假设 %s（状态：%s）\n", idea.ExploitIdeaId, idea.State)
	if idea.Harm != "" {
		fmt.Fprintf(&b, "危害：%s\n", idea.Harm)
	}
	if idea.Condition != "" {
		fmt.Fprintf(&b, "条件：%s\n", idea.Condition)
	}
	if idea.ExtendIdea != "" {
		fmt.Fprintf(&b, "扩大思路：%s\n", idea.ExtendIdea)
	}
	if p := idea.ExploitPoint; p != nil {
		if p.Title != "" {
			fmt.Fprintf(&b, "标题：%s\n", p.Title)
		}
		if p.Type != "" {
			fmt.Fprintf(&b, "类型：%s\n", p.Type)
		}
		if p.RouteOrEndpoint != "" {
			fmt.Fprintf(&b, "入口：%s\n", p.RouteOrEndpoint)
		}
		if p.File != "" || p.FunctionOrMethod != "" {
			fmt.Fprintf(&b, "位置：%s %s\n", p.File, p.FunctionOrMethod)
		}
		if p.Params != "" {
			fmt.Fprintf(&b, "参数：%s\n", p.Params)
		}
		if p.PayloadIdea != "" {
			fmt.Fprintf(&b, "载荷思路：%s\n", p.PayloadIdea)
		}
		if p.ExpectedImpact != "" {
			fmt.Fprintf(&b, "预期影响：%s\n", p.ExpectedImpact)
		}
		if p.Confidence != "" {
			fmt.Fprintf(&b, "置信度：%s\n", p.Confidence)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatExploitFinding(ideaID, title, evidence, poc string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "已确认漏洞 %s", strings.TrimSpace(ideaID))
	if strings.TrimSpace(title) != "" {
		fmt.Fprintf(&b, "：%s", strings.TrimSpace(title))
	}
	b.WriteString("\n")
	if text := strings.TrimSpace(evidence); text != "" {
		fmt.Fprintf(&b, "证据：%s\n", truncateGraphText(text, 4000))
	}
	if text := strings.TrimSpace(poc); text != "" {
		fmt.Fprintf(&b, "POC：%s\n", truncateGraphText(text, 2000))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatExploitChainFinding(chain *taskManager.ExploitChain) string {
	if chain == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已确认利用链 %s\n", chain.ExploitChainId)
	if strings.TrimSpace(chain.Idea) != "" {
		fmt.Fprintf(&b, "组链思路：%s\n", strings.TrimSpace(chain.Idea))
	}
	if text := strings.TrimSpace(chain.Evidence); text != "" {
		fmt.Fprintf(&b, "证据：%s\n", truncateGraphText(text, 4000))
	}
	if text := strings.TrimSpace(chain.Poc); text != "" {
		fmt.Fprintf(&b, "POC：%s\n", truncateGraphText(text, 2000))
	}
	return strings.TrimRight(b.String(), "\n")
}

func truncateGraphText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
