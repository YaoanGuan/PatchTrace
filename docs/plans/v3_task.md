# PatchTrace v3 实施计划：JEV 决策 × Reflex 自进化（v3_task）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
> **Goal:** 在现有图调度车道上外挂 JEV 决策层与 reflex 短路层，让重复渗透动作复用程序化经验，降低 token 与到达验证的时间，同时保持证据质量。
> **Architecture:** `decision/` 产出判断、claim 与阈值裁决；`evidence/` 统一证据信封；`reflex/` 执行程序化经验并返回 Outcome；`dispatch` 在 planner 后加闸门、在 executor 前匹配，失败落回；`safety/`、`fingerprint/`、`reflexopt/` 提供护栏、路由与自进化；`eval/` 负责对照度量。
> **Tech Stack:** Go 1.24、`modernc.org/sqlite`、`github.com/dop251/goja`、现有 `graph`/`graphserver`/`dispatch`/`eval`、远程 JEV/Facader HTTP 服务。
> **Spec:** `docs/plans/v3_re.md`（本计划逐条实现 V3-R1…R17）；阶段说明见 `docs/plans/v3_方案.md`。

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

## Review Focus

1. **签名碰撞**：新增 fact/hint 后签名不变，导致新态势被短路 → T2 必须有「签名对图变化与 Hint 敏感」测试。
2. **部分执行后失败 / defer 重试**：reflex 已执行命令但写图前失败，落回 LLM 造成双写；`defer` 后同任务内重试同一版本造成循环 → T6 必须有 no-double-write 与 defer-once 测试。
3. **护栏 fail-open**：JEV 超时/解析失败/低置信度时放行危险命令 → T1 Policy、T10 必须 fail-closed。
4. **JS 逃逸**：通过 `constructor`/`eval`/`import` 拿到宿主对象 → T5 静态检查 + 运行时白名单双保险。
5. **Hint 被短路吞掉**：有 Hint 时 reflex 仍按旧签名命中 → T2/T6 必须把 Hint 纳入签名或强制 reason。
6. **native.go 被误改**：为了「在 driver 里短路」改动一次性补全契约 → T16 用测试固定 `worker/native.go` 行为不变。
7. **Policy 对 noul 误判**：布尔 false 被当成 allow，或布尔 true 永远落 review → T1 必须有 `TestPolicyBoolFalseFallsClosed` 与 `TestPolicyBoolTrueAllows`。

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

## Self-Review

**1. Spec coverage:** V3-R1→T1/T4；R2→T2；R3→T3；R4→T5；R5→T6；R6→T8；R7→T9；R8→T7/T12；R9→T10；R10→T11；R11→T12；R12→T13；R13→T14；R14→T0/T15；R15→T4/T16；R16→T4/T6/T9/T10/T16；R17→T1/T10/T14/T16。无遗漏。

**2. Step scan:** 每个 Task 五步（红、验红、实现、验绿、提交）；提交步骤默认不执行，等用户明确要求；测试名与关键断言已给出，无 TBD。

**3. Type consistency:** `decision.Claim/Result/Policy` 在 T1 定义，T2/T4/T8/T14 复用；`evidence.Record` 在 T3 定义，T5/T6/T7 复用；`reflex.Outcome` 在 T5 定义，T6/T7 复用；`ApplyFunc` 只在 dispatch 注入；`Verdict` 由 decision 定义，safety/reflex 复用；`reflexes` 表名统一（不再用 `reflex`）。

**4. Review Focus:** 七条风险各有测试：签名敏感（T2）、双写/defer（T6）、fail-closed（T1/T10）、JS 逃逸（T5）、Hint 冲突（T2/T6）、native 不变（T16）、Policy 布尔分支（T1）。

**5. Proportion:** 计划以接口签名、测试名与验收命令为主；仅签名算法、白名单、阈值策略、护栏映射列出实现细节，因为这几处决定正确性。

---

## Execution Handoff

- 先做 48h 切片（T1→T2→T4→T3→T5→T6→T7→T16 最小）；无 Docker/LLM/JEV 也能完成。
- 完整 C1 依赖 C0；C2 依赖 C1；T0 真实 CVE 不阻塞离线编码，但阻塞 G0/G5 真实验收。
- 每个 Task 完成即回写 `v3_todo.md`，附命令与输出；未附证据不算完成。
- 提交只在用户明确要求时执行。
