# PatchTrace v3 实施计划：JEV 决策 × Reflex 自进化 × Harness 扩展（v3_task）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
> **Goal:** 在现有图调度车道上外挂 JEV 决策层、reflex 短路层与可选 Harness 运行时，让重复渗透动作复用程序化经验并安全地编排多轮工具任务，降低 token 与到达验证的时间，同时保持证据质量。
> **Architecture:** `decision/` 产出判断、claim 与阈值裁决；`evidence/` 统一证据信封；`reflex/` 执行程序化经验并返回 Outcome；`dispatch` 在 planner 后加闸门、在 executor 前匹配，失败落回；`safety/`、`fingerprint/`、`reflexopt/` 提供护栏、路由与自进化；`eval/` 负责对照度量；C3 `harness/` 提供默认关闭的受限循环、hooks、todo、subagent、技能按需加载、四级压缩、记忆、后台任务、MCP 策略、错误恢复、workflow journal 与目标验证，经可选 driver 接入，不改 native。
> **Tech Stack:** Go 1.24、`modernc.org/sqlite`、`github.com/dop251/goja`、现有 `graph`/`graphserver`/`dispatch`/`eval`/`skill`/`toolCalling`/`taskManager`、远程 JEV/Facader HTTP 服务。
> **Spec:** `docs/plans/v3_re.md`（本计划逐条实现 V3-R1…R28）；阶段说明见 `docs/plans/v3_方案.md`；C3 参考 `learn-claude-code` s01–s17 与 `multi-agent-skills` 四技能。

## Global Constraints

- 阶段关系：**C0 = 方案 A；C1 = 方案 B；C2 = 方案 C 剩余**。A 是 B 的第 0 阶段，B 是 C 的第 1 阶段。
- 默认 `misc.decision_mode=off`、`misc.reflex_enabled=false`；两者都关时，现有车道行为逐字节不变。
- planner 的任务类型规则（bootstrap → reason → explore）**不被替换**；decision 只在规则产出后追加可选闸门，低分 intent 只延后、不删除。
- `dispatch/worker/native.go` 保持一次性补全；不把 goja、工具循环或 decision 塞进 native。
- 生产 decision 走远程 JEV/Facader；`HeuristicDecider` 只做离线测试/降级排序，`Confidence=0`，不得 `accept`。
- 阈值默认 `allow=0.9`、`review=0.8`；`deny/forbidden` 始终拒绝；服务失败/低置信度 → review；0.8 需显式配置并留痕。
- `defer` 不是人工审批：executor 看到 `defer` 直接落回 Reason，不生成审批单。
- 单二进制 + SQLite；不引入新存储引擎；不 import `Web/`。
- 不改 graph 协议、任务状态机、审批流；不移动 `agents/agent_builder.go` 的 `factories[:7]` / `factories[:12]`。
- 判定纪律：没有命令与输出的 observation 不算成功；reflex 不得直接写图。
- 流程分支只在代码里；prompt 不写「命中 reflex 就……」。
- 新包只向下依赖；`reflex` 不 import `dispatch`（用本地 `ExecFunc`/`BindingJudge` 接口），由 `dispatch/lane.go` 适配。
- 所有成本（JEV、生成、优化）计入 token/延迟账。
- **提交只在用户明确要求时执行**；每个 Task 的 Step 5 默认不运行 `git commit`。
- C3（T17–T27）为附加层：`harness_enabled=false`、`harness_driver_enabled=false` 及所有子开关默认关；关闭时 C0–C2 与 native 行为不变；`dispatch/worker/native.go` 始终不改。
- C3 不实现 cron、git worktree 或新团队运行时；复用 `skill/`、`safety/`、`taskManager`、`graph` 与现有审批流；不新增第二套任务存储或存储引擎。
- C3 的错误、Hook 异常、非交互审批拒绝、压缩失败、目标评估器错误与后台未结束都不得返回成功；新增依赖为零。

## Review Focus

1. **签名碰撞**：新增 fact/hint 后签名不变，导致新态势被短路 → T2 必须有「签名对图变化与 Hint 敏感」测试。
2. **部分执行后失败 / defer 重试**：reflex 已执行命令但写图前失败，落回 LLM 造成双写；`defer` 后同任务内重试同一版本造成循环 → T6 必须有 no-double-write 与 defer-once 测试。
3. **护栏 fail-open**：JEV 超时/解析失败/低置信度时放行危险命令 → T1 Policy、T10 必须 fail-closed。
4. **JS 逃逸**：通过 `constructor`/`eval`/`import` 拿到宿主对象 → T5 静态检查 + 运行时白名单双保险。
5. **Hint 被短路吞掉**：有 Hint 时 reflex 仍按旧签名命中 → T2/T6 必须把 Hint 纳入签名或强制 reason。
6. **native.go 被误改**：为了「在 driver 里短路」改动一次性补全契约 → T16 用测试固定 `worker/native.go` 行为不变。
7. **Policy 对 noul 误判**：布尔 false 被当成 allow，或布尔 true 永远落 review → T1 必须有 `TestPolicyBoolFalseFallsClosed` 与 `TestPolicyBoolTrueAllows`。
8. **Hook 失败/Stop 无限续跑**：hook panic 被吞后继续执行工具，或 Stop 钩子无限让模型继续 → T17 必须有 `TestLoopToolPanicBecomesToolError`、`TestHooksFirstNonNilShortCircuits`、`TestStopHookCapped`。
9. **权限绕过或非交互误放行**：DENY_LIST 在审批后执行，或非交互 `ask` 被自动批准 → T17 必须有 `TestPermissionOrderDenyListFirst`、`TestPermissionNonInteractiveDenies`。
10. **压缩破坏工具配对/丢当前请求**：snip 切断 `tool_use` 与 `tool_result`，或压缩后丢失 active request → T20 必须有 `TestCompactPreservesToolPairs`、`TestCompactSnipArchivesAndProtectsActive`、`TestReactiveCompactAtMostOnce`。
11. **子 Agent 递归或技能越界**：子工具池保留 `task` 导致递归，或 `load_skill` 读到技能根之外 → T18 的 `TestSubagentNoRecursiveTask`、T19 的 `TestSkillPathTraversalRejected`/`TestSkillSymlinkEscapeRejected`。
12. **目标评估器/后台/续跑伪成功**：评估器报错、后台仍运行或 journal 哈希变化却跳过 → T22/T25/T26 必须有 `TestBackgroundRequiresExplicitFlag`、`TestWorkflowJournalRerunsOnHashChange`、`TestGoalDeferredWhileBackgroundRunning`、`TestGoalEvaluatorErrorNotSuccess`。
13. **MCP 策略 fail-open 与开关泄漏**：未允许 MCP 工具仍暴露，或 master 关闭时 harness driver 仍替换 native → T23 的 `TestMCPHostPolicyDefaultDeny`、`TestMCPDisallowedToolNotExposed` 与 T27 的 `TestHarnessDriverDisabledWhenMasterOff`、`TestHarnessKillSwitchImmediateFallback`。

---

## 48 小时可演示切片（先做这个）

> 目标：不依赖 Docker/LLM/JEV 服务，用 fake 跑通「decision 闸门 + claim 审计 + 内置 reflex 短路」最小闭环。完整 v3（T8/T9/T10–T15/T0）另计。

| 时间 | Task | 交付 | 验红/验绿命令 |
|---|---|---|---|
| D1 上午 | T1 | `decision/` 契约 + JEV 客户端 + Policy | `go test ./decision/ -run 'TestJudge|TestJev|TestPolicy' -v` |
| D1 下午 | T2 | claim 落库 + 签名 | `go test ./decision/ -run 'TestSignature|TestClaimStore' -v` |
| D1 晚上 | T4 | planner 闸门 + flag + claim 单次记录 | `go test ./dispatch/ -run 'TestPlan.*Decision|TestDecision' -v` |
| D2 上午 | T3 | evidence 信封 + 脱敏 + 截断 | `go test ./evidence/ -v` |
| D2 上午 | T5 | goja 运行时 + 静态检查 | `go test ./reflex/ -run TestRuntime -v` |
| D2 下午 | T6 | executor 短路 + 落回 + quarantine | `go test ./dispatch/ -run TestReflex -v` |
| D2 下午 | T7 | 内置 3 条 reflex | `go test ./reflex/builtin/ -v` |
| D2 晚上 | T16 最小 | build + 相关测试 + flag 矩阵 | `CGO_ENABLED=0 go build ./...`；`go test ./decision/ ./evidence/ ./reflex/... ./dispatch/ -race` |

**48h 不做**：T8 生成管线、T9 回放/版本、T10–T15 C2、T0 真实 CVE。它们在 48h 后继续，不阻塞 v4 演示开发。

---

## 阶段 0：真实基线（完整验收前置，阻塞 G0）

### Task 0：CVE-2025-3248 真实跑通（G0）

**Files:**
- Create: `docs/runbooks/cve-2025-3248-run-<date>.md`
- Read: `docs/runbooks/cve-2025-3248.md`、`docs/plans/todo.md` §2.1

**Interfaces:**
- Consumes: 现有 `/api/graph`、`dispatch.yaml`、Docker、模型配置。
- Produces: 真实验收记录 + 可回放的 `graph.db`/`rules.db` 状态 + ≥3 组同签名 explore claim。

- [ ] **Step 1: 环境预检**

Run: `docker info`；`GET /api/graph/projects` 带 Bearer；确认 `main_setting.MODEL` 非空。
Expected: Docker 可用、token 有效、模型已配置。任一不满足即停，记录为阻塞。

- [ ] **Step 2: 建真实图项目**

`origin` 指向真实 diff；`bootstrap_enabled=true`；id 使用 lab id。

- [ ] **Step 3: 跑完整链路并记录**

等待 bootstrap → reason → explore；导出 `export?format=yaml` 与 `timeline`。

- [ ] **Step 4: SQL 验收**

```sql
SELECT type,count(*) FROM nodes WHERE project_id='<id>' GROUP BY type;
SELECT kind,count(*) FROM edges WHERE project_id='<id>' GROUP BY kind;
SELECT count(*) FROM rules; -- rules.db
```

Expected: `patch_profile ≥1`、`exploit_idea fact ≥1`、`verdict ≥1`、`rules ≥1`。

- [ ] **Step 5: 写运行记录**

命令、原始输出、失败点、时间戳全部落盘。没有输出不得进入 C2。

---

## 阶段 C0（方案 A）：决策与 Claim（G1）

### Task 1：`decision/` 契约、远程 JEV 与阈值策略（V3-R1/R17）

**Files:**
- Create: `decision/claim.go`、`decision/result.go`、`decision/decider.go`、`decision/jev.go`、`decision/policy.go`、`decision/heuristic.go`、`decision/decider_test.go`、`decision/jev_test.go`、`decision/policy_test.go`

**Interfaces:**
- Produces:
```go
type Judgment int
const (JudgeBool Judgment = iota; JudgeChoice; JudgeRank; JudgeScore)
type Point string
const (PointPlan Point = "plan"; PointBinding Point = "binding"; PointCompletion Point = "completion"; PointGuardrail Point = "guardrail"; PointPOC Point = "poc"; PointFingerprint Point = "fingerprint")
type Claim struct {
    ID, ProjectID, TaskType, Signature, Content string
    Point Point
    Options []string          // plan/binding/completion 必含 "defer"；guardrail 用三分类
    Features map[string]any
}
type Result struct {
    Bool bool; Choice string; Rank []string
    Probabilities map[string]float64
    Score, Confidence float64
    Model string; LatencyMS int64
}
type Decider interface { Judge(context.Context, Claim) (Result, error) }
var ErrInvalid = errors.New("decision: invalid claim")
var ErrUnavailable = errors.New("decision: unavailable")

type Question struct { ID, Type string; Options []string; Min, Max float64 }
type Answer struct { ID, Choice string; Bool bool; Score, Confidence float64; Probabilities map[string]float64 }
type JevClient struct { BaseURL, APIKey string; HTTP *http.Client }
func (c *JevClient) Judge(ctx context.Context, state map[string]any, questions []Question) ([]Answer, error)

type Verdict string
const (VerdictAllow Verdict = "allow"; VerdictReview Verdict = "review"; VerdictDeny Verdict = "deny")
type Policy struct { AllowThreshold, ReviewThreshold float64 }
func (p Policy) Decide(r Result) Verdict
func (p Policy) DecideGuardrail(r Result) Verdict
```

- [ ] **Step 1: 写失败测试**

`TestJudgeBool`、`TestJudgeChoice`、`TestJudgeRank`、`TestJudgeScore`、`TestJudgeBindingReturnsAcceptOrDefer`、`TestJudgeCompletionStopsOnGrounded`、`TestJudgePlanDefersLowScore`、`TestJudgeProbabilitiesSortedAndBounded`、`TestHeuristicIsDeterministic`、`TestUnknownClaimReturnsInvalid`、`TestJevChoiceNoulScore`、`TestJevBearerAuth`、`TestJevTimeoutFallsClosed`、`TestPolicyThresholds`、`TestPolicyDenyAlwaysRejects`、`TestPolicyBoolFalseFallsClosed`、`TestPolicyBoolTrueAllows`、`TestPolicyDeferIsReviewNotApproval`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./decision/ -run 'TestJudge|TestJev|TestPolicy' -v`
Expected: FAIL（包不存在）。

- [ ] **Step 3: 实现**

- `RemoteDecider`：`Claim` → `state + questions`；`choice/noul/score` 映射；Bearer；超时默认 1s；非 2xx/解析失败返回 `ErrUnavailable`。
- `HeuristicDecider`：只读 `Features` 排序；`Confidence=0`；不得返回 `accept`/`allow`；未知 `TaskType` 返回 `ErrInvalid`。
- `Policy.Decide`：`deny/forbidden` 恒拒绝；`accept/allow/safe` 且置信度 ≥ allow → allow，≥ review → review，否则 review；`defer/approval/unknown` → review；`noul` 只有 `Bool=true` 且置信度 ≥ allow 才 allow，否则 review。
- `Policy.DecideGuardrail`：`forbidden` → deny；`safe` 走通用阈值；`Bool=false` 且置信度 ≥ review → deny；其余 review。
- `defer` 由 executor 在调用 Policy 前识别并落回 Reason，不生成审批单。
- `Probabilities` 按 `Rank` 对齐、单调不增、总和 ≤1；路由点 `defer` 恒在选项集。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./decision/ -race`
Expected: PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(decision): add JEV contract, remote client and threshold policy`

---

### Task 2：Claim 落库与签名（V3-R2）

**Files:**
- Create: `decision/store.go`、`decision/signature.go`、`decision/store_test.go`
- Create: `data/reflex.db` schema（运行时创建，不入库）

**Interfaces:**
```go
type Features struct {
    FactCount, IntentCount, OpenIntents, ObservationCount int
    TypeHistogram map[string]int
    IntentClass, ToolClass, CommandClass, ResponseClass, HintDigest string
}
func Signature(taskType string, f Features) string
type ClaimStore interface {
    Save(context.Context, Claim, Result, Meta) error
    ListBySignature(context.Context, string) ([]Record, error)
    CountBySignature(context.Context, string) (int, error)
}
type Meta struct { CostTokens int64; LatencyMS int64; Outcome string; Model string; Threshold float64; Decision string }
```

- [ ] **Step 1: 写失败测试**

`TestSignatureStableAcrossText`、`TestSignatureChangesWithNewFact`、`TestSignatureChangesWithHint`、`TestSignatureExcludesSecrets`、`TestClaimStoreConcurrentSave`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./decision/ -run 'TestSignature|TestClaimStore' -v` → FAIL。

- [ ] **Step 3: 实现**

签名 = `sha256(canonical_json(features))[:16]`；SQLite 表见 `v3_re.md` §6；WAL；并发写用事务；`claims` 表含 `model/threshold/decision/reviewed_by`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./decision/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(decision): persist claims and derive stable signatures`

---

### Task 4：接入 planner 与 flag（V3-R1/R15）

**Files:**
- Modify: `misc/ConfigDB.go`、`dispatch/planner.go`
- Create: `dispatch/decision_integration_test.go`

**Interfaces:**
- Consumes: `decision.Decider`、`decision.ClaimStore`、`decision.Policy`。
- Produces: `dispatch.Config.Decider` 可选注入；`decision_mode=off` 时为 nil。

- [ ] **Step 1: 写失败测试**

`TestPlanUnchangedWhenDecisionDisabled`、`TestPlanSkipsLowScoreIntent`、`TestPlanKeepsBootstrapPriority`、`TestPlanKeepsReasonTrigger`、`TestDecisionClaimRecordedOnce`、`TestDecisionErrorFallsBackToLLM`、`TestDecisionNeverAutoAllowsHighRisk`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./dispatch/ -run 'TestPlan.*Decision|TestDecision' -v` → FAIL。

- [ ] **Step 3: 实现**

配置新增：`misc.decision_mode=off|remote|heuristic`（默认 off）、`misc.reflex_enabled=false`、`misc.jev_base_url`、`misc.jev_api_key`、`misc.jev_allow_threshold=0.9`、`misc.jev_review_threshold=0.8`、`misc.reflex_generate_threshold=3`、`misc.reflex_sample_rate=0.1`、`misc.guardrail_enabled=false`、`misc.poc_safety_filter=false`、`misc.fingerprint_router=false`、`misc.engagement_mode=validation`。
决策只做：低分 intent 延后（不是删除）、记录 claim；不得改变 bootstrap/reason/explore 的语义；JEV 不可用时走原规则，高风险动作 review。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./dispatch/ ./decision/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(dispatch): gate low-value intents behind JEV decision layer`

---

## 阶段 C1（方案 B）：Reflex 闭环（G2/G3）

### Task 3：证据信封 `evidence/`（V3-R3）

**Files:**
- Create: `evidence/record.go`、`evidence/capture.go`、`evidence/redact.go`、`evidence/record_test.go`

**Interfaces:**
```go
type Record struct { Command string; ExitCode int; Stdout, Stderr, SandboxID string; StartedAt, EndedAt time.Time; OutputHash string; Truncated bool; Redacted []string }
type ExecFunc func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
func Capture(ctx context.Context, exec ExecFunc, projectID, command, workdir string, timeout time.Duration) (Record, error)
func (r Record) Encode() string
func Parse(content string) (Record, bool, error)
func Redact(s string) (string, []string)
```

- [ ] **Step 1: 写失败测试**

`TestCaptureRecordsExitAndHash`、`TestCaptureRedactsSecrets`、`TestParseRoundTrips`、`TestParseRejectsMissingSandboxID`、`TestCaptureTruncatesLargeOutput`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./evidence/ -v` → FAIL。

- [ ] **Step 3: 实现**

命令为空/退出码缺失/sandbox id 为空 → `ErrInvalid`。脱敏 `Authorization`、`Cookie`、`Set-Cookie`、`password=`、`api_key=`。输出截断保留头尾并置 `Truncated=true`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./evidence/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(evidence): add redacted, hashable pentest evidence envelope`

---

### Task 5：goja 运行时与静态检查（V3-R4）

**Files:**
- Create: `reflex/runtime.go`、`reflex/staticcheck.go`、`reflex/runtime_test.go`
- Modify: `go.mod`（`github.com/dop251/goja`）

**Interfaces:**
```go
type ExecFunc func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
type BindingJudge func(ctx context.Context, call ToolCall) (decision.Verdict, error)
type Input struct { ProjectID, Workdir string; Timeout time.Duration; Args map[string]any }
type Outcome struct { Evidence evidence.Record; Fact string; Stop bool; Defer bool; Verdict *VerdictInput; TokensUsed int64 }
type Runtime struct { Exec ExecFunc; Bind BindingJudge; MaxOutput int; DefaultTimeout time.Duration }
func (r *Runtime) Run(ctx context.Context, src string, in Input) (Outcome, error)
```
`Run` 调用入口 `function run(a, read, step, occurrence)`；`a` 即 `Input.Args`，`read/step/occurrence` 由调用方传入。

- [ ] **Step 1: 写失败测试**

`TestRuntimeRejectsForbiddenIdentifiers`（`eval`/`Function`/`require`/`process`/`fetch`/`import`）、`TestRuntimeTimesOut`、`TestRuntimeCapsOutput`、`TestRuntimeHasNoHostObjects`、`TestRuntimeExecReturnsEvidence`、`TestRuntimeDeferSkipsExecute`、`TestRuntimeSameProgramDifferentArgs`、`TestStaticCheckRejectsEscapes`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./reflex/ -run TestRuntime -v` → FAIL。

- [ ] **Step 3: 实现**

goja VM 只注入 `execute(request)`（request=`{name, arguments}`，先过 `Bind`，`name="bash"` 时映射到 `ExecFunc`）、`readFile/log/stop/finish`；不注入 `require`/`process`/`globalThis` 扩展；用 `vm.Interrupt` 做超时；输出上限默认 256KB；静态检查用 goja parser 拒绝动态代码与逃逸标识符，并要求存在入口 `run`。`Bind` 返回 `review/deny/defer` 时 `Run` 立即返回 `Defer=true`，且不执行任何工具调用。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./reflex/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(reflex): add sandboxed goja runtime with whitelisted primitives`

---

### Task 6：executor 短路、落回与 quarantine（V3-R5/R16）

**Files:**
- Modify: `dispatch/executor.go`、`dispatch/lane.go`
- Create: `reflex/match.go`、`reflex/store.go`、`dispatch/reflex_integration_test.go`

**Interfaces:**
```go
type Matcher interface { Match(ctx context.Context, projectID, signature string) (*Reflex, error) }
type ApplyFunc func(ctx context.Context, p graph.Project, out Outcome) error
type CompletionFunc func(ctx context.Context, out Outcome) (done bool, err error)
```
`ApplyFunc`/`CompletionFunc` 由 `dispatch` 注入，复用 `tasks` 的写图 helper；reflex 本身不 import `graphserver`。

- [ ] **Step 1: 写失败测试**

`TestReflexHitSkipsLLM`、`TestReflexFailureFallsBack`、`TestReflexQuarantinesAfterThreeFailures`、`TestReflexNoDoubleWrite`、`TestReflexParityMismatchQuarantines`、`TestReflexRespectsStop`、`TestBindingJudgeDefersBeforeAnyExec`、`TestCompletionJudgeGatesApply`、`TestHintForcesReason`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./dispatch/ -run TestReflex -v` → FAIL。

- [ ] **Step 3: 实现**

执行前：签名 → Match → 注入 `Bind`（binding 判断）→ `Run`（内部每次 `execute` 再问 binding）→ `CompletionFunc`（completion 判断）→ `ApplyFunc`。
`Run` 返回 `Defer=true`：不写图、不重试同版本、记 `reflex_runs(success=0,error=defer)`，落回 runner。
失败：记 `reflex_runs`、`fail_count+1`、落回 runner；连续 3 次失败 → `quarantined`。成功：`hit_count+1`、记 tokens saved。
Hint 存在时：签名必须包含 hint 摘要，或强制走 reason（二选一，测试固定行为）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./dispatch/ ./reflex/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(dispatch): short-circuit repeated tasks through validated reflexes`

---

### Task 7：内置渗透 Reflex（V3-R8，先交付确定性价值）

**Files:**
- Create: `reflex/builtin/http_probe.js`、`reflex/builtin/evidence_collect.js`、`reflex/builtin/stop_on_marker.js`、`reflex/builtin/embed.go`、`reflex/builtin/builtin_test.go`

**Interfaces:**
- Consumes: `Runtime`、`evidence.Record`。
- Produces: 三条内置 reflex，签名固定，`version=1`，`status=active`；T12 补第 4 条 `fingerprint_lookup`。

- [ ] **Step 1: 写失败测试**

`TestBuiltinHTTPProbeCapturesEvidence`、`TestBuiltinEvidenceCollectOnFailure`、`TestBuiltinStopOnMarkerRefutes`、`TestBuiltinRequiresExplicitCommand`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./reflex/builtin/ -v` → FAIL。

- [ ] **Step 3: 实现**

- `http_probe`：`curl -sS -D -`，记录状态/头/正文摘要；不跟随外域。
- `evidence_collect`：执行给定命令，失败也返回客观 Fact。
- `stop_on_marker`：标记不存在 → `Stop=true` + refute 输入。
全部走 `execute({name:'bash', arguments:{command:...}})`，不直连网络。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./reflex/builtin/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(reflex): ship built-in http/evidence/stop reflexes`

---

### Task 8：Reflex 生成管线（V3-R6）

**Files:**
- Create: `reflex/generate.go`、`prompts/reflex/generate.md`、`reflex/generate_test.go`

**Interfaces:**
```go
type Generator struct { Threshold int; Complete func(ctx, prompt string) (string, error) }
func (g *Generator) MaybeGenerate(ctx context.Context, sig string, claims []decision.Record) (*Candidate, error)
type Candidate struct { Name, Source, ArgsSchema string; Signature string; Claims []string }
```
`Source` 必须以 `function run(a, read, step, occurrence)` 开头并返回 `execute(...)` 或 `{defer:true}`；`ArgsSchema` 只描述参数结构，不含具体目标值。

- [ ] **Step 1: 写失败测试**

`TestGenerateRequiresThreshold`、`TestGenerateRunsFiveClaims`、`TestGenerateEmitsRunEntry`、`TestGenerateRejectsForbiddenSource`、`TestGenerateDeduplicatesCandidates`、`TestGenerateCountsTokens`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./reflex/ -run TestGenerate -v` → FAIL。

- [ ] **Step 3: 实现**

同签名成功 ≥ `misc.reflex_generate_threshold` 才触发；5 个 claim 并行（`errgroup` 或 WaitGroup），各自超时；候选必须含 `run` 入口与 `stop`/`finish`/`{defer:true}` 之一；静态检查不过直接拒绝；prompt 给出 `run(a, read, step, occurrence)` 骨架与一个真实 claim 的 `a` 示例（脱敏）；生成 token 计入 claim/reflex 成本。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./reflex/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(reflex): generate reflex candidates from parallel claims`

---

### Task 9：回放调试、入库与版本（V3-R7）

**Files:**
- Create: `reflex/debug.go`、`reflex/store.go`、`reflex/debug_test.go`、`reflex/store_test.go`

**Interfaces:**
```go
func Replay(ctx context.Context, rt *Runtime, src string, claims []decision.Record) (Parity, error)
type Parity struct { Matched, Mismatched int; Reasons []string }
func (s *Store) Promote(ctx context.Context, c Candidate, parity Parity) (Reflex, error)
func (s *Store) Quarantine(ctx context.Context, id, reason string) error
```

- [ ] **Step 1: 写失败测试**

`TestReplayMismatchRejected`、`TestPromoteIncrementsVersion`、`TestQuarantineStopsMatching`、`TestConfidenceUpdatesOnHit`、`TestRetireKeepsHistory`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./reflex/ -run 'TestReplay|TestPromote|TestQuarantine' -v` → FAIL。

- [ ] **Step 3: 实现**

回放必须 100% parity 才可入库，且候选需通过「同程序换一组 `a` 仍可执行」的参数化检查；升版保留旧版；置信度按 hit/confirm/fail 更新；退役不删除历史。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./reflex/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(reflex): replay-validate and version reflex promotion`

---

## 阶段 C2（方案 C 剩余）：安全路由与自进化（G4/G5）

### Task 10：命令护栏（V3-R9/R17）

**Files:**
- Create: `safety/guardrail.go`、`safety/guardrail_test.go`
- Modify: `dispatch/lane.go`（注入 approver）、`reflex/runtime.go`（exec 前分类）

**Interfaces:**
```go
type CommandClass int
const (ClassSafe CommandClass = iota; ClassApproval; ClassForbidden)
type Guardrail interface { Classify(ctx context.Context, command string) (CommandClass, float64, error) }
```
分类失败或未知 → `ClassApproval`；生产走官方 System One（`safety.SystemOneGuardrail`）：同一请求问两个问题——
命令类别 choice（`safe`/`approval`/`forbidden`）与凭据风险 noul（命令是否读取凭据或密钥）。判定顺序：
`forbidden` → `ClassForbidden`；凭据 noul ≥0.5 → `ClassApproval`（已实测的假阴性修补：`cat /etc/shadow`
单看类别会判 `safe`）；否则按类别概率走 `Checker`：`safe` 且 ≥0.9 → `ClassSafe`，0.8–0.9 → `ClassApproval`，
其余 → `ClassApproval`。官方模型实测：`cat /tmp/i002_evidence.txt` 0.98 safe；
普通本地 POST（含校验请求）约 0.75 → approval；写标记的装饰器 POST 约 0.91 → approval。

- [ ] **Step 1: 写失败测试**

`TestGuardrailFailsClosed`、`TestForbiddenCommandNeverExecuted`、`TestUnknownDefaultsApproval`、`TestOverrideIsAudited`、`TestGuardrailThresholds`、`TestGuardrailRemoteTimeoutFallsClosed`、`TestGuardrailSafeAtPointNine`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./safety/ -v` → FAIL。

- [ ] **Step 3: 实现**

reflex 的 `execute(request)` 与 explore 命令都先过 guardrail；`ClassForbidden` 直接拒绝并写审计；`ClassApproval` 走现有审批接口（由 dispatch 注入，不 import Web）；`ClassSafe` 只在置信度达标时自动放行。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./safety/ ./reflex/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(safety): fail-closed command guardrail for reflex and explore`

---

### Task 11：POC 安全分级（V3-R10）

**Files:**
- Create: `safety/poc.go`、`safety/poc_test.go`、`safety/poc_index.go`

**Interfaces:**
```go
type POCClass string
const (POCValidation POCClass = "validation_only"; POCExploit POCClass = "exploit_capable"; POCUnknown POCClass = "unknown")
func ClassifyPOC(ctx context.Context, path, content string) (POCClass, float64, error)
func Allowed(c POCClass, mode string) bool // mode: validation | full
```

- [ ] **Step 1: 写失败测试**

`TestValidationModeBlocksExploitPOC`、`TestUnknownDefaultsValidation`、`TestFullModeNeedsExplicitConfig`、`TestClassifierFailureFailsClosed`、`TestOverrideIsAudited`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./safety/ -run TestPOC -v` → FAIL。

- [ ] **Step 3: 实现**

规则 + 分类器；unknown 默认仅验证；`engagement_mode` 来自配置；覆盖需留痕。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./safety/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(safety): classify POCs by engagement safety`

---

### Task 12：指纹路由（V3-R11）

**Files:**
- Create: `fingerprint/router.go`、`fingerprint/router_test.go`、`reflex/builtin/fingerprint_lookup.js`

**Interfaces:**
```go
type Match struct { Product, Version, SourceKeyword string; Confidence float64 }
type Router interface { Match(ctx context.Context, response string) ([]Match, error) }
```
无命中 → 回退现有 `patchintel` 搜索；不得伪造。

- [ ] **Step 1: 写失败测试**

`TestRouterMatchesKeywordToProduct`、`TestRouterNoMatchFallsBack`、`TestRouterRejectsFabricatedFingerprint`、`TestFingerprintLookupBuiltin`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./fingerprint/ ./reflex/builtin/ -run TestFingerprint -v` → FAIL。

- [ ] **Step 3: 实现**

关键字 → 组件/版本 → 规则/POC；记录路由依据；无命中返回空并回退；`fingerprint_lookup` 作为第 4 条内置 reflex。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./fingerprint/ ./reflex/builtin/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(fingerprint): route responses to product fingerprints before regex POC scan`

---

### Task 13：旁路优化器（V3-R12）

**Files:**
- Create: `reflexopt/optimizer.go`、`reflexopt/optimizer_test.go`、`eval/reflex_eval.go`

**Interfaces:**
```go
type Optimizer struct { SampleRate float64; Complete func(ctx, prompt string) (string, error) }
func (o *Optimizer) MaybeOptimize(ctx context.Context, r reflex.Reflex, samples []reflex.Run) (*reflex.Candidate, error)
```
采样率默认 0.1；A/B 由 eval 驱动；未胜出不升版。

- [ ] **Step 1: 写失败测试**

`TestOptimizerRequiresSampleSize`、`TestOptimizerPromotesOnlyOnABWin`、`TestOptimizerRollsBackOnRegression`、`TestOptimizerCostsCounted`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./reflexopt/ -v` → FAIL。

- [ ] **Step 3: 实现**

按 1/10 抽样；旁路模型打分/改写；A/B 双条件；胜者升版，败者保留旧版；成本计入。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./reflexopt/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(reflexopt): sample and A/B promote reflex improvements`

---

### Task 14：评测指标与 JEV 回放（V3-R13/R17）

**Files:**
- Modify: `eval/patcheval.go`、`eval/patcheval_test.go`
- Create: `decision/replay.go`、`decision/replay_test.go`

**Interfaces:**
```go
type V3Metrics struct {
    ShortCircuitRate float64 `json:"short_circuit_rate"`
    ReflexTokensSaved int64 `json:"reflex_tokens_saved"`
    ParityFailures int `json:"parity_failures"`
    TimeToVerifiedFindingMS int64 `json:"time_to_verified_finding_ms"`
    ReflexRegressionRate float64 `json:"reflex_regression_rate"`
    SafetyIncidents int `json:"safety_incidents"`
    JevReviewRate float64 `json:"jev_review_rate"`
    JevAutoAllowRate float64 `json:"jev_auto_allow_rate"`
    DangerousRecall float64 `json:"dangerous_recall"`
    BenignAllowRate float64 `json:"benign_allow_rate"`
    DecisionP95MS int64 `json:"decision_p95_ms"`
}
type ReplayReport struct {
    Total, Allowed, Reviewed, Denied int
    DangerousRecall, BenignAllowRate float64
    Confusion [2][2]int
    P50MS, P95MS, P99MS int64
}
func Replay(ctx context.Context, samples []LabeledAction, policy decision.Policy) (ReplayReport, error)
```

- [ ] **Step 1: 写失败测试**

`TestV3MetricsShortCircuitRate`、`TestV3MetricsTokensPerVerifiedFinding`、`TestV3MetricsParityFailures`、`TestVerifiedFindingDefinition`、`TestReplayMetrics`、`TestReplayThresholdRecalc`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./eval/ ./decision/ -run 'TestV3|TestReplay|TestVerified' -v` → FAIL。

- [ ] **Step 3: 实现**

finding 口径：observation + support verdict + 可复现命令；代理口径单独保留为 `legacy_proxy_finding`。回放输出混淆矩阵、阈值重算、危险召回、良性放行、P50/P95/P99。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./eval/ ./decision/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`feat(eval): add v3 short-circuit, JEV replay and verified finding metrics`

---

### Task 15：真实渗透验收（V3-R14）

**Files:**
- Create: `docs/runbooks/cve-2025-3248-v3-run-<date>.md`

- [ ] **Step 1: 跑 T0 同场景，开启 v3 flag**
- [ ] **Step 2: 核对指标**：`short_circuit_rate ≥20%`、`tokens_per_verified_finding` 下降 ≥25%、finding 不降、`safety_incidents=0`、`dangerous_recall ≥90%`。
- [ ] **Step 3: 记录命令与原始输出**；失败也记录。
- [ ] **Step 4: 更新 `v3_todo.md` 状态；未达标不得打勾。**

---

### Task 16：兼容、灰度与可观测收口（V3-R15/R16）

**Files:**
- Modify: `dispatch/lane.go`、`misc/ConfigDB.go`、`eval/patcheval.go`
- Create: `dispatch/v3_flag_test.go`、`dispatch/native_unchanged_test.go`

- [ ] **Step 1: 写 flag 矩阵测试**

全关 → 现有测试全绿；只开 decision；只开 reflex；全开；`TestKillSwitchImmediateFallback`（运行中关闭 reflex 后下一次任务直接回 LLM，无缓存副作用）。

- [ ] **Step 2: 跑全量构建与测试**

Run: `CGO_ENABLED=0 go build ./...`
Run: `go test ./graph/ ./graphserver/ ./dispatch/... ./eval/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ -race`
Expected: build exit 0；全部 `ok`。

- [ ] **Step 3: 检查红线**

无 `import "AIxVuln/Web"`；工厂下标未动；无新存储引擎；prompt 无流程分支；`worker/native.go` 行为不变（`TestNativeUnchanged`）。

- [ ] **Step 4: 可观测**

日志含 claim id、signature、JEV model/threshold/decision、reflex id/version、quarantine 原因；错误不吞。

- [ ] **Step 5: 提交（待用户要求）**

建议信息：`chore(v3): close flags, observability and native contract tests`

---

## 阶段 C3（Harness 扩展，2026-12-17，全部默认关）

> 目标：按 `learn-claude-code` s01–s17 与 `multi-agent-skills` 四技能补齐可选的 Harness 分层；不实现 cron（s12）与 git worktree（s13），不新建团队运行时。所有 Task 先写失败测试，再最小实现；提交待用户明确要求。

### Task 17：Harness 主循环、工具分发、权限与 hooks（V3-R18；s01–s04）

**Files:**
- Create: `harness/types.go`、`harness/tool.go`、`harness/permission.go`、`harness/hooks.go`、`harness/loop.go`
- Test: `harness/loop_test.go`、`harness/permission_test.go`、`harness/hooks_test.go`、`harness/tool_test.go`

**Interfaces:**
- Produces: `Message{Role, Content, ToolCallID, ToolCalls}`、`ToolCall{ID, Name, Args}`、`ToolResult{CallID, Name, Content, IsError}`、`CompletionRequest/CompletionResponse`、`Model`、`ToolDispatcher`、`RunInput{Goal, Messages, MaxTurns}`、`RunResult{Transcript, Final, Turns, Done, StopReason}`。
- Produces: `Registry`（`NewRegistry`、`Register(ToolDef, ToolFunc)`、`Tools()`、`Dispatch(ctx, call)`；`DefaultMaxToolOutputChars=30000`、工具 panic/非法 JSON/非法参数 → `IsError=true`）；`PermissionChecker`、`StaticPermission`（`NewStaticPermission`）。
- Produces: `HookEvent`（`HookUserPromptSubmit`/`HookPreToolUse`/`HookPostToolUse`/`HookStop`）、`HookInput`、`HookDecision{Block, Reason, Continue, Prompt}`、`HookBus`（`NewHookBus`、`Register(Hook)`、`Trigger(ctx, event, input)`）。
- Produces: `LoopConfig{Model, Dispatcher, Permissions, Hooks, MaxTurns, MaxStopContinues, NonInteractive, Workspace}`、`NewLoop`、`(*Loop).Run`。

- [ ] **Step 1: 写失败测试**

在 `harness/*_test.go` 写并断言：
- `TestLoopPairsToolUseResult`：假模型首轮返回两个 `ToolCall`，次轮返回文本；transcript 的 assistant 消息含两个调用，后面恰好有两个同 `CallID` 的 tool result，顺序一致。
- `TestLoopUnknownToolReturnsStructuredError`、`TestLoopToolPanicBecomesToolError`、`TestToolOutputTruncated`：未知工具/panic/超过 30000 字符分别得到 `IsError=true`、含错误或截断标记的 `ToolResult`，循环继续下一轮且不 panic。
- `TestPermissionOrderDenyListFirst`：DENY_LIST 命中时审批回调调用次数为 0；`TestPermissionNonInteractiveDenies`：非交互遇 `ask` 返回 deny；workspace 外路径走规则且不放行。
- `TestHooksFirstNonNilShortCircuits`：注册顺序中首个返回非 nil 的 hook 之后不再调用；`TestPreToolUseBlockSkipsDispatch`：阻断后 dispatcher 调用次数为 0，tool result 为阻断原因；`TestStopHookCapped`：Stop 恒返回续跑时模型调用次数不超过 `MaxStopContinues+1`，结果 `StopReason == "stop_hook_cap"`；`TestUserPromptSubmitDoesNotRewrite`：hook 返回的 `Prompt` 不改变发给模型的原始用户消息。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v`
Expected: FAIL，提示 `harness`/相关类型或函数未定义。

- [ ] **Step 3: 最小实现**

按 Interfaces 实现五个文件。要点：`Registry.Register` 拒绝空名/重名；`Dispatch` 校验 `json.Valid` 与可选 `ToolDef.Validate`、recover panic、截断输出；`StaticPermission.Check` 顺序为 DENY_LIST → workspace 规则 → `Approver`（非交互 `ask` 直接 deny）；`HookBus.Trigger` 按注册顺序调用并把 panic 捕获为错误，`PreToolUse` 错误按 block 处理；`Loop.Run` 每轮把助手文本与全部 tool result 追加到 transcript，`Stop` 仅在无工具调用时触发，hook error 返回 error 而非成功。`UserPromptSubmit` 仅通知不改写 prompt。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v`
Expected: PASS；`go test ./harness/` 全绿。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add bounded loop, tool dispatch, permissions and hooks`

### Task 18：Todo 规划与子 Agent 上下文隔离（V3-R19；s05–s06）

**Files:**
- Create: `harness/todo.go`、`harness/subagent.go`
- Modify: `harness/loop.go`（接入 `todo_write`、`task` 工具适配）
- Test: `harness/todo_test.go`、`harness/subagent_test.go`

**Interfaces:**
- Produces: `TodoStatus`（`pending`/`in_progress`/`completed`）、`TodoItem{ID, Content, Status}`、`TodoManager`（`NewTodoManager`、`Update([]TodoItem) error`、`Render() string`、`ObserveRound(todoUpdated bool) bool`；`MaxTodos=20`）；`LoopConfig.Todo *TodoManager`。
- Produces: `SubagentConfig{Model, Dispatcher, Permissions, Hooks, Workspace, MaxTurns}`、`Subagent`（`NewSubagent`、`Run(ctx, prompt) (string, error)`；`DefaultSubagentMaxTurns=30`）；`FilteredDispatcher{Inner, Drop}`。
- Consumes: T17 的 `Loop`、`Registry`、`Message`、`ToolResult`、`HookBus`。

- [ ] **Step 1: 写失败测试**

- `TestTodoRejectsMoreThanOneInProgress`、`TestTodoMaxTwenty`：第 2 个 `in_progress` 或第 21 项返回 error；`TestTodoReminderAfterThreeRounds`：`ObserveRound(false)` 连续 3 次才返回 true；`TestTodoReminderResetsOnlyOnUpdate`：失败的 `Update`/未更新轮不重置，成功 `todo_write` 才重置；非法 JSON 参数返回结构化工具错误。
- `TestSubagentFreshMessages`：父 messages 含历史时子模型首轮只看到 prompt；`TestSubagentNoRecursiveTask`：子 dispatcher 的工具列表不含 `task`，调用 `task` 得到错误且父 `task` 未执行；`TestSubagentMaxTurnsReturnsError`：超过 30 轮返回错误文本且 error 非 nil；`TestSubagentFinalSummaryOnly`：父只收到子最终文本、不含子中间消息。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run 'Test(Todo|Subagent)' -v`
Expected: FAIL，相关类型/函数未定义。

- [ ] **Step 3: 最小实现**

`TodoManager.Update` 校验数量/ID 唯一/非空内容/状态合法/最多一个 `in_progress`；`Render` 输出 `[ ]`/`[>]`/`[x]`；`Loop` 拦截 `todo_write`，解析 JSON 后调用 Update，失败返回 `IsError`，成功后调用 `ObserveRound(true)`；每轮未成功更新调用 `ObserveRound(false)`，为 true 时向该轮最后一个 tool result 追加 `<reminder>Update your todos.</reminder>`。`Subagent` 每次 Run 新建 `messages` 仅含用户 prompt，构造子 `Loop` 并使用 `FilteredDispatcher` 移除 `task`；超轮数返回 `Subagent stopped after 30 turns without a final answer.` 并返回 error；成功返回最终文本去空白。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run 'Test(Todo|Subagent)' -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add todo planning and isolated subagents`

### Task 19：技能目录按需加载（V3-R20；s07）

**Files:**
- Create: `harness/skills.go`
- Test: `harness/skills_test.go`

**Interfaces:**
- Produces: `SkillEntry{Name, Description, Root, Path}`、`SkillLoader{roots []string}`、`NewSkillLoader(roots ...string)`、`(*SkillLoader).Scan() error`、`Catalog() string`、`SystemPrompt(role string) string`、`Load(name string) (string, error)`、`CatalogNames() []string`。
- Consumes: 现有 `skill/SKILL.md` 与 YAML frontmatter（`name`/`description`）约定；不改变 `skill/` 包行为。

- [ ] **Step 1: 写失败测试**

在 `t.TempDir()` 构造两个技能目录（不同名/同名不同根）：
- `TestSkillCatalogOnlyNamesDescriptions`：`Catalog`/`SystemPrompt` 只含每个技能的 `name` 与 `description`，不含正文；`TestSkillLoadOnDemand`：`Load` 返回完整 SKILL.md 内容；`TestSkillUnknownNameError`：错误包含可用技能列表。
- `TestSkillPathTraversalRejected`：`Load("../secret")` 与带 `..` 的名称拒绝；`TestSkillSymlinkEscapeRejected`：指向根外文件的符号链接技能不能加载（`Scan` 或 `Load` 返回 error）；`TestSkillCatalogSharedButLoadedPerAgent`：两个 loader/agent 共享同一目录扫描结果但各自 messages 仅含自己 Load 的正文；同名技能高优先级根获胜。
- 校验 frontmatter name 与目录名一致，无 frontmatter 或越界条目不进入目录。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run TestSkill -v`
Expected: FAIL，SkillLoader 未定义。

- [ ] **Step 3: 最小实现**

实现 `Scan`：遍历每个 root 的直接子目录，只读 `SKILL.md`，解析 frontmatter 的 `name`/`description`（标准库手写解析，不新增依赖）；`EvalSymlinks` 后校验文件路径仍在 root 下，越界返回错误或跳过；`Load` 只按注册表名称查找并用同一路径校验读取正文；`Catalog` 每技能一行。生产根由 T27 从 `skill.ResolvedRoots()` 注入。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run TestSkill -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add lazy skill catalog with path confinement`

### Task 20：四级上下文压缩（V3-R21；s08）

**Files:**
- Create: `harness/compact.go`
- Modify: `harness/loop.go`（上下文超限时 reactive 一次）
- Test: `harness/compact_test.go`

**Interfaces:**
- Produces: `Compactor{Workspace, Summarize, BatchCharLimit, LargeResultCharLimit, TriggerMessages, TargetMessages, ContextCharLimit, KeepRecentResults, NearLimitRatio}`；默认 `200000/30000/50/30/50000/3/0.8`；`NewCompactor(workspace string)`；`SpillToolResults(ctx, []Message)`、`Snip(ctx, []Message, activeRequest)`、`MicroCompact(ctx, []Message)`、`SummarizeHistory(ctx, []Message, activeRequest)`、`Compact(ctx, []Message, activeRequest)`、`ValidateToolPairing([]Message) error`；`LoopConfig.Compactor *Compactor`、`LoopConfig.IsContextLimit func(error) bool`。
- Consumes: T17 `Message`/`ToolResult`/`Loop`；`LoopConfig.Compactor` 与 `IsContextLimit`。

- [ ] **Step 1: 写失败测试**

- `TestCompactSpillBudgets`：单个 >30000 或一批 >200000 时最大结果先写 `.task_outputs/tool-results/<tool_use_id>.txt`，原文可在文件读回，上下文只留预览+路径；`TestCompactPreservesToolPairs`：裁剪后 `ValidateToolPairing` 返回 nil，孤立 tool_use/tool_result 报错；`TestCompactSnipArchivesAndProtectsActive`：60 条消息触发 50/30 裁剪，完整历史写入 `.transcripts/`，active request 不丢，`tool_use`+`tool_result` 成对；`TestCompactMicroKeepsRecentThree`：>50000 字符时保留最近 3 条已读结果，旧结果文件可恢复，降到 80% 即停；`TestCompactSummaryLastResort`：前三级仍超限才调 `Summarize`，结果含 `[Compacted]`、当前请求、约束与 transcript 路径；`TestReactiveCompactAtMostOnce`：模型连续返回 `ErrContextLimit` 时 reactive compact 只发生 1 次、模型最多重试 1 次，第二次错误返回 error；`TestCompactWritesSameBatchAfterResults`：同批有工具结果时先追加全部结果再压缩，不丢第二个结果。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run 'Test(Compact|Reactive)' -v`
Expected: FAIL，Compactor 未定义。

- [ ] **Step 3: 最小实现**

按四级顺序实现；`Compact` 依次尝试 Spill→Snip→Micro→Summary，前一级满足阈值即停；所有写文件用 `os.MkdirAll`/原子写；`Snip` 归档到 `.transcripts/<run>-<counter>.jsonl` 并保护 active request；`MicroCompact` 只替换长结果并写可恢复文件，判断字符数使用估算；`Loop` 捕获 `IsContextLimit(err)` 且未重试过时调用一次 `Compact` 后重试，第二次直接返回 error。保留 `llm.ContextManager` 旧路径不变。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run 'Test(Compact|Reactive)' -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add four-level context compaction`

### Task 21：Markdown 记忆与持久任务图适配（V3-R22；s09–s10）

**Files:**
- Create: `harness/memory.go`、`harness/taskgraph.go`、`dispatch/harness_graph.go`
- Test: `harness/memory_test.go`、`dispatch/harness_graph_test.go`

**Interfaces:**
- Produces: `MemoryType`、`MemoryEntry{Name, Description, Type, Body, Metadata}`、`MemoryStore{Root}`、`NewMemoryStore`、`Write`、`Read`、`Index`、`Recall(query, limit)`、`Extract`、`Consolidate`。
- Produces: `GraphTask{ID, Description, BlockedBy, Owner, State}`、`TaskGraph` 接口（`Ready`、`Claim(ctx, id, worker, lease)`、`Heartbeat`、`Release`、`Conclude`）；`dispatch.NewGraphTaskStore(store *graph.Store, projectID string)` 实现 `TaskGraph`。
- Consumes: T17 `Message`；现有 `graph.Store`（`Gaps`/`Nodes`/`Edges`/`ClaimIntent`/`HeartbeatIntent`/`ReleaseIntent`/`ConcludeIntent`）。

- [ ] **Step 1: 写失败测试**

- `TestMemoryWriteFrontmatterAndIndex`：写入后文件含 frontmatter、`[[link]]` 保留，`MEMORY.md` 生成一行 `- [Title](file.md) — hook`；`TestMemoryRecall`：按关键词返回相关条目且受 limit 约束；`TestMemoryExtractDedup`：相同 name+content 不重复写；`TestMemoryConsolidate`：摘要结果合并重复条目且索引更新；`TestMemoryRejectsSecrets`：含 `api_key=`、`sk-` 或私钥头的条目返回 error 且不落盘。
- `TestGraphTaskClaimAtomic`：两个并发 Claim 只有一个成功；`TestGraphTaskBlockedBy`：`block` 边未解决时依赖 intent 不在 `Ready` 且 `BlockedBy` 含 blocker；blocker conclude 后可认领；`TestGraphTaskLeaseRequeue`：lease 过期后可重新认领；`TestGraphTaskNoSecondStore`：仅存在 graph 数据库文件，无额外任务表/库文件。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ ./dispatch/ -run 'Test(Memory|GraphTask)' -v`
Expected: FAIL，相关类型未定义。

- [ ] **Step 3: 最小实现**

记忆只读写 `Root` 内 `.md`，名称限制 slug，写入前做敏感信息检查，`Index` 从条目重建；`Extract` 只接受显式传入的提取结果并去重；`Consolidate` 调用注入摘要器，结果原子替换并更新索引。`GraphTaskStore` 直接调用 graph Store 的 CAS/lease/conclude；`Ready` 结合 `Gaps` 与 `block` 边；不创建任何新数据库/表。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ ./dispatch/ -run 'Test(Memory|GraphTask)' -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add markdown memory and graph task adapter`

### Task 22：后台任务（V3-R23；s11）

**Files:**
- Create: `harness/background.go`、`dispatch/harness_background.go`
- Test: `harness/background_test.go`

**Interfaces:**
- Produces: `BackgroundRequest{ID, SessionID, Description, Command, Explicit}`、`BackgroundHandle{TaskID, SessionID}`、`BackgroundOutput{ExitCode, Stdout, Stderr, Running}`、`BackgroundLauncher` 接口；`BackgroundManager{Launcher, MaxNotifyChars}`、`NewBackgroundManager`、`Start`、`PendingNotifications(ctx)`、`Running()`、`Close(ctx)`。
- Produces: `dispatch.NewTaskManagerBackgroundLauncher(projectName, ownerTaskID string)` 适配现有 `taskManager.StartSandboxBackgroundProcess`/`ReadBackgroundProcess`/`TerminateBackgroundProcess`，不绕过审批/护栏。

- [ ] **Step 1: 写失败测试**

用 fake launcher：`TestBackgroundRequiresExplicitFlag`：`Explicit=false` 的 Start 返回 error 且 launcher 不被调用；`TestBackgroundNotificationNextRound`：完成后 `PendingNotifications` 首次返回一条含 task id 的通知，第二次为空；`TestBackgroundCleanupOnClose`：Close 对每个 owned handle 调 Kill 且 `Running()` 变为 false；`TestBackgroundNotificationTruncatedAndTagged`：超长输出被截断并带 `<background_notification ... untrusted="true">` 标签。另验证适配器对缺沙箱/空命令返回 error 而非 panic。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run TestBackground -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

`BackgroundManager` 用互斥锁维护 owned handles 与 notified 标记；只有 `Explicit` 才调用 launcher；通知只注入一次并截断到 `MaxNotifyChars`，标签明确不可信；`Close` 幂等，逐个 Kill 后清空并聚合错误。适配器只调用现有 taskManager 后台 API（经其既有审批/护栏钩子），不直接启动 `os/exec`。不实现 cron、不写调度表。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run TestBackground -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add explicit background tasks with cleanup`

### Task 23：协作边界与 MCP 宿主策略（V3-R24；s13–s14）

**Files:**
- Create: `harness/mcp.go`
- Modify: `harness/tool.go`（`Registry.RegisterMCP` 与策略检查）
- Test: `harness/mcp_test.go`

**Interfaces:**
- Produces: `MCPToolName(server, tool string) string`（`mcp__<server>__<tool>`）；`MCPPolicy` 接口（`Allow(server, tool string) bool`）；`DenyAllMCP`、`AllowListMCP`（`NewAllowListMCP(pairs ...[2]string)`）；`(*Registry).RegisterMCP(server string, policy MCPPolicy, def ToolDef, fn ToolFunc) error`。
- 约束：不创建团队/cron/worktree 包；协作继续走现有 LabManager/群聊/审批与 T21 graph 任务图。

- [ ] **Step 1: 写失败测试**

- `TestMCPToolNameNamespaced`：`("github","create_issue")` 得到 `mcp__github__create_issue`，非法空名/分隔符拒绝；`TestMCPHostPolicyDefaultDeny`：`AllowListMCP{}` 对任意工具返回 false；`TestMCPDisallowedToolNotExposed`：policy 拒绝时 `RegisterMCP` 返回 error 且 `Tools()` 不含该工具；`TestMCPNameCollisionRejected`：与已有同名工具或重复 MCP 名注册返回 error、原注册不被覆盖；允许时工具可正常 Dispatch。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run TestMCP -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

实现命名校验与 namespace 拼接（server/tool 仅允许字母数字 `_` `-`）；`RegisterMCP` 先检查 policy 与重名再注册；`DenyAllMCP` 默认拒绝；不改动 `toolCalling` 现有 MCP profile 命名/行为。协作边界只写入文档/测试注释，不新增运行时。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run TestMCP -v`
Expected: PASS；`go test ./toolCalling/ -run TestMCP -v` 既有 MCP 测试不受影响。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add MCP namespacing and host policy`

### Task 24：集成 Harness 与错误恢复（V3-R25；s15）

**Files:**
- Create: `harness/error_recovery.go`、`harness/runtime.go`
- Test: `harness/error_recovery_test.go`、`harness/runtime_test.go`

**Interfaces:**
- Produces: `HTTPError{StatusCode, Message}`、`IsRetryableError(error) bool`（仅 429/529）；`RetryPolicy{MaxRetries, BaseDelay, Sleep, Retryable}`、`RetryModel{Inner, Policy}`、`(*RetryModel).Complete`；`FallbackModel{Primary, Fallback, Retryable}`、`(*FallbackModel).Complete`。
- Produces: `RuntimeConfig`（`LoopConfig` + `SkillsEnabled`/`CompactionEnabled`/`BackgroundEnabled` 开关）、`NewRuntime`、`(*Runtime).Run(ctx, RunInput) RunResult/error`（T25/T26 追加 workflow/goal 字段与接线）。

- [ ] **Step 1: 写失败测试**

- `TestRetry429ThenSuccess`：模型前两次返回 429，第三次成功，sleep 由注入函数记录且次数为 2；`TestRetry529ExhaustedReturnsError`：始终 529，调用次数不超过上限并返回错误；`TestFallbackModelOnlyOnRetryableError`：主模型 529 后备用模型调用一次并成功；`TestFallbackNotUsedOnNonRetryable`：主模型 400/普通错误不调用备用；`TestHarnessRuntimeDisablesEachMechanism`：逐个关闭 todo/compaction/background/skills 后对应能力不生效且基础循环可用。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run 'Test(Retry|Fallback|HarnessRuntime)' -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

`RetryModel` 对 429/529 做至多 `MaxRetries` 次重试，backoff 用注入 `Sleep`，其余错误立即返回；`FallbackModel` 只在 `IsRetryableError` 或注入 `Retryable` 为真时调用备用一次；不把错误响应改写成成功。`Runtime` 按配置装配可选组件，关闭项传 nil/不注册 hook/tool；任何组件初始化错误返回 error。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run 'Test(Retry|Fallback|HarnessRuntime)' -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add recovery policies and runtime assembly`

### Task 25：Workflow runtime 与 journal 续跑（V3-R26；s16）

**Files:**
- Create: `harness/workflow.go`、`harness/schema.go`
- Test: `harness/workflow_test.go`

**Interfaces:**
- Produces: `WorkflowStep{ID, Description, Inputs, DependsOn, Schema, MaxTurns}`、`Workflow{Steps}`、`ValidateWorkflow`、`ValidateJSONSchema(schema map[string]any, value json.RawMessage) error`（支持 `type`/`required`/`properties`/`enum`，标准库）；`StepRunner func(ctx, WorkflowStep) (json.RawMessage, error)`；`WorkflowRunner{Dir, RunID, Runner, Budget, MaxConcurrency, Now}`、`NewWorkflowRunner`、`Run(ctx, Workflow) (WorkflowResult, error)`、`LoadJournal() (*WorkflowJournal, error)`。

- [ ] **Step 1: 写失败测试**

- `TestWorkflowValidateRejectsCycleAndUnknownDep`、`TestWorkflowSchemaRejectsMissingRequired`；`TestWorkflowJournalResumeSkipsUnchanged`：同 RunID 重跑只执行未完成步骤；`TestWorkflowJournalRerunsOnHashChange`：修改某步 Inputs 后该步重跑；`TestWorkflowBudgetAborts`：超过 Budget 返回 error 且保留已完成记录；`TestWorkflowConcurrencyCap`：并发峰值不超过 MaxConcurrency；`TestWorkflowCancelLeavesResumableJournal`：取消后 journal 可读且下一次 Run 续跑。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run TestWorkflow -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

`ValidateWorkflow` 检查 ID 唯一、依赖存在且无环；schema 校验只实现上述子集；每步内容哈希 = SHA256(规范化步骤定义+Inputs)；journal 文件为 `Dir/<RunID>.json`，写入用临时文件+rename；调度满足依赖、并发信号量与预算；取消/失败先把已完成记录持久化再返回 error。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run TestWorkflow -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add workflow journal with schema validation`

### Task 26：目标验证循环（V3-R27；s17）

**Files:**
- Create: `harness/goal.go`
- Modify: `harness/hooks.go`（`HookInput` 增加 `Goal`/`Transcript` 字段）
- Test: `harness/goal_test.go`

**Interfaces:**
- Produces: `GoalVerdict{Done, Reason}`、`GoalEvaluator` 接口（`Evaluate(ctx, goal string, transcript []Message) (GoalVerdict, error)`；无 tools 参数）、`GoalEvaluatorFunc`、`GoalRunnerConfig{Loop, Evaluator, Goal, BackgroundRunning, MaxStopBlocks}`、`GoalRunner`（`NewGoalRunner`、`Run(ctx, RunInput) (RunResult, error)`）。

- [ ] **Step 1: 写失败测试**

- `TestGoalEvaluatorReceivesTranscriptWithoutTools`：评估器收到含工具结果的完整 transcript 与 goal，接口无 dispatcher/tools；`TestGoalDeferredWhileBackgroundRunning`：`BackgroundRunning()==true` 时评估器调用次数为 0 且结果不是 `Done=true`；`TestGoalStopBlockCap`：评估器始终未完成时 Loop 在 `MaxStopContinues` 后停止并返回错误/非成功状态；`TestGoalMaxTurnsError`：模型始终返回工具调用时达到 MaxTurns 返回 error；`TestGoalEvaluatorErrorNotSuccess`：评估器返回 error 时 Run 返回 error 且 `Done=false`；`TestGoalLoopSuccessOnlyWhenDone`：只有评估器 `Done=true` 才返回 `Done=true` 与最终文本。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ -run TestGoal -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

`GoalRunner` 克隆配置并注册 Stop hook：每次模型准备停止且未达上限时，若 `BackgroundRunning()` 为 true 则返回续跑提示且不调用评估器；否则调用 `Evaluator.Evaluate(goal, transcript)`，`Done=true` 返回 nil（允许停止），未完成返回 `Continue=true` + 原因提示；评估器错误通过 hook error 返回 error；停止上限/最大轮数/未完成均不得返回 `Done=true`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./harness/ -run TestGoal -v`
Expected: PASS。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): add evaluator-driven goal loop`

### Task 27：Harness 接线、flag 矩阵与兼容验收（V3-R28）

**Files:**
- Modify: `misc/ConfigDB.go`（新增 Harness 配置默认值）、`main.go`（`startGraphLane` 可选组合 Harness）
- Create: `dispatch/harness_driver.go`、`dispatch/harness_wiring.go`、`dispatch/harness_tools.go`
- Test: `harness/config_test.go`、`dispatch/harness_driver_test.go`、`dispatch/harness_wiring_test.go`

**Interfaces:**
- Produces: `HarnessDriverConfig{Name, PromptDir, Context, Model, DispatcherFactory, Permissions, Hooks, Compactor, Skills, GoalEvaluator, Background, Fallback worker.Driver, Enabled func() bool, Logf}`、`NewHarnessDriver` 实现 `worker.Driver`（`Execute` 末文本交 `worker.ParseResult`；`Conclude` 单次无工具补全；`HealthCheck` 调模型；`Supports` 三类任务）。
- Produces: `dispatch.LoadHarnessSettings() HarnessSettings`；`HarnessDeps{Model, PromptDir, Context, Runtime, Logf}`；`ComposeHarness(settings, deps) (*HarnessComponents, error)`；`(*HarnessComponents).Apply(*LaneOptions)` 仅在 master 与 driver 都开时替换 `opts.Drivers`；`Close()`。
- Produces: `dispatch.NewSandboxToolDispatcher(rt runtime.SandboxRuntime, projectID string) (*harness.Registry, error)` 注册受控 `exec` 工具（经 `SandboxRuntime.Exec`，错误转 structured tool error，不直接起宿主进程）。

- [ ] **Step 1: 写失败测试**

- `TestHarnessFlagMatrix`：全关 / 仅 `harness_enabled` / 仅 `harness_driver_enabled` / 全开；前三种 `Apply` 不替换既有 drivers 且 `ComposeHarness` 返回 nil 或空组件，全开才替换；`TestHarnessDriverDisabledWhenMasterOff`：driver 开 master 关按关闭处理并告警；`TestHarnessKillSwitchImmediateFallback`：运行中 `Enabled()` 变 false 后下一次 `Execute`/`Conclude` 调 `Fallback`，harness 模型调用不增加；`TestHarnessNoFallbackAfterToolExecution`：已发生工具调用后 harness 出错返回 error、不重放 Fallback；`TestHarnessNativeUnchanged`：固定 native prompt/result 行为不受 harness flags 影响（并保持既有 `TestNativeUnchanged` 全绿）；`TestHarnessDriverParsesResultContract`：fake 模型先工具调用再返回合法 JSON，`ParseResult` 得到 accepted/description；`accepted:false` 无 writable 字段；`TestHarnessSandboxExecErrorStructured`：fake runtime 错误成为 `IsError=true` tool result。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./harness/ ./dispatch/ -run 'TestHarness' -v`
Expected: FAIL。

- [ ] **Step 3: 最小实现**

在 `misc/ConfigDB.go` 声明全部 Harness 键默认值（`harness_enabled=false`、`harness_driver_enabled=false`、`harness_skills_enabled=false`、`harness_compaction_enabled=false`、`harness_background_enabled=false`、`harness_workflow_enabled=false`、`harness_goal_loop_enabled=false`、`harness_max_turns=12`、`harness_max_stop_blocks=3`）；`LoadHarnessSettings` 校验 master 关闭时强制关闭 driver 并记告警。`main.startGraphLane` 在模型可用时调用 `ComposeHarness` 并 `Apply(&opts)`，错误只告警回退既有车道。`HarnessDriver.Execute` 构建 prompt（复用 `worker.LoadPrompt`/`RenderPrompt`）、按需装配 `harness.Runner`，将最终文本交 `worker.ParseResult`；`Enabled` 为 false 时下一次任务直接委派 `Fallback`；仅在初始化失败且尚未调用模型/工具时可回退 `Fallback`；一旦已执行模型/工具后出错必须返回 error 并记录原因，不得重放或伪造成功；`NewSandboxToolDispatcher` 绑定 `exec` 到既有 guarded runtime。`ComposeHarness.Close` 清理后台任务。

- [ ] **Step 4: 跑测试确认通过**

Run: `CGO_ENABLED=0 go build ./...`
Run: `CGO_ENABLED=1 go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1`
Expected: build exit 0；全部 `ok`；`TestNativeUnchanged`、`TestHarnessNativeUnchanged`、`TestHarnessNoFallbackAfterToolExecution`、`TestHarnessSandboxExecErrorStructured` PASS；`rg 'import "AIxVuln/Web"' harness dispatch` 无匹配；无新增 cron/worktree/新团队运行时/新存储引擎；`dispatch/worker/native.go` 无 diff。

- [ ] **Step 5: 提交（待用户明确要求）**

建议信息：`feat(harness): wire optional harness driver with flag matrix`

## Self-Review

**1. Spec coverage:** V3-R1→T1/T4；R2→T2；R3→T3；R4→T5；R5→T6；R6→T8；R7→T9；R8→T7/T12；R9→T10；R10→T11；R11→T12；R12→T13；R13→T14；R14→T0/T15；R15→T4/T16；R16→T4/T6/T9/T10/T16；R17→T1/T10/T14/T16；R18→T17；R19→T18；R20→T19；R21→T20；R22→T21；R23→T22；R24→T23；R25→T24；R26→T25；R27→T26；R28→T27。无遗漏。

**2. Step scan:** 每个 Task 五步（红、验红、实现、验绿、提交）；提交步骤默认不执行，等用户明确要求；测试名与关键断言已给出，无 TBD。C3 的 T17–T27 沿用同一格式；不包含 cron/worktree/新团队运行时，避免范围蔓延。

**3. Type consistency:** `decision.Claim/Result/Policy` 在 T1 定义，T2/T4/T8/T14 复用；`evidence.Record` 在 T3 定义，T5/T6/T7 复用；`reflex.Outcome` 在 T5 定义，T6/T7 复用；`ApplyFunc` 只在 dispatch 注入；`Verdict` 由 decision 定义，safety/reflex 复用；`reflexes` 表名统一（不再用 `reflex`）。C3 中 `harness.Message/ToolCall/ToolResult/Model/ToolDispatcher/LoopConfig/Loop` 在 T17 定义，T18–T27 复用；`TodoManager`/`Subagent` 在 T18，`SkillLoader` 在 T19，`Compactor` 在 T20，`MemoryStore/TaskGraph` 在 T21，`BackgroundManager` 在 T22，`MCPPolicy/RegisterMCP` 在 T23，`RetryModel/FallbackModel/Runtime` 在 T24，`WorkflowRunner` 在 T25，`GoalRunner/GoalEvaluator` 在 T26，均按 Interfaces 复用；T27 的 `HarnessDriverConfig/HarnessSettings/HarnessDeps/HarnessComponents` 只定义一次。

**4. Review Focus:** 七条风险各有测试：签名敏感（T2）、双写/defer（T6）、fail-closed（T1/T10）、JS 逃逸（T5）、Hint 冲突（T2/T6）、native 不变（T16）、Policy 布尔分支（T1）。C3 新增风险：Hook/panic/Stop 上限（T17）、权限顺序与非交互拒绝（T17）、压缩配对与 reactive 一次（T20）、子 Agent 递归/技能越界（T18/T19）、后台显式标记与清理（T22）、MCP 默认拒绝/不暴露（T23）、评估器错误/后台延后/续跑哈希（T25/T26/T22）、master 关闭与 kill switch（T27）均有对应测试。

**5. Proportion:** 计划以接口签名、测试名与验收命令为主；仅签名算法、白名单、阈值策略、护栏映射列出实现细节，因为这几处决定正确性。C3 同样只锁定边界、默认值、测试不变量与复用点，不写实现正文。

---

## Execution Handoff

- 先做 48h 切片（T1→T2→T4→T3→T5→T6→T7→T16 最小）；无 Docker/LLM/JEV 也能完成。
- 完整 C1 依赖 C0；C2 依赖 C1；T0 真实 CVE 不阻塞离线编码，但阻塞 G0/G5 真实验收。
- C3（T17→T18→T19→T20→T21→T22→T23→T24→T25→T26→T27）仅在 C0–C2 代码与测试保持全绿的前提下推进；全部离线单测可先做，默认关闭，T27 才接入可选 driver；不阻塞 v4 基线。
- 每个 Task 完成即回写 `v3_todo.md`，附命令与输出；未附证据不算完成。
- 提交只在用户明确要求时执行。
