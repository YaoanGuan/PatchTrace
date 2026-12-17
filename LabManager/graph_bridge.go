package LabManager

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"AIxVuln/labgraph"
	"AIxVuln/misc"
	"AIxVuln/taskManager"
)

type labGraphSpecInput struct {
	LabID       string
	LabName     string
	SourceDir   string
	TaskContent string
	Overview    string
	SandboxID   string
	SandboxIP   string
}

// buildLabGraphSpec maps an old lab-start context onto a general v3 graph
// project. Non-patch origins use lab:/<sourceDir> when source is provided and
// lab:blackbox otherwise, so general bootstrap handles them.
func buildLabGraphSpec(in labGraphSpecInput) labgraph.Spec {
	title := strings.TrimSpace(in.LabName)
	if title == "" {
		title = "实验室任务"
	}
	goal := strings.TrimSpace(in.TaskContent)
	if goal == "" {
		goal = "对目标完成安全测试全流程（枚举、验证并产出利用与修复证据）。"
	}
	origin := "lab:blackbox"
	if dir := strings.TrimSpace(in.SourceDir); dir != "" {
		origin = "lab:" + filepath.Clean(dir)
	}

	hints := []string{
		"通用安全测试场景（非补丁项目）：该项目来自旧实验室启动入口，由 v3 溯源图驱动并与 v2 各研究组共享同一沙箱执行全流程。",
	}
	if task := strings.TrimSpace(in.TaskContent); task != "" {
		hints = append(hints, "任务目标："+task)
	}
	if dir := strings.TrimSpace(in.SourceDir); dir != "" {
		hints = append(hints, "源码目录："+filepath.Clean(dir))
	}
	if overview := strings.TrimSpace(in.Overview); overview != "" {
		hints = append(hints, "项目概览："+truncateLabGraphText(overview, 4000))
	}
	if id := strings.TrimSpace(in.SandboxID); id != "" {
		hint := "共享沙箱已就绪：container_id=" + id
		if ip := strings.TrimSpace(in.SandboxIP); ip != "" {
			hint += " ip=" + ip
		}
		hints = append(hints, hint)
	}

	return labgraph.Spec{
		ID:               strings.TrimSpace(in.LabID),
		Title:            title,
		Origin:           origin,
		Goal:             goal,
		BootstrapEnabled: true,
		Hints:            hints,
	}
}

// ensureLabGraphProject creates or refreshes the graph project backing the lab.
// It is best-effort: failures are logged and never block the lab workflow.
func (lm *LabManager) ensureLabGraphProject(overview string) {
	if lm == nil || !labgraph.Enabled() {
		return
	}
	input := labGraphSpecInput{
		LabID:       lm.labID,
		LabName:     lm.labName,
		SourceDir:   lm.GetSourceCodeDir(),
		TaskContent: lm.taskContent,
		Overview:    overview,
	}
	if sb, err := taskManager.GetSandbox(lm.labID); err == nil && sb != nil {
		input.SandboxID = sb.ContainerId
		input.SandboxIP = sb.ContainerIp
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := labgraph.EnsureProject(ctx, buildLabGraphSpec(input)); err != nil {
		misc.Warn("LabManager.graph", fmt.Sprintf("ensure lab graph project %s: %v", lm.labID, err), nil)
	}
}

func truncateLabGraphText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
