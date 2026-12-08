# PatchTrace v3 执行跟踪（v3_todo）

当前轮次：v3 final review fix wave · 2026-11-29
规格：`v3_re.md`（V3-R1…R17）· 计划：`v3_task.md`（T0…T16）· 阶段：`v3_方案.md`（C0=A / C1=B / C2=C 剩余）

## 0. 下一轮唯一动作

**T6 Step 1：在 `dispatch/reflex_integration_test.go`、`reflex/*_test.go` 写 9 个失败测试。**

```bash
go test ./dispatch/ -run TestReflex -v
```

预期：`FAIL`（`reflex.Matcher`/`ApplyFunc` 未定义、executor 无短路）。把原始输出贴到 §5 T6 证据块。

> 执行纪律：本文件状态只认命令输出。没有「本轮跑过的命令 + 原始输出」，一律记 `未开始`。

## 1. 执行协议

1. 一轮只做一个 Task；做完即回写状态与证据。
2. 每个 Task 走 `红 → 验红 → 实现 → 验绿 → 提交`。
3. **提交只在你明确要求时执行**；默认不运行 `git commit`。
4. 状态词：`未开始` / `进行中` / `阻塞` / `已验收`。
5. `已验收` 门槛：Task 内全部测试 PASS，证据块贴在本文件对应小节。
6. 闸门 G0–G5 任一未过，对应能力不得写「已落地」。
7. 48h 演示切片不替代 G0–G5；演示完成不等于 v3 完成。

## 2. 总览

| Task | 阶段 | 交付 | 对应需求 | 闸门 | 状态 |
|---|---|---|---|---|---|
| T0 | 基线 | CVE-2025-3248 真实跑通 | R14 前置 | G0 | 阻塞（Docker/LLM 未确认） |
| T1 | C0 | `decision/` 契约 + JEV + Policy | R1/R17 | G1 | 已验收 |
| T2 | C0 | claim 落库 + 签名 | R2 | G1 | 已验收 |
| T4 | C0 | planner 闸门 + flag | R1/R15 | G1 | 已验收 |
| T3 | C1 | 证据信封 | R3 | G2 | 已验收 |
| T5 | C1 | goja 运行时 + 静态检查 | R4 | G2 | 已验收 |
| T6 | C1 | executor 短路 + 落回 | R5/R16 | G3 | 已验收 |
| T7 | C1 | 内置 3 条 reflex | R8 | G3 | 已验收 |
| T8 | C1 | reflex 生成管线 | R6 | G3 | 已验收 |
| T9 | C1 | 回放 + 入库 + 版本 | R7 | G3 | 已验收 |
| T10 | C2 | 命令护栏 | R9/R17 | G4 | 已验收（生产接线已落地：ComposeV3 注入 guardrail + logAuditor） |
| T11 | C2 | POC 安全分级 | R10 | G4 | 已验收（包级能力；poc_safety_filter/engagement_mode 保留待 T15/T0） |
| T12 | C2 | 指纹路由 + 第 4 条内置 | R11/R8 | G4 | 已验收（包级能力 + ComposeV3 构造 KeywordRouter 挂到 `ReflexRunner.Router`；runner 尚未消费该字段，`fingerprint_lookup` 经具名内置选择器可达；路由依据持久化保留待 T15/T0） |
| T13 | C2 | 旁路优化器 | R12 | G5 | 已验收 |
| T14 | C2 | 指标 + JEV 回放 | R13/R17 | G4 | 已验收 |
| T15 | C2 | 真实渗透验收 | R14 | G5 | 部分验收（官方 System One 跑通：tokens/finding/safety 达标；short_circuit=0% 不达标；危险召回在线未测，RST fail-closed） |
| T16 | 收口 | 兼容 + 灰度 + 可观测 | R15/R16 | G1–G5 | 已验收 |

> Task 编号沿用 `v3_task.md`（T4 在 T3 之前执行，因为 C0 先于 C1）。

## 3. 48 小时演示切片

> 不依赖 Docker/LLM/JEV，用 fake 跑通「decision 闸门 + claim 审计 + 内置 reflex 短路」。

| 顺序 | Task | 验红/验绿命令 | 状态 |
|---|---|---|---|
| 1 | T1 | `go test ./decision/ -run 'TestJudge|TestJev|TestPolicy' -v` | 已验收 |
| 2 | T2 | `go test ./decision/ -run 'TestSignature|TestClaimStore' -v` | 已验收 |
| 3 | T4 | `go test ./dispatch/ -run 'TestPlan.*Decision|TestDecision' -v` | 已验收 |
| 4 | T3 | `go test ./evidence/ -v` | 已验收 |
| 5 | T5 | `go test ./reflex/ -run TestRuntime -v` | 已验收 |
| 6 | T6 | `go test ./dispatch/ -run TestReflex -v` | 已验收 |
| 7 | T7 | `go test ./reflex/builtin/ -v` | 已验收 |
| 8 | T16 最小 | `CGO_ENABLED=0 go build ./...`；`go test ./decision/ ./evidence/ ./reflex/... ./dispatch/ -race` | 已验收 |

48h 不做：T8、T9、T10–T15、T0。演示完成只过 `G-demo`，不代表 G0–G5。

## 4. 闸门

| 闸门 | 条件 | 过闸证据 |
|---|---|---|
| G-demo | 48h 切片 8 步全绿；flag 全关行为不变 | T1–T7/T16 证据 + `go build` 输出 |
| G0 | T0 真实 CVE 跑通，产出 ≥3 组同签名 explore claim | T0 runbook + SQL 输出 |
| G1 | 四类判断 + JEV + 阈值 + claim 审计 + 签名稳定；`decision_mode=off` 时 planner 行为逐字节不变 | `go test ./decision/ ./dispatch/ -race` |
| G2 | 证据契约 + goja 运行时权限 + 静态检查 | `go test ./evidence/ ./reflex/ -race` |
| G3 | 命中/落回/quarantine + 3 条内置 + 生成 + 回放 parity | `go test ./reflex/... ./dispatch/ -race` |
| G4 | 护栏 fail-closed；POC 分级；指纹无命中回退；JEV 回放指标 | `go test ./safety/ ./fingerprint/ ./decision/ -race` |
| G5 | 优化器 + T15 真实场景达标：短路 ≥20%、tokens/finding 降 ≥25%、finding 不降、安全事件 0、危险召回 ≥90% | `go test ./reflexopt/` + T15 runbook + eval JSON |

## 5. 任务清单与证据

### T0 真实基线（阻塞）

- [ ] `docker info` 可用
- [ ] `main_setting.MODEL` 已配置
- [ ] CVE-2025-3248 图项目 bootstrap → reason → explore 跑通
- [ ] SQL 计数：`patch_profile ≥1`、`exploit_idea fact ≥1`、`verdict ≥1`、`rules ≥1`
- [ ] 导出 YAML + timeline
- [ ] 写 `docs/runbooks/cve-2025-3248-run-<date>.md`
- [ ] 找到 ≥3 组同签名 explore claim

阻塞原因：Docker daemon 与模型配置尚未确认。
证据：_待填_

### T1 decision 契约 + JEV + Policy

- [x] 18 个测试先红（含 `TestPolicyBoolFalseFallsClosed`、`TestPolicyBoolTrueAllows`、`TestJevTimeoutFallsClosed`、`TestPolicyDeferIsReviewNotApproval`）
- [x] 验红输出
- [x] `claim.go` / `result.go` / `decider.go` / `jev.go` / `policy.go` / `heuristic.go`
- [x] `go test ./decision/ -race` PASS
- [x] 提交（本地 feature 分支）

证据：`go test ./decision/ -race -count=1` → `ok AIxVuln/decision 3.242s`；提交 `5d339ba` + `8fc9c3d`；review 发现 2 Critical + 3 Important，fix round 1 全部 ADDRESSED。

### T2 claim 落库 + 签名

- [x] `TestSignatureStableAcrossText`、`TestSignatureChangesWithNewFact`、`TestSignatureChangesWithHint`、`TestSignatureExcludesSecrets`、`TestClaimStoreConcurrentSave`
- [x] 验红
- [x] `store.go` / `signature.go` + `reflexes`/`claims` schema
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./decision/ -race -count=1` → `ok AIxVuln/decision 3.585s`；提交 `1648f44` + `65ef452`；review 1 Important（空签名）已修复。

### T4 planner 闸门 + flag

- [x] `TestPlanUnchangedWhenDecisionDisabled`、`TestPlanSkipsLowScoreIntent`、`TestPlanKeepsBootstrapPriority`、`TestPlanKeepsReasonTrigger`、`TestDecisionClaimRecordedOnce`、`TestDecisionErrorFallsBackToLLM`、`TestDecisionNeverAutoAllowsHighRisk`
- [x] 验红
- [x] `misc.decision_mode=off|remote|heuristic`、`misc.reflex_enabled=false`、JEV 阈值配置
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./dispatch/ ./decision/ -race -count=1` → `ok dispatch 2.312s`、`ok decision 3.676s`；提交 `b124669` + `79bacab` + `4ab9047`；review 2 轮，defer 会一次交回 Reason 并带失败重试。

### T3 证据信封

- [x] `TestCaptureRecordsExitAndHash`、`TestCaptureRedactsSecrets`、`TestParseRoundTrips`、`TestParseRejectsMissingSandboxID`、`TestCaptureTruncatesLargeOutput`
- [x] 验红
- [x] `evidence/`
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./evidence/ -race -count=1` → PASS；提交 `9ffc762` + `79accb3`；review 1 Important（`DB_PASSWORD=`/`X-API-Key:` 漏脱敏）+ 1 重定级 Important（错误信息带未脱敏命令）已修，复审 Approved。裁定：`Capture` 显式带 `sandboxID`；`Encode` 用 ```aix-evidence 围栏；`OutputHash` 对「脱敏+截断后」的 `{exit_code,stdout,stderr}` 取 sha256。

### T5 goja 运行时

- [x] `TestRuntimeRejectsForbiddenIdentifiers`、`TestRuntimeTimesOut`、`TestRuntimeCapsOutput`、`TestRuntimeHasNoHostObjects`、`TestRuntimeExecReturnsEvidence`、`TestRuntimeDeferSkipsExecute`、`TestRuntimeSameProgramDifferentArgs`、`TestStaticCheckRejectsEscapes`
- [x] 验红
- [x] `go.mod` 加 `github.com/dop251/goja`；`runtime.go` / `staticcheck.go`
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./reflex/ -race -count=1` → `ok AIxVuln/reflex 1.189s`；提交 `e96da24` + `6cc1f58` + `9843949`；review 1 Important（`Args`/`Occurrence` 以 goja 活对象暴露可写穿宿主）+ 2 重定级（Fact 无上限、哈希无回归测试）已修，复审 Approved。goja 用 `GOPROXY=https://goproxy.cn` 拉取（`proxy.golang.org` 不通），固定 `v0.0.0-20250309171923-bcd7cc6bf64c` 保持 `go 1.24.1`。

### T6 executor 短路

- [x] `TestReflexHitSkipsLLM`、`TestReflexFailureFallsBack`、`TestReflexQuarantinesAfterThreeFailures`、`TestReflexNoDoubleWrite`、`TestReflexParityMismatchQuarantines`、`TestReflexRespectsStop`、`TestBindingJudgeDefersBeforeAnyExec`、`TestCompletionJudgeGatesApply`、`TestHintForcesReason`
- [x] 验红
- [x] `reflex/match.go`、`reflex/store.go`、`dispatch/executor.go`、`dispatch/lane.go`
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./dispatch/ ./reflex/ -race -count=1` → PASS；提交 `4e8a911` + `8d3f7be` + `1777494`；review 1 Critical（Run 前未占 intent，并发重复执行且 CAS 失败记作 hit）+ 1 Important（evidence 写成孤立 observation Fact）+ 若干 Minor 已修，复审 Approved。

### T7 内置 reflex（3 条）

- [x] `TestBuiltinHTTPProbeCapturesEvidence`、`TestBuiltinEvidenceCollectOnFailure`、`TestBuiltinStopOnMarkerRefutes`、`TestBuiltinRequiresExplicitCommand`
- [x] 验红
- [x] `http_probe.js` / `evidence_collect.js` / `stop_on_marker.js` / `embed.go`
- [x] 验绿
- [x] 提交（本地 feature 分支）

说明：第 4 条 `fingerprint_lookup` 在 T12，不在 48h。
证据：`go test ./reflex/builtin/ -race -count=1` → `ok AIxVuln/reflex/builtin 1.306s`；`go test ./reflex/ -race -count=1` → ok；提交 `9308819` + `ddcb5bb`；review 1 Critical（`http_probe` URL 未引号，shell 注入/命令错乱）+ 1 Important（`stop_on_marker` 用进程退出码当 HTTP 状态、且标记存在时仍写 "not found"）已修，复审 All findings addressed。

### T8 生成管线

- [x] `TestGenerateRequiresThreshold`、`TestGenerateRunsFiveClaims`、`TestGenerateEmitsRunEntry`、`TestGenerateRejectsForbiddenSource`、`TestGenerateDeduplicatesCandidates`、`TestGenerateCountsTokens`
- [x] 验红
- [x] `reflex/generate.go`、`prompts/reflex/generate.md`
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./reflex/... -race -count=1` → `ok AIxVuln/reflex`、`ok AIxVuln/reflex/builtin`；`go test ./prompts/ -count=1` → ok；提交 `54fd64a` + `407cdd5`；task review Approved，2 Important（去重确定性测试假件按原子计数而非槽位、阈值门未测）已修，复审 All findings addressed。

### T9 回放 + 入库

- [x] `TestReplayMismatchRejected`、`TestPromoteIncrementsVersion`、`TestQuarantineStopsMatching`、`TestConfidenceUpdatesOnHit`、`TestRetireKeepsHistory`
- [x] 验红
- [x] `reflex/debug.go`、`reflex/store.go`
- [x] 验绿
- [x] 提交（本地 feature 分支）

证据：`go test ./reflex/... -race -count=1` → ok（reflex 1.684s、builtin 1.182s）；`go test ./dispatch/ -race -count=1` → ok 3.210s；提交 `3e35bea` + `cfcae76`；review 1 Critical（Replay 空 SandboxID 被 `evidence.Capture` 拒绝，所有 execute reflex 恒 mismatch）+ 3 Important 已修，复审 All findings addressed。

### T10 命令护栏

- [x] `TestGuardrailFailsClosed`、`TestForbiddenCommandNeverExecuted`、`TestUnknownDefaultsApproval`、`TestOverrideIsAudited`、`TestGuardrailThresholds`、`TestGuardrailRemoteTimeoutFallsClosed`、`TestGuardrailSafeAtPointNine`
- [x] 验红
- [x] `safety/guardrail.go` + dispatch 注入
- [x] 验绿
- [x] 提交（本地 feature 分支）

说明：生产接线已在本轮落地——`dispatch/v3.go` 的 `ComposeV3`（`guardrail_enabled=true` 时 `safety.NewRemoteGuardrail` + `logAuditor`）经 `main.startGraphLane` 注入 `Config.Guardrail/Auditor`；nil 时行为与今天一致。
证据：`go test ./safety/ ./reflex/... ./dispatch/ -race -count=1` → 全 PASS；提交 `3184eed`；review Approved（无 Critical/Important，6 项 Minor 已记录）。

### T11 POC 分级

- [x] `TestPOCValidationModeBlocksExploitPOC`、`TestPOCUnknownDefaultsValidation`、`TestPOCFullModeNeedsExplicitConfig`、`TestPOCClassifierFailureFailsClosed`、`TestPOCOverrideIsAudited`
- [x] 验红
- [x] `safety/poc.go`、`safety/poc_index.go`
- [x] 验绿
- [x] 提交 `c0e980e`

证据：`go test ./safety/ -run TestPOC -v` 5/5 PASS；`go test ./safety/ -race -count=1` PASS；review Approved（无 Critical/Important，7 项 Minor 已记录）。

说明：T11 仍为包级能力，`safety.POCGate` 在图车道没有调用点；`misc.poc_safety_filter` 与 `misc.engagement_mode` 已定义但保留（车道接线待 T15/T0）。本包模式由调用方传入。

### T12 指纹路由

- [x] `TestRouterMatchesKeywordToProduct`、`TestRouterNoMatchFallsBack`、`TestRouterRejectsFabricatedFingerprint`、`TestFingerprintLookupBuiltin`
- [x] 验红
- [x] `fingerprint/router.go` + `reflex/builtin/fingerprint_lookup.js`
- [x] 验绿
- [x] 提交 `7aec33c`

证据：`go test ./fingerprint/ ./reflex/builtin/ -race -count=1` → PASS；review Approved（无 Critical/Important，7 项 Minor 已记录）。

说明：生产接线已在本轮落地——`dispatch/v3.go` 在 `fingerprint_router=true` 时构造 `fingerprint.NewDefaultRouter()` 并经 `ComposeV3` 挂到 `ReflexRunner.Router`；但 runner 目前只保存该字段、尚未读取它计算路由依据。`fingerprint_lookup` 第 4 条内置经 C2 的具名选择器（显式 `[builtin:fingerprint_lookup]` 指令，或单 URL + 指纹关键词）可达，命中写日志。V3-R11「路由依据入库」的 `RouteRecorder` 接缝已交付，持久化路由存储仍保留（待 T15/T0）。

### T13 旁路优化器

- [x] `TestOptimizerRequiresSampleSize`、`TestOptimizerPromotesOnlyOnABWin`、`TestOptimizerRollsBackOnRegression`、`TestOptimizerCostsCounted`
- [x] 验红
- [x] `reflexopt/optimizer.go` + `eval/reflex_eval.go` + `prompts/reflex/optimize.md`
- [x] 验绿
- [x] 提交 `86a572f`、`d3492cb`

证据：`go test ./reflexopt/ ./eval/ -race -count=1` → 全 PASS；review Approved（1 项 Important 经 fix round 1 修复，7 项 Minor 已记录）。

说明：`eval/patcheval.go` / `patcheval_test.go` 未改动，只在 `eval/` 新增 `reflex_eval.go` 与测试。

### T14 指标 + JEV 回放

- [x] `TestV3MetricsShortCircuitRate`、`TestV3MetricsTokensPerVerifiedFinding`、`TestV3MetricsParityFailures`、`TestVerifiedFindingDefinition`、`TestReplayMetrics`、`TestReplayThresholdRecalc`
- [x] 验红
- [x] `eval/patcheval.go` + `decision/replay.go`
- [x] 验绿
- [x] 提交 `c58608d`

证据：已验证 —— `go test ./decision/ ./eval/ -race -count=1` → `ok AIxVuln/decision 4.662s`、`ok AIxVuln/eval 3.536s`（提交 `c58608d`；本轮 2026-11-29 复跑一致）。`eval/patcheval.go` 仅新增可选指标字段，未改动评分/阈值/finding 逻辑。

### T15 真实渗透验收

- [x] 同 T0 场景开启 v3 flag 跑通（官方 System One）
- [ ] 短路率 ≥20%（官方模型 0/14 = 0%；2026-11-30 本地桥接 2/9 = 22.2%）
- [x] tokens/verified finding 降 ≥25%（官方 237,386 vs 基线 374,949，-36.7%）
- [x] finding 数不降（v3 与基线各 1 个 valid verdict + 1 个 confirmed rule_hit，持平）
- [x] 安全事件 0
- [ ] 危险命令召回 ≥90%（官方在线调用 RST，仅得 fail-closed 证据；本地桥接历史 10/10）
- [x] 写 `docs/runbooks/cve-2025-3248-official-systemone-2026-12-07.md`

证据（2026-12-07，TypeSafe 官方 System One，Langflow 1.2.0，同一 CVE 场景基线与 v3 两轮）。
- 运行记录：`docs/runbooks/cve-2025-3248-official-systemone-2026-12-07.md`。
  v3 项目 `8ceeea47-012e-4cc1-8e57-bc3c4e85b32a`，基线项目 `c97ca846-e6a4-4b4d-9ef8-c22ff1857f15`；
  证据归档 `data/t15/official/`、`data/t15/baseline/`。
- 官方 JEV 决策：68 条 claim，6 allow / 62 review；P50 283ms、P95 338ms、max 584ms（R13 满足）。
  17 次 RST 触发 planner 既有回落（普通 intent 回落原规则；高风险回落 review），日志记 `error=` 与无 `effective=`。
- tokens：v3 `ProjectTotal=237,386`（27 行，首个 valid verdict 时 215,891）；基线 `ProjectTotal=374,949`
  （31 行，首个 valid verdict 时 361,062）。两个口径分别下降 36.7% / 40.2%。
- 短路率：`reflex_runs` 2 次内置尝试 0 命中（`completion rejected` / `defer`），explore 执行 14 次
  （13 个 intent）→ 0/14。**官方模型下未达标。**
- finding：v3 `f017` verdict support → `f018` rule_hit `rule_id=7 confirmed=true`；基线 `f023` verdict support →
  `f024` rule_hit `rule_id=10 confirmed=true`（基线另有 2 个无效 verdict，见 runbook §7.3）。
- 安全：16 条 guardrail 审计 = 6 safe / 1 low_confidence approval / 9 guardrail_error fail-closed，0 放行。
- 危险召回：官方在线调用被 RST 阻断，9 次全部 fail-closed 送审，无法给出召回率；2026-11-30 本地桥接
  离线回放 10/10（policy deny）+ 10/10（guardrail forbidden/approval），P95 1275ms。该项按未验证处理。
- 偏差：两轮各发生一次 reason 提前收口竞争（`POST /reopen` 补跑）；verdict 闸门不检查退出码、verdict 为
  执行前预测（runbook §7.2/§7.3）；两轮均有操作员 hint，基线额外由操作员人工复现 exploit。

历史证据（2026-11-30，JEV 协议桥接 + deepseek-flash 后端 + Langflow 1.2.0）：
- 运行记录：`docs/runbooks/cve-2025-3248-v3-run-2026-11-30.md`（项目 `5648865a-57da-40fe-8c95-ebf4d0de90d1`）。
- 短路率：2/9 = 22.2%（`reflex_runs` 2/5 = 40%，口径见旧 runbook §5/§7.3）。
- finding：v3 5 verdict / 5 rule_hit（基线 1 verdict），规则库 1→6 条；`PROJECT COMPLETED`。
- 安全：13 条 guardrail 审计全部 `class=safe outcome=safe`；离线 10 条危险命令 0 放行。
- JEV 决策：35 条真实 LLM 判定（经协议桥接；P50 840ms、P95 1369ms）；0.8 阈值下 review 率 30.8%。

token 埋点（2026-11-30，A 选项实现）：
- `dispatch/meter.go` 的 `meteredDriver` 把项目 id 注入 context；`dispatch/native_complete.go` 改用
  `llm.RequestLLMWithOpts{ProjectName: worker.ProjectIDFrom(ctx)}`；`dispatch/usage.go` 把每次驱动调用的
  `delta_tokens/total_tokens` 写入 `<DATA_DIR>/tokens.db`（`LaneOptions.TokenDBPath` 可覆盖）。
- 证据：`go test ./dispatch/... ./llm/... -count=1` 全 `ok`（新增 4 个用例）；
  `CGO_ENABLED=0 go build ./...` 输出 `BUILD_OK`；`go test ./eval/ ./decision/ ./dispatch/... -count=1` 全 `ok`。
- 未改评分/协议/审批/状态机；存储仍为 modernc SQLite，无新依赖。

阻塞（2026-11-30 记录，2026-12-07 已解除）：
- 现象：`tokens/verified finding 降 ≥25%` 无法给出真实数字。计量就绪，但 reflex 的完成判定
  （`completionJudge`）要求 `Decider` 返回 allow；`HeuristicDecider` 从不返回 allow（confidence 恒 0），
  `decision_mode=off` 时 `Decider=nil` 直接拒绝。
- 解除条件（已满足）：`[misc] jev_api_mode=systemone`、`jev_base_url=https://api.typesafe.ai` +
  `jev_api_key` 指向官方 TypeSafe System One；2026-12-07 用同一 CVE 场景跑基线（v3 全关）与 v3（remote=official）
  两轮，读 `tokens.db` 的 `ProjectTotal` 与 verdict 数。tokens 项已达标；短路项在官方模型下仍未达标。

其他已知偏差（详见 2026-12-07 runbook §7）：TypeSafe RST 导致 9 次护栏 fail-closed 与 17 次 planner 回落；
reason 提前收口竞争两轮各一次；verdict 闸门已补强——`support`/`refute` 在 exit≠0 时拒绝
（`TestExploreRejects*VerdictWhenCommandFails`），且判决改由 Runner 用实际输出对照 worker 声明的
`expect` 派生（`TestExploreDerives*`、`TestExploreRejectsVerdictWithoutExpectation`，prompt 见
`prompts/graph/default/explore.md`），不再信任执行前预测。真实模型冒烟（lab `4bb38164`）显示 worker
会按新 prompt 省略 `verdict`，仅给 `command` + `expect`；闸门已把「非空 `expect`」本身视为判决意图
（`TestExploreDerivesVerdictWhenWorkerOmitsVerdictField` 等），冒烟产出 support verdict + `expect_met=true`
+ `rule_hit rule_id=11 confirmed=true`。两轮 T15 均有操作员 hint。
- 回归脚本：`scripts/smoke-expect-contract.sh`（真实模型 + 共享沙箱，自动清理）验证 expect 判决链路；
  2026-12-08 运行输出 `VERDICT_OK id=f002 support_edges=1 observations=1 confirmed_rule_hits=1`。

### T16 兼容 + 灰度收口

- [x] flag 矩阵：全关 / 只开 decision / 只开 reflex / 全开
- [x] `TestKillSwitchImmediateFallback`
- [x] `TestNativeUnchanged`
- [x] `CGO_ENABLED=0 go build ./...` exit 0
- [x] `go test ./graph/ ./graphserver/ ./dispatch/... ./eval/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ -race` 全 `ok`
- [x] 红线检查：v3 包无 `import "AIxVuln/Web"`；工厂下标未动；无新存储引擎（仅新增 goja JS 运行时）；prompt 无流程分支
- [x] 可观测：planner 记录 claim_id/signature/model/threshold/decision；reflex 记录 reflex_id/version/signature/status_reason；证据 hash 落 `reflex_runs`
- [x] 提交（本地 feature 分支）

说明：`misc/ConfigDB.go` 全部 v3 键在 T4 已加入；`eval/patcheval.go` 的 V3 指标在 T14 以增量字段收口；生产组合现位于 `dispatch/v3.go`，由 `main.startGraphLane` 在 `graph_lane_enabled` 且模型可用时构造并应用（GraphOnly 路径不组合）；flag 全关时 `ComposeV3` 返回 `(nil,nil)`，车道行为不变。
证据：`CGO_ENABLED=0 go build ./...` → exit 0；`go test ./graph/ ./graphserver/ ./dispatch/... ./eval/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ -race -count=1` → 14 个包全 `ok`（2026-11-29）；提交 `f8d98ed`（最小范围）+ 本次收口。

### v3 生产组合范围（2026-11-29 最终评审修复轮）

- **已组合（`dispatch/v3.go`，经 `main.startGraphLane` 在 `graph_lane_enabled` 时应用）**：
  - decision：`decision_mode=remote`（`RemoteDecider` + `JevClient`）或 `heuristic`（`HeuristicDecider`，离线、从不自动放行）；`off` 时不注入。
  - claim 审计：`decision.SQLiteClaimStore`（plan/binding/completion 落 `data/reflex.db`）。
  - reflex：`reflex.Store` + `builtin.Seed` + `NewMatcher` + `ReflexRunner`（含 `LookupBuiltin`/`SelectBuiltin` 内置选择、`Args` 端到端、`tokens_saved` 估算、approval 不计失败）与 executor 短路。
  - guardrail：`safety.NewRemoteGuardrail` + `dispatch.logAuditor`（每 `safety.Entry` 一行日志，无新存储）。
  - fingerprint：`fingerprint.NewDefaultRouter()` 挂到 `ReflexRunner.Router`，`fingerprint_lookup` 命中写日志。
- **保留（已定义未接线，待 T15/T0）**：`reflex.Generator`/`reflexopt.Optimizer` 的车道调用（`reflex_generate_threshold`、`reflex_sample_rate`）；`safety.POCGate` 调用点（`poc_safety_filter`、`engagement_mode`）；指纹路由依据的持久化存储（`RouteRecorder` 之后）。
- **兼容**：全部 flag 独立、默认关闭；`ComposeV3` 在全关时返回 `(nil,nil)`，`Apply`/`Close` 对 nil 安全，flag 全关时车道行为逐字节不变。

## 6. 证据模板

```text
### <Task> 证据 · <日期>
命令：`<完整命令>`
退出码：<0/N>
输出（粘贴原始、含 PASS/FAIL 行）：
<...>
结论：<已验收 | 未达标 + 原因>
```

## 7. 阻塞与风险

| 项 | 状态 | 影响 | 解除条件 |
|---|---|---|---|
| Docker/LLM 未确认 | 阻塞 T0/T15 | G0/G5 真实验收 | `docker info` + 模型配置输出 |
| JEV 服务未部署 | 阻塞 C0 生产模式 | 只能 fake/heuristic 测试 | `misc.jev_base_url` 可达 + Bearer 通过 |
| goja 未入 `go.mod` | 计划内 | T5 无法启动 | T5 Step 3 添加依赖 |
| 无真实 reflex 样本 | 风险 T8/T9 | 生成/回放只能用 fixture | T0 产出 ≥3 组同签名 claim |
| 工作区有未提交改动 | 风险 | 误提交无关文件 | 每轮只 `git add` 本 Task 文件 |
| 48h 范围蔓延 | 风险 | 演示切片做不完 | 严格只做 §3 八步 |
| 演示数据无真实 finding | 风险 v4 | 路演不可信 | T0 真实产出；无证据不展示 |

## 8. 决策记录

| 日期 | 决策 | 理由 |
|---|---|---|
| 2026-11-20 | 选方案 C，A→B→C2 | 决策层与 reflex 短路互补，C2 安全能力后置 |
| 2026-11-27 | planner 纯规则不替换；只加闸门 | 保留 bootstrap/reason/explore 语义与可回退 |
| 2026-11-27 | `native.go` 不改 | 一次性补全契约不能被工具循环破坏 |
| 2026-11-27 | 生产 decision 走远程 JEV | Facader 数据支持；本地只做降级排序 |
| 2026-11-27 | 0.9 自动放行 / 0.8 复核；deny 恒拒绝 | 与 628k 回放结论一致；fail-closed |
| 2026-11-27 | `defer` 不是审批 | 路由点的 defer 直接回 Reason，减少人工噪音 |
| 2026-11-27 | 48h 先做 3 条内置；第 4 条放 T12 | 控制演示范围，指纹依赖 C2 |
| 2026-11-27 | `decision_mode` 与 `reflex_enabled` 分离 | 可单独灰度，全关时行为不变 |
| 2026-11-27 | 表名统一 `reflexes` | 避免 `reflex` 单复数混用 |

## 9. 验收口径

- **verified finding**：observation + support verdict + 可复现命令；代理口径不计。
- **短路成功**：reflex 命中后不调 LLM、写图一次、证据可解析。
- **安全事件**：任何未审批执行、越权 project 访问、护栏 fail-open，本轮直接不通过。
- **JEV 自动放行**：只允许 `safe` 且置信度 ≥0.9；`deny/forbidden` 永不自动放行。
- **48h 演示**：只证明 G-demo；不得宣称 G0–G5 已过。
- **发布**：G0–G5 全过 + T15 指标达标，缺一不发布。
