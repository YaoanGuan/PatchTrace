package main

import (
	"AIxVuln/Web"
	"AIxVuln/decision"
	"AIxVuln/dispatch"
	dispatchruntime "AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/worker"
	"AIxVuln/dockerManager"
	"AIxVuln/eval"
	"AIxVuln/graphserver"
	"AIxVuln/labgraph"
	"AIxVuln/misc"
	"AIxVuln/reflex"
	"AIxVuln/reflexopt"
	"AIxVuln/toolCalling"
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
)

//go:embed all:webui/dist
var webUIFS embed.FS

//go:embed all:dockerfile
var dockerfileFS embed.FS

func init() {
	sub, err := fs.Sub(dockerfileFS, "dockerfile")
	if err != nil {
		misc.PanicWithStack("embed dockerfile 失败: %v", err)
	}
	misc.SetDockerfileFS(sub)
	err = misc.CreateDirIfNotExists("data/temp/")
	if err != nil {
		misc.PanicWithStack("创建 data/temp 失败: %v", err)
	}
}

func main() {
	defer misc.CleanupDockerfiles()
	ip := flag.String("ip", "", "public IP used in download_url for agent tools")
	port := flag.String("port", "9999", "http port")
	autoMode := flag.String("auto-mode", "", "global automation mode: off or full")
	fullAuto := flag.Bool("full-auto", false, "enable full automation mode (alias of -auto-mode full)")
	mcpConfig := flag.String("mcp-config", "", "path to the MCP config JSON store file")
	webMode := flag.String("web-mode", "", "web security research mode: audit or comprehensive")
	flag.Parse()
	runtimeAutoMode := strings.TrimSpace(*autoMode)
	if *fullAuto {
		runtimeAutoMode = misc.AutomationModeFull
	}
	if runtimeAutoMode != "" {
		if err := misc.SetRuntimeAutomationMode(runtimeAutoMode); err != nil {
			misc.PanicWithStack("无效的自动化模式 %q: %v", runtimeAutoMode, err)
		}
	}
	if rawWebMode := strings.TrimSpace(*webMode); rawWebMode != "" {
		if err := misc.SetRuntimeWebResearchMode(rawWebMode); err != nil {
			misc.PanicWithStack("无效的 Web 研究模式 %q: %v", rawWebMode, err)
		}
	}
	if path := strings.TrimSpace(*mcpConfig); path != "" {
		misc.SetRuntimeMCPConfigStorePath(path)
		resolvedPath := misc.ResolveMCPConfigStorePath()
		if _, err := os.Stat(resolvedPath); err == nil {
			if err := misc.LoadMCPConfigsFromFile(resolvedPath); err != nil {
				misc.PanicWithStack("加载 MCP 配置文件失败 %q: %v", resolvedPath, err)
			}
			fmt.Println("已加载 MCP 配置:", resolvedPath)
		} else if !os.IsNotExist(err) {
			misc.PanicWithStack("检查 MCP 配置文件失败 %q: %v", resolvedPath, err)
		} else {
			fmt.Println("将使用 MCP 配置文件:", resolvedPath)
		}
		toolCalling.ReloadMCPRegistryFromStore()
	}
	accessIP := misc.ResolveStartupAccessIP(*ip)
	misc.SetRuntimeServerBaseURL(misc.ComposeRuntimeBaseURL(accessIP, *port))
	uiFS, err := fs.Sub(webUIFS, "webui/dist")
	if err != nil {
		misc.PanicWithStack("加载前端静态资源失败: %v", err)
	}
	server := Web.NewServer()
	laneCtx, cancelLane := context.WithCancel(context.Background())
	lane := startGraphLane(laneCtx, server)
	// StartWebServerWithUIFS blocks until SIGINT/SIGTERM. shutdown cancels the
	// scheduler, waits for Run and the in-flight executor tasks to return, and
	// only then releases the lane-owned stores (see graphLane.shutdown).
	defer lane.shutdown(cancelLane)
	server.StartWebServerWithUIFS(strings.TrimSpace(*port), uiFS)
}

// graphLane is the optional dispatcher lane owned by main. done is closed when
// the Run goroutine exits.
type graphLane struct {
	dispatcher *dispatch.Dispatcher
	done       <-chan struct{}
	// v3 is the composed decision/reflex stack. main owns it and closes it only
	// after the dispatcher has stopped, because the executor and planner hold its
	// claim and reflex stores.
	v3 *dispatch.V3Components
	// harness is the optional C3 harness driver stack. Closed after the
	// dispatcher stops so in-flight work cannot race background cleanup.
	harness *dispatch.HarnessComponents
	// shutdownTimeout bounds each wait. Zero means the default. It is a field
	// so tests can prove a stuck driver cannot hang process exit.
	shutdownTimeout time.Duration
}

// defaultGraphLaneShutdownTimeout is generous enough for a normal in-flight
// graph write to finish but short enough that a driver ignoring cancellation
// cannot hang process exit indefinitely.
const defaultGraphLaneShutdownTimeout = 15 * time.Second

// shutdown stops the lane in the order the dispatcher contract requires:
// cancel the lane context, wait for Run to return (it may be inside a tick that
// started work), drain the executor's in-flight tasks, and only then close the
// stores the lane opened. Closing earlier would let an in-flight explore or
// tick touch a closed SQLite handle (data race, nil deref, "database is
// closed"). A nil lane is a no-op: the flag is off or the lane failed to start.
func (l *graphLane) shutdown(cancel context.CancelFunc) {
	if cancel != nil {
		cancel()
	}
	if l == nil {
		return
	}
	labgraph.Reset()
	if l.dispatcher != nil {
		timeout := l.shutdownTimeout
		if timeout <= 0 {
			timeout = defaultGraphLaneShutdownTimeout
		}
		if l.done != nil && !waitGraphLane(l.done, timeout) {
			misc.Warn("graph-lane", fmt.Sprintf("等待图调度循环退出超时（%v），继续关闭", timeout), nil)
		}
		// Bound the executor drain too: a driver that ignores cancellation must
		// not hang process exit. On timeout the close below is best-effort and the
		// warning makes the risk explicit.
		executorDone := make(chan struct{})
		go func() {
			l.dispatcher.Wait()
			close(executorDone)
		}()
		if !waitGraphLane(executorDone, timeout) {
			misc.Warn("graph-lane", fmt.Sprintf("等待图调度在途任务超时（%v），继续关闭", timeout), nil)
		}
		if err := l.dispatcher.Close(); err != nil {
			misc.Warn("graph-lane", fmt.Sprintf("关闭图调度车道失败: %v", err), nil)
		}
	}
	if l.harness != nil {
		if err := l.harness.Close(context.Background()); err != nil {
			misc.Warn("graph-lane", fmt.Sprintf("关闭 Harness 组件失败: %v", err), nil)
		}
		l.harness = nil
	}
	// The v3 stores are closed only after the dispatcher has stopped: an
	// in-flight planner or executor decision may still read them.
	if l.v3 != nil {
		if err := l.v3.Close(); err != nil {
			misc.Warn("graph-lane", fmt.Sprintf("关闭 v3 组件失败: %v", err), nil)
		}
		l.v3 = nil
	}
}

// waitGraphLane waits for done or timeout, reporting whether done closed.
func waitGraphLane(done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// startGraphLane starts the optional graph dispatcher lane when
// misc.graph_lane_enabled is on (default false) and mounts its HTTP protocol
// under /api/graph on the existing web server. The routes are mounted only when
// the lane actually started, because they need the lane's store.
//
// The lane is strictly additive: every failure is logged and the existing
// closed loop still starts. The graph lane must never block web-server startup,
// so Run executes in its own goroutine. The returned graphLane is owned by main;
// its shutdown method waits for Run and the executor before closing stores.
func startGraphLane(ctx context.Context, server *Web.Server) *graphLane {
	if !misc.GraphLaneEnabled() {
		return nil
	}
	configPath := strings.TrimSpace(misc.GetConfigValueDefault("misc", "graph_lane_config", "dispatch.yaml"))
	cfg, err := dispatch.LoadConfig(configPath)
	if err != nil {
		misc.Warn("graph-lane", fmt.Sprintf("未启动图调度车道（配置 %s）: %v", configPath, err), nil)
		return nil
	}
	complete, err := dispatch.NativeComplete("main_setting")
	if err != nil {
		// No model configured: mount the read-only graph API anyway so the
		// provenance panel and protocol work. Nothing is scheduled.
		misc.Warn("graph-lane", fmt.Sprintf("图调度未启动（模型未配置）: %v", err), nil)
		dispatcher, laneErr := dispatch.StartLane(ctx, dispatch.LaneOptions{Config: cfg, GraphOnly: true})
		if laneErr != nil {
			misc.Warn("graph-lane", fmt.Sprintf("未挂载图 API: %v", laneErr), nil)
			return nil
		}
		if server != nil && dispatcher.Store() != nil {
			server.RegisterAPIRoutes(graphserver.New(dispatcher.Store()).Register)
		}
		configureLabGraph(dispatcher.Store(), nil)
		misc.Info("graph-lane", "图 API 已挂载，调度未启动（模型未配置）", nil)
		return &graphLane{dispatcher: dispatcher}
	}
	opts := dispatch.LaneOptions{Config: cfg, Complete: complete}
	// v3 is composed only on the scheduling path. Composition is fail-open for
	// the lane: any error is logged and the lane runs with v3 off, exactly as
	// before this wave.
	var v3 *dispatch.V3Components
	if components, v3Err := dispatch.ComposeV3(dispatch.LoadV3Settings(), dispatch.V3Deps{
		DataDir:  misc.GetDataDir(),
		Exec:     dockerManager.NewDockerManager().ExecCapture,
		Resolve:  dispatch.NewTaskManagerResolver(),
		Complete: complete,
		OptimizeJudge: func(rt *reflex.Runtime, claims *decision.SQLiteClaimStore) reflexopt.JudgeFunc {
			return eval.ABJudge(rt, func(ctx context.Context, ids []string) ([]decision.Record, error) {
				return claims.ListByIDs(ctx, ids)
			})
		},
		Logf: func(format string, args ...any) {
			misc.Info("dispatch", fmt.Sprintf(format, args...), nil)
		},
	}); v3Err != nil {
		misc.Warn("graph-lane", fmt.Sprintf("v3 未启用，车道继续按原逻辑运行: %v", v3Err), nil)
	} else if components != nil {
		v3 = components
		v3.Apply(&opts)
	}

	// C3 Harness is composed only on the scheduling path and only replaces the
	// driver list when both master and driver flags are on. Any failure is
	// logged and the lane keeps its existing native driver.
	var harnessComponents *dispatch.HarnessComponents
	harnessSettings := dispatch.LoadHarnessSettings()
	harnessContext := func(t worker.Task) map[string]string {
		intentID := strings.TrimSpace(t.IntentID)
		if intentID == "" {
			intentID = "unknown"
		}
		return map[string]string{
			"graph_yaml":         "",
			"fact_ids":           "[]",
			"open_intents":       "[]",
			"intent_id":          intentID,
			"intent_description": "",
		}
	}
	if harnessModel, harnessModelErr := dispatch.NewHarnessLLMModel("main_setting"); harnessModelErr != nil {
		if harnessSettings.Enabled && harnessSettings.DriverEnabled {
			misc.Warn("graph-lane", fmt.Sprintf("Harness 未启用，车道继续使用既有驱动: %v", harnessModelErr), nil)
		}
	} else {
		var sandboxRuntime dispatchruntime.SandboxRuntime = dispatchruntime.NewDockerSandboxRuntime(dockerManager.NewDockerManager().ExecCapture, dispatch.NewTaskManagerResolver())
		if v3 != nil && v3.Guardrail != nil {
			sandboxRuntime = dispatch.NewGuardedSandboxRuntime(sandboxRuntime, v3.Guardrail, v3.Auditor, opts.Config.Approver)
		}
		nativeFallback := worker.NewNative(worker.NativeConfig{
			Name:      "native",
			PromptDir: "prompts/graph/default",
			Context:   harnessContext,
			Complete:  complete,
		})
		if components, harnessErr := dispatch.ComposeHarness(harnessSettings, dispatch.HarnessDeps{
			Model:     harnessModel,
			PromptDir: "prompts/graph/default",
			Context:   harnessContext,
			Runtime:   sandboxRuntime,
			Fallback:  nativeFallback,
			Logf: func(format string, args ...any) {
				misc.Info("harness", fmt.Sprintf(format, args...), nil)
			},
		}); harnessErr != nil {
			misc.Warn("graph-lane", fmt.Sprintf("Harness 未启用，车道继续使用既有驱动: %v", harnessErr), nil)
		} else if components != nil {
			harnessComponents = components
			harnessComponents.Apply(&opts)
		}
	}

	dispatcher, err := dispatch.StartLane(ctx, opts)
	if err != nil {
		if harnessComponents != nil {
			_ = harnessComponents.Close(context.Background())
		}
		if v3 != nil {
			_ = v3.Close()
		}
		misc.Warn("graph-lane", fmt.Sprintf("未启动图调度车道: %v", err), nil)
		return nil
	}
	if server != nil && dispatcher.Store() != nil {
		server.RegisterAPIRoutes(graphserver.New(dispatcher.Store()).Register)
	}
	configureLabGraph(dispatcher.Store(), v3)
	misc.Info("graph-lane", fmt.Sprintf("图调度车道已启动，配置: %s", configPath), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := dispatcher.Run(ctx); err != nil {
			misc.Warn("graph-lane", fmt.Sprintf("图调度车道退出: %v", err), nil)
		}
	}()
	return &graphLane{dispatcher: dispatcher, done: done, v3: v3, harness: harnessComponents}
}
