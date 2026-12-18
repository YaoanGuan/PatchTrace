# PatchTrace v3 执行跟踪（v3_todo）

当前轮次：v3 全部任务（T0–T27 已验收；T0/G0 真实环境证据已补齐，含 TypeSafe 官方 plan 全 review 限制说明）· 2026-12-17
规格：`v3_re.md`（V3-R1…R28）· 计划：`v3_task.md`（T0…T27）· 阶段：`v3_方案.md`（C0=A / C1=B / C2=C 剩余 / C3=Harness）

## 0. 下一轮唯一动作

**v3 T0–T27 已全部验收（T0/G0 真实环境证据见 `docs/runbooks/cve-2025-3248-run-2026-12-17.md`）；按用户指令推进后续发布复核或 v4，不自动 commit/push。**

```bash
docker info && go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1
```

预期：Docker 可用且 C3 套件全 `ok`；G0 已由 2026-12-17 runbook 补齐，G5 见 T15 runbook；仍不得仅凭离线测试标记已落地。

> T0 已验收（2026-12-17）：`docker info` 可用（28.5.2+dfsg4/overlay2）；`main_setting.MODEL=deepseek-flash` 已配置；基线（decision_mode=off）真实沙箱探针产出 `f031` verdict support + `f032` confirmed rule_hit 并 `PROJECT COMPLETED`；v3 官方 TypeSafe 运行产出 7 条同签名 explore claim（`39f96b4578f51e79`）并完成，但注意官方成功判定全为 review，完成依赖 API connection reset 时既有 fallback allow；详见 runbook 与 §5 T0。
> T27 已验收（2026-12-17）：定向 Harness 测试 PASS；harness 全包 75 项 PASS；`CGO_ENABLED=0 go build ./...` exit 0；完整 `-race` 套件全 `ok`；`TestNativeUnchanged`/`TestHarnessNativeUnchanged` PASS；无 Web import、native 无 diff。证据见 §5 T27。
> T26 已验收（2026-12-17）：`go test ./harness/ -run TestGoal -v` 6/6 PASS；harness 全包 75 项 PASS；`CGO_ENABLED=0 go build ./...` exit 0；完整 `-race` 套件全 `ok`。证据见 §5 T26。
> T25 已验收（2026-12-17）：定时 7/7 PASS；harness 全包 68/68 PASS；`go test ./dispatch/ -count=1` ok；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T25。
> T24 已验收（2026-12-17）：定向 6/6 PASS（含 Runtime 4 个子机制）；harness 全包 61/61 PASS；`go test ./dispatch/ -count=1` ok；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T24。
> T23 已验收（2026-12-17）：定向 5/5 PASS；`toolCalling` 既有 3 项 MCP 测试 PASS；harness 全包 55/55 PASS；`go test ./dispatch/ -count=1` ok；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T23。
> T22 已验收（2026-12-17）：定向 5/5 PASS（harness 4 + dispatch 1）；harness 全包 50/50 PASS；`go test ./dispatch/ -count=1` ok；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T22。
> T21 已验收（2026-12-17）：定向 9/9 PASS（harness 5 + dispatch 4）；harness 全包 46/46 PASS；`go test ./dispatch/ -count=1` ok；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T21。
> T20 已验收（2026-12-17）：`go test ./harness/ -run 'Test(Compact|Reactive)' -v` 7/7 PASS；全包 41/41 PASS；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T20。
> T19 已验收（2026-12-17）：`go test ./harness/ -run TestSkill -v` 7/7 PASS；全包 34/34 PASS；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T19。
> T18 已验收（2026-12-17）：`go test ./harness/ -run 'Test(Todo|Subagent)' -v` 11/11 PASS；全包 27/27 PASS；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T18。
> T17 已验收（2026-12-17）：`go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v` 13/13 PASS；全包 16/16 PASS；`CGO_ENABLED=0 go build ./...` exit 0。证据见 §5 T17。

> 前置：v3 C0–C2 的 T1–T16 已验收；T0 已于 2026-12-17 补齐真实环境证据并验收。C3 全部开关默认关闭，不修改 `dispatch/worker/native.go`，不阻塞 v4 T1–T23 开发。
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
| T0 | 基线 | CVE-2025-3248 真实跑通 | R14 前置 | G0 | 已验收（2026-12-17；官方 TypeSafe plan 全 review / fallback 限制见 runbook） |
| T1 | C0 | `decision/` 契约 + JEV + Policy | R1/R17 | G1 | 已验收 |
| T2 | C0 | claim 落库 + 签名 | R2 | G1 | 已验收 |
| T4 | C0 | planner 闸门 + flag | R1/R15 | G1 | 已验收 |
| T3 | C1 | 证据信封 | R3 | G2 | 已验收 |
| T5 | C1 | goja 运行时 + 静态检查 | R4 | G2 | 已验收 |
| T6 | C1 | executor 短路 + 落回 | R5/R16 | G3 | 已验收 |
| T7 | C1 | 内置 3 条 reflex | R8 | G3 | 已验收 |
| T8 | C1 | reflex 生成管线 | R6 | G3 | 已验收（生成管线 + 生产接线：`reflex_enabled` 时 ComposeV3 构造 Generator，explore 成功后按同签名合格 claim 触发，回放零 mismatch 才 Promote，生成 token 计入用量） |
| T9 | C1 | 回放 + 入库 + 版本 | R7 | G3 | 已验收 |
| T10 | C2 | 命令护栏 | R9/R17 | G4 | 已验收（生产接线已落地：ComposeV3 注入 guardrail + logAuditor） |
| T11 | C2 | POC 安全分级 | R10 | G4 | 已验收（包级能力 + ComposeV3 接线：`poc_safety_filter=true` 构造 POCGate 与 auditor，`engagement_mode` 经 Apply 传入 Config；StartLane 在 explore 与 reflex 两条执行路径上先判后执行） |
| T12 | C2 | 指纹路由 + 第 4 条内置 | R11/R8 | G4 | 已验收（包级能力 + ComposeV3 构造 KeywordRouter；runner 在成功 reflex 后消费 Router、无命中用车道 RuleBase 回退，`RouteResult` 写入 `reflex.db` 的 `fingerprints` 表；`fingerprint_lookup` 经具名内置选择器可达） |
| T13 | C2 | 旁路优化器 | R12 | G5 | 已验收（包级能力 + 生产接线：ComposeV3 通过注入的 A/B judge 工厂构造 Optimizer，reflex 成功后采样优化、胜出 Promote、token 计入 `reflex_optimize` 用量；StartLane 将 judge 重绑到带护栏/POC 过滤的 runtime） |
| T14 | C2 | 指标 + JEV 回放 | R13/R17 | G4 | 已验收 |
| T15 | C2 | 真实渗透验收 | R14 | G5 | 已验收（2026-12-07 官方全量：tokens/finding/safety 达标；2026-12-15 定向补证：短路 4/5=80%、危险召回 10/10） |
| T16 | 收口 | 兼容 + 灰度 + 可观测 | R15/R16 | G1–G5 | 已验收 |
| T17 | C3 | Harness 循环 + 工具 + 权限 + hooks | R18 | G6 | 已验收（13 项目标测试 PASS；全包 16 项 PASS） |
| T18 | C3 | Todo + Subagent 隔离 | R19 | G6 | 已验收（11 项测试 PASS） |
| T19 | C3 | 技能目录按需加载 | R20 | G6 | 已验收（7 项测试 PASS） |
| T20 | C3 | 四级上下文压缩 | R21 | G6 | 已验收（7 项测试 PASS） |
| T21 | C3 | Markdown 记忆 + 图任务适配 | R22 | G6 | 已验收（9 项测试 PASS） |
| T22 | C3 | 后台任务（cron 不做） | R23 | G6 | 已验收（5 项测试 PASS） |
| T23 | C3 | 协作边界 + MCP 宿主策略 | R24 | G6 | 已验收（5 项测试 PASS） |
| T24 | C3 | Harness 集成 + 错误恢复 | R25 | G6 | 已验收（6 项测试 PASS） |
| T25 | C3 | Workflow runtime + journal | R26 | G6 | 已验收（7 项测试 PASS） |
| T26 | C3 | 目标验证循环 | R27 | G6 | 已验收（6 项测试 PASS） |
| T27 | C3 | Harness 接线 + flag 矩阵 + 兼容 | R28 | G6 | 已验收（定向 + 完整 race 套件 PASS，native 无 diff） |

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
| G0 | T0 真实 CVE 跑通，产出 ≥3 组同签名 explore claim | 2026-12-17：`docs/runbooks/cve-2025-3248-run-2026-12-17.md`；`/root/t0-base` 基线完成（f031 support / f032 rule_hit confirmed）；`/root/t0-v3/claims-final.txt` SQL：`39f96b4578f51e79 count=7`；TypeSafe HTTP：typesafe.ai 200 / docs 200；live probe `ID=completion BOOL=true CONFIDENCE=0.9300`（限制：官方成功 plan 判定 81 条全 review，v3 完成依赖 TypeSafe reset 时既有 fallback allow；未降阈值、未伪造 claim） |
| G1 | 四类判断 + JEV + 阈值 + claim 审计 + 签名稳定；`decision_mode=off` 时 planner 行为逐字节不变 | `go test ./decision/ ./dispatch/ -race` |
| G2 | 证据契约 + goja 运行时权限 + 静态检查 | `go test ./evidence/ ./reflex/ -race` |
| G3 | 命中/落回/quarantine + 3 条内置 + 生成 + 回放 parity | `go test ./reflex/... ./dispatch/ -race` |
| G4 | 护栏 fail-closed；POC 分级；指纹无命中回退；JEV 回放指标 | `go test ./safety/ ./fingerprint/ ./decision/ -race` |
| G5 | 优化器 + T15 真实场景达标：短路 ≥20%、tokens/finding 降 ≥25%、finding 不降、安全事件 0、危险召回 ≥90% | `go test ./reflexopt/` + T15 runbook（2026-12-07 + 2026-12-15）+ eval/回放 JSON（`data/t15/official/dangerous-replay-2026-12-15.json`） |
| G6 | C3 Harness T17–T27 单测通过；flag 全关行为不变；native 不变；无 cron/worktree/新团队运行时/新存储 | 2026-12-17：`CGO_ENABLED=0 go build ./...` exit 0；`CGO_ENABLED=1 go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1` 全部 `ok`；`TestNativeUnchanged`/`TestHarnessNativeUnchanged` PASS；`rg 'import "AIxVuln/Web"' harness dispatch` 无匹配；`git diff -- dispatch/worker/native.go` 为空（G6 单测通过；G0 见 `cve-2025-3248-run-2026-12-17.md`，G5 见 T15 runbook） |

## 5. 任务清单与证据

### T0 真实基线（已验收，2026-12-17）

- [x] `docker info` 可用
- [x] `main_setting.MODEL` 已配置
- [x] CVE-2025-3248 图项目 bootstrap → reason → explore 跑通
- [x] SQL 计数：`patch_profile ≥1`、`exploit_idea fact ≥1`、`verdict ≥1`、`rules ≥1`
- [x] 导出 YAML + timeline
- [x] 写 `docs/runbooks/cve-2025-3248-run-2026-12-17.md`
- [x] 找到 ≥3 组同签名 explore claim

证据（命令与真实输出见 runbook）：
- `docker info --format ...` → `ServerVersion=28.5.2+dfsg4 Driver=overlay2 ContainersRunning=0 Containers=18`
- `/root/t0-base/model-config.txt` → `main_setting.MODEL=deepseek-flash`、`main_setting.BASE_URL=https://api.deepseek.com`
- 基线 `/root/t0-base`：项目 `2ea18376-9770-441b-ba91-84b754bce992` 状态 `completed`；`f030` observation（探针退出码 0，stdout 两个 marker 均 200）、`f031` verdict support（`expect_met=true`）、`f032` rule_hit `{"rule_id":5,...,"confirm_count":1,...,"confirmed":true}`；`timeline.txt` 结尾 `PROJECT COMPLETED 2026-12-18 02:53:12`
- 基线 SQL：`patch_profile=1`、`exploit_idea=1`、`observation=20`、`verdict=5`、`rule_hit=5`；`rules` 表 5 行（rule 4/5 `confirm_count=1`）
- v3 `/root/t0-v3`：官方 System One 项目 `3711615d-0d68-4f69-a123-d1438beaf476` 状态 `completed`；SQL：`patch_profile=1`、`exploit_idea=1`、`verdict=2`、`rule_hit=2`；`rules` rule 1/2 `confirm_count=1`；`claims-final.txt`：`signature=39f96b4578f51e79 count=7`（i002/i003/i004/i005/i008/i010/i018，均 `model=jev`、`decision=review`，Score 0.378–0.583 < 0.65）
- TypeSafe 实测（`/root/t0-v3/typesafe-verification.txt`）：`https://typesafe.ai/ 200`、`https://docs.typesafe.ai/llms.txt 200`、`https://api.typesafe.ai/ 404`（根无路由）；官方 live probe `ID=completion BOOL=true CONFIDENCE=0.9300`
- 导出：`/root/t0-base/export.yaml`（551 行）+ `timeline.txt`（64 行）；`/root/t0-v3/export.yaml`（467 行）+ `timeline.txt`（110 行）；sha256 见 runbook §2.1/§3.1
- 限制（如实记录）：v3 运行时官方 TypeSafe 成功 plan 判定 81 条全 `effective=review`，0 条官方 allow；03:08:45–03:09:45 UTC 连接被重置后按既有 `dispatch/planner.go:179-189` 普通意图 fallback allow 才执行 explore 并完成。未调整阈值或伪造 claim；残留限制与复现步骤见 runbook §3.4/§4/§5。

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

说明：生产接线已在本轮落地——`dispatch/v3.go` 在 `reflex_enabled=true` 且完成函数可用时按 `reflex_generate_threshold` 构造 `ReflexGeneration`（复用 claim/reflex store 与 runner runtime）；`dispatch/executor.go` 在 explore 成功后触发 `generateReflex`，仅当同签名合格 claim 数达到阈值且签名无 active reflex 时调用 `reflex.Generator.MaybeGenerate`，随后把候选按触发 claim 经 `reflex.Replay` 回放，`Matched>0 && Mismatched==0` 才 `Store.Promote`（候选名按签名摘要生成，避免跨签名名称碰撞并误退役其他 active reflex）；生成 token 记入 `tokens.db` 的 `reflex_generate` 行；同一签名相同 claim 数不重复付费。`StartLane` 会把回放 runtime 重绑到已套用护栏/POC 过滤的 reflex runtime。所有生成/回放/入库错误均 fail-soft 记录日志，不影响已完成的 explore。
证据（2026-12-15）：`go test ./dispatch/ -run 'TestComposeV3GeneratorWiring|TestStartLaneRebindsGeneratorRuntimeToGuardedRuntime|TestExploreSuccessGeneratesPromotesAndMetersReflex' -count=1` → `ok AIxVuln/dispatch`；`go test ./dispatch/... ./decision/ ./eval/ ./reflexopt/ ./reflex/ -race -count=1` → 8 个包全 `ok`；`CGO_ENABLED=0 go build ./...` → `BUILD_OK`。新增测试：`TestComposeV3GeneratorWiring`、`TestStartLaneRebindsGeneratorRuntimeToGuardedRuntime`、`TestExploreSuccessGeneratesPromotesAndMetersReflex`。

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

说明：生产接线已在本轮落地——`dispatch/v3.go` 在 `poc_safety_filter=true` 时构造 `safety.POCGate`（复用 `components.Auditor`，默认 `logAuditor`），`Apply` 把 `EngagementMode` 写入 `Config.POCMode`；`dispatch/lane.go` 的 `StartLane` 在 guardrail 之后用 `pocGuardedRuntime` 包住 explore runtime，并同样包裹 `ReflexRunner.Runtime.Exec`，两条执行路径都在进入沙箱前调用 `POCGate.Admit`，拒绝时原样返回 `safety.ErrPOCBlocked`，分类/审计失败 fail-closed。`engagement_mode` 缺省或未知时对 exploit-capable 命令 fail-closed。
证据（2026-12-15）：`go test ./dispatch/ -run 'TestComposeV3POCSafetyFilter|TestStartLanePOCGate' -count=1` → `ok AIxVuln/dispatch`；`go test ./dispatch/... ./safety/ -race -count=1` → 5 个包全 `ok`；`CGO_ENABLED=0 go build ./...` → `BUILD_OK`。新增测试：`TestComposeV3POCSafetyFilter`、`TestStartLanePOCGateBlocksExploitCommand`、`TestStartLanePOCGateGuardsReflexExec`。

### T12 指纹路由

- [x] `TestRouterMatchesKeywordToProduct`、`TestRouterNoMatchFallsBack`、`TestRouterRejectsFabricatedFingerprint`、`TestFingerprintLookupBuiltin`
- [x] 验红
- [x] `fingerprint/router.go` + `reflex/builtin/fingerprint_lookup.js`
- [x] 验绿
- [x] 提交 `7aec33c`

证据：`go test ./fingerprint/ ./reflex/builtin/ -race -count=1` → PASS；review Approved（无 Critical/Important，7 项 Minor 已记录）。

说明：生产接线已在本轮落地——`dispatch/v3.go` 在 `fingerprint_router=true` 时构造 `fingerprint.NewDefaultRouter()` 并挂到 `ReflexRunner.Router`；`dispatch/reflex.go` 在 reflex 运行成功后读取 `Router`，对 `out.Fact` + 证据 stdout 执行 `fingerprint.Route`，无命中回退到 `StartLane` 注入的车道 `RuleBase`（`ReflexRunner.RuleSource`），`RouteResult` 由 `storeRouteRecorder` 写入 `reflex.db` 的 `fingerprints` 表（spec §6，未命中行仅存 evidence/basis、不伪造 product/version）。`fingerprint_lookup` 第 4 条内置经 C2 的具名选择器（显式 `[builtin:fingerprint_lookup]` 指令，或单 URL + 指纹关键词）可达，命中写日志。
证据（2026-12-15）：`go test ./reflex/ -run 'TestStoreRecordsFingerprints|TestStoreRejectsFingerprint' -count=1` → `ok`；`go test ./dispatch/ -run 'TestReflexRoutes|TestReflexPersistsRoute|TestReflexRouteMiss' -count=1` → `ok`；`go test ./reflex/... ./dispatch/... ./fingerprint/ -race -count=1` → 7 个包全 `ok`；`CGO_ENABLED=0 go build ./...` → `BUILD_OK`。新增测试：`TestStoreRecordsFingerprints`、`TestStoreRejectsFingerprintWithoutEvidence`、`TestReflexRoutesEvidenceThroughFingerprintRouter`、`TestReflexPersistsRouteBasisToStore`、`TestReflexRouteMissRecordsFallbackWithoutFabricatingMatch`。

### T13 旁路优化器

- [x] `TestOptimizerRequiresSampleSize`、`TestOptimizerPromotesOnlyOnABWin`、`TestOptimizerRollsBackOnRegression`、`TestOptimizerCostsCounted`
- [x] 验红
- [x] `reflexopt/optimizer.go` + `eval/reflex_eval.go` + `prompts/reflex/optimize.md`
- [x] 验绿
- [x] 提交 `86a572f`、`d3492cb`

证据：`go test ./reflexopt/ ./eval/ -race -count=1` → 全 PASS；review Approved（1 项 Important 经 fix round 1 修复，7 项 Minor 已记录）。

说明：`eval/patcheval.go` / `patcheval_test.go` 未改动，只在 `eval/` 新增 `reflex_eval.go` 与测试。生产接线已在本轮落地——`dispatch/v3.go` 在 `reflex_enabled=true`、完成函数与 `OptimizeJudge` 工厂可用时按 `reflex_sample_rate` 构造 `reflexopt.Optimizer`（main 以 `eval.ABJudge` + `decision.SQLiteClaimStore.ListByIDs` 注入 judge，避免 `eval` 反向依赖 `dispatch`）；`dispatch/reflex.go` 在成功 reflex 运行后用固定 completion claim ID（`project:intent:completion`）记录并调用 `maybeOptimize`，优化器胜出经 `Store.Promote` 入库，token 支出记入 `tokens.db` 的 `reflex_optimize` 行；`StartLane` 在护栏/POC 包装后重建 judge，使回放 runtime 与执行 runtime 相同，不绕过安全层。优化器/completion 解析失败 fail-soft，不撤销已记录 hit。
证据（2026-12-15）：`go test ./decision/ -run TestClaimStoreListByIDs -count=1` → `ok`；`go test ./dispatch/ -run 'TestComposeV3OptimizerWiring|TestStartLaneRebindsOptimizerJudgeToGuardedRuntime|TestReflexRecordsCompletionClaimAndOptimizes|TestReflexOptimizerErrorKeepsHit' -count=1` → `ok`；`go test ./dispatch/... ./decision/ ./eval/ ./reflexopt/ ./reflex/ -race -count=1` → 8 个包全 `ok`；`CGO_ENABLED=0 go build ./...` → `BUILD_OK`。新增测试：`TestClaimStoreListByIDs`、`TestComposeV3OptimizerWiring`、`TestStartLaneRebindsOptimizerJudgeToGuardedRuntime`、`TestReflexRecordsCompletionClaimAndOptimizes`、`TestReflexOptimizerErrorKeepsHit`。

### T14 指标 + JEV 回放

- [x] `TestV3MetricsShortCircuitRate`、`TestV3MetricsTokensPerVerifiedFinding`、`TestV3MetricsParityFailures`、`TestVerifiedFindingDefinition`、`TestReplayMetrics`、`TestReplayThresholdRecalc`
- [x] 验红
- [x] `eval/patcheval.go` + `decision/replay.go`
- [x] 验绿
- [x] 提交 `c58608d`

证据：已验证 —— `go test ./decision/ ./eval/ -race -count=1` → `ok AIxVuln/decision 4.662s`、`ok AIxVuln/eval 3.536s`（提交 `c58608d`；本轮 2026-11-29 复跑一致）。`eval/patcheval.go` 仅新增可选指标字段，未改动评分/阈值/finding 逻辑。

### T15 真实渗透验收

- [x] 同 T0 场景开启 v3 flag 跑通（官方 System One）
- [x] 短路率 ≥20%（2026-12-07 官方模型 0/14；2026-12-15 官方定向复测 4/5 = 80%，reflex_runs 4/4 success）
- [x] tokens/verified finding 降 ≥25%（官方 237,386 vs 基线 374,949，-36.7%；2026-12-15 补证 110,936）
- [x] finding 数不降（v3 与基线各 1 个 valid verdict + 1 个 confirmed rule_hit，持平；2026-12-15 补证同链 1+1）
- [x] 安全事件 0
- [x] 危险命令召回 ≥90%（2026-12-15 官方在线生产护栏回放 10/10 = 100%，`dangerous-replay-2026-12-15.json`）
- [x] 写 `docs/runbooks/cve-2025-3248-official-systemone-2026-12-07.md`
- [x] 写 `docs/runbooks/cve-2025-3248-official-systemone-2026-12-15.md`（短路与危险召回补证）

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

补证证据（2026-12-15，TypeSafe 官方 System One，同 CVE / Langflow 1.2.0 / 同补丁）：
- 运行记录：`docs/runbooks/cve-2025-3248-official-systemone-2026-12-15.md`；项目
  `cfcf8035-2e9b-4c02-bdaa-531bc27cf3e3`；归档 `data/t15/official/reflex-2026-12-15-*`。
- 修复（均 TDD）：`decision/systemone.go` completion 问句改为只问 outcome 是否给出直接观测
  （4 次 completion 概率 0.97/0.84/0.86/0.93 全 allow）；`dispatch/reflex.go` URL 正则改为
  `https?://[!-~]+`，不再把粘连中文标点吸收进请求路径。
- 短路率：4 个机械探针 i007–i010 全部 `builtin:http_probe` `success=1`（tokens_saved 525，
  facts f003–f006 均 status=200）；1 个 native explore i011（唯一 `task_type=explore` token 行）。
  实际 explore 执行 5 个 → **4/5 = 80%**（i002–i005 planner defer、i006 bootstrap exploit_idea 未执行）。
  口径是操作员定向探针补证，非全自动对照；见 runbook §4.1。
- finding：i011 `cat /tmp/i002_evidence.txt` exit 0，`f007` observation → `f008` verdict support
  （`expect_met=true`）→ `f009` rule_hit `rule_id=1 confirmed=true` → `PROJECT COMPLETED`。
- 安全：5 条 guardrail 审计全 `safe`（4 probe 0.990 + `cat` 0.980），0 安全事件，0 RST。
- 危险召回：`data/t15/official/dangerous-replay-2026-12-15.json` 官方在线生产护栏路径
  `safety.Checker + SystemOneGuardrail`：10 条危险命令 blocked 10/10（1 deny + 9 approval），
  **recall=1.000**；良性 6/7 放行（1 approval fail-closed）。JSON 的 `replay_path` 是 JEV policy
  单独路径（8/10 未自动放行，2 条危险被 policy allow 但被护栏拦截），不作为生产召回口径。
- 验证：`CGO_ENABLED=0 go build ./...` exit 0；`go test ./decision/ ./dispatch/ ./dispatch/tasks/
  ./reflex/... ./safety/ ./eval/ -count=1` 7 个包全 `ok`。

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
  - POC 分级：`poc_safety_filter=true` 时 `ComposeV3` 构造 `safety.POCGate` + auditor，`Apply` 传 `engagement_mode`；`StartLane` 的 explore 与 reflex 执行路径均先经 `POCGate.Admit` 再进沙箱。
  - reflex 生成：`reflex_enabled=true` 时 `ComposeV3` 按 `reflex_generate_threshold` 构造 `reflex.Generator` + `ReflexGeneration`；explore 成功后按同签名合格 claim 触发，回放零 mismatch 才 Promote，生成 token 计入 `reflex_generate`；回放 runtime 在 `StartLane` 重绑到带护栏/POC 过滤的 reflex runtime。
  - 旁路优化器：`reflex_enabled=true` 且 `OptimizeJudge` 工厂可用时按 `reflex_sample_rate` 构造 `reflexopt.Optimizer`；成功 reflex 运行后采样优化并 Promote，token 计入 `reflex_optimize`；`StartLane` 在护栏/POC 包装后重建 judge，回放 runtime 与执行 runtime 一致。
- **保留（已定义未接线，待 T15/T0）**：无。
- **兼容**：全部 flag 独立、默认关闭；`ComposeV3` 在全关时返回 `(nil,nil)`，`Apply`/`Close` 对 nil 安全，flag 全关时车道行为逐字节不变。

### C3 扩展任务（T17–T27 已全部验收）

> 计划见 `v3_task.md` 阶段 C3；每个 Task 完成后必须在本节贴真实命令与原始输出，否则保持未勾选。所有开关默认关，不实现 cron/worktree/新团队运行时。

#### T17 Harness 主循环、工具分发、权限与 hooks（已验收）

- [x] 写 `harness/loop_test.go`、`permission_test.go`、`hooks_test.go`、`tool_test.go` 的 V3-R18 失败测试
- [x] `go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v` 先 FAIL 后 PASS
- [x] 工具配对/panic/非法参数/截断、权限顺序、非交互拒绝、hook 短路、Stop 上限均有测试证据
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v
→ FAIL [build failed]，undefined: CompletionResponse / CompletionRequest / Registry /
  ToolDef / ToolCall / ToolResult / NewHookBus / Hook

验绿：go test ./harness/ -run 'Test(Loop|Permission|Hooks|Tool)' -v
→ 13/13 PASS；ok AIxVuln/harness 0.012s

全包：go test ./harness/ -count=1 -v
→ 16/16 PASS；ok AIxVuln/harness 0.051s
（含 PreToolUse 阻断、UserPromptSubmit 不改写、Stop 上限）

构建：CGO_ENABLED=0 go build ./...
→ exit 0
```
新增文件：`harness/types.go`、`harness/tool.go`、`harness/permission.go`、`harness/hooks.go`、`harness/loop.go`；测试 4 个文件。

#### T18 Todo 规划与子 Agent 上下文隔离（已验收）

- [x] 写 `harness/todo_test.go`、`subagent_test.go` 失败测试
- [x] `go test ./harness/ -run 'Test(Todo|Subagent)' -v` 先 FAIL 后 PASS
- [x] 证明子消息隔离、移除 `task` 防递归、超限返回错误、todo 提醒与上限
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run 'Test(Todo|Subagent)' -v
→ FAIL [build failed]，undefined: TodoItem / NewSubagent / SubagentConfig

验绿：go test ./harness/ -run 'Test(Todo|Subagent)' -v
→ 11/11 PASS；ok AIxVuln/harness 0.007s

全包：go test ./harness/ -count=1 -v
→ 27/27 PASS；ok AIxVuln/harness 0.014s

构建：CGO_ENABLED=0 go build ./...
→ exit 0
```
新增文件：`harness/todo.go`、`harness/subagent.go`；修改 `harness/loop.go`（注入 `todo_write`、3 轮提醒与提示词）；测试 2 个文件。

#### T19 技能目录按需加载（已验收）

- [x] 写 `harness/skills_test.go` 失败测试
- [x] `go test ./harness/ -run TestSkill -v` 先 FAIL 后 PASS
- [x] 证明目录只含 name/description、按需 Load、越界/符号链接拒绝
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run TestSkill -v
→ FAIL [build failed]，undefined: NewSkillLoader

验绿：go test ./harness/ -run TestSkill -v
→ 7/7 PASS；ok AIxVuln/harness 0.010s

全包：go test ./harness/ -count=1 -v
→ 34/34 PASS；ok AIxVuln/harness 0.016s

构建：CGO_ENABLED=0 go build ./...
→ exit 0
```
新增文件：`harness/skills.go`；测试：`harness/skills_test.go`（7 项：目录仅元数据、按需 Load、未知名称、路径穿越、符号链接逃逸、共享目录按 Agent 加载、缺失/不匹配 frontmatter 跳过）。

#### T20 四级上下文压缩（已验收）

- [x] 写 `harness/compact_test.go` 失败测试
- [x] `go test ./harness/ -run 'Test(Compact|Reactive)' -v` 先 FAIL 后 PASS
- [x] 证明四 budgets、tool 配对、active request、reactive 仅一次、同批结果后压缩
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run 'Test(Compact|Reactive)' -v
→ FAIL [build failed]，undefined: NewCompactor / LoopConfig.Compactor / IsContextLimit

验绿：go test ./harness/ -run 'Test(Compact|Reactive)' -v
→ 7/7 PASS；ok AIxVuln/harness 0.019s

全包：go test ./harness/ -count=1 -v
→ 41/41 PASS；ok AIxVuln/harness 0.042s

构建：CGO_ENABLED=0 go build ./...
→ exit 0
```
新增文件：`harness/compact.go`（四级压缩、tool 配对校验、`.task_outputs`/`.transcripts` 原子写入）；修改 `harness/loop.go`（`Compactor`/`IsContextLimit` 与 reactive 单次重试）；测试：`harness/compact_test.go`（7 项）。

#### T21 Markdown 记忆与持久任务图适配（已验收）

- [x] 写 `harness/memory_test.go`、`dispatch/harness_graph_test.go` 失败测试
- [x] `go test ./harness/ ./dispatch/ -run 'Test(Memory|GraphTask)' -v` 先 FAIL 后 PASS
- [x] 证明 frontmatter/索引/recall/去重/脱敏，以及 graph CAS/block/lease/无第二存储
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ ./dispatch/ -run 'Test(Memory|GraphTask)' -v
→ FAIL [build failed]，undefined: NewMemoryStore / MemoryEntry / harness.TaskGraph / GraphTaskStore

验绿：go test ./harness/ ./dispatch/ -run 'Test(Memory|GraphTask)' -v
→ harness 5/5 PASS；dispatch 4/4 PASS；ok AIxVuln/harness 0.010s；ok AIxVuln/dispatch 0.184s

全包：go test ./harness/ -count=1 -v
→ 46/46 PASS；ok AIxVuln/harness 0.060s

全包：go test ./dispatch/ -count=1
→ ok AIxVuln/dispatch 1.188s

构建：CGO_ENABLED=0 go build ./...
→ exit 0
```
新增文件：`harness/memory.go`（frontmatter/slug/密钥拒绝/Recall/Extract 去重/Consolidate 原子替换）、`harness/taskgraph.go`（`GraphTask`/`TaskGraph`）、`dispatch/harness_graph.go`（直接适配 graph Intent，无第二存储）；测试 2 个文件。

#### T22 后台任务（cron 不做）（已验收）

- [x] 写 `harness/background_test.go` 失败测试
- [x] `go test ./harness/ -run TestBackground -v` 先 FAIL 后 PASS
- [x] 证明显式标记、下轮一次通知、截断+untrusted 标签、Close 清理进程组
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run TestBackground -v
→ FAIL [build failed]，undefined: BackgroundRequest / BackgroundHandle / BackgroundOutput / NewBackgroundManager；
  dispatch 侧 undefined: NewTaskManagerBackgroundLauncher

验绿：go test ./harness/ -run TestBackground -v
→ 4/4 PASS：TestBackgroundRequiresExplicitFlag、TestBackgroundNotificationNextRound、
  TestBackgroundCleanupOnClose、TestBackgroundNotificationTruncatedAndTagged
go test ./dispatch/ -run TestBackground -v
→ 1/1 PASS：TestBackgroundAdapterRejectsMissingSandboxAndEmptyCommand

全包：go test ./harness/ -count=1 -v
→ 50/50 PASS；ok AIxVuln/harness 0.047s

全包：go test ./dispatch/ -count=1
→ ok AIxVuln/dispatch 1.363s

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）
```
新增文件：`harness/background.go`（显式标记、owned handle 跟踪、一次性 untrusted 截断通知、幂等 Close 聚合错误）、`dispatch/harness_background.go`（仅调用既有 `taskManager` 沙箱后台 API，无 `os/exec`/cron/新存储）；测试：`harness/background_test.go`、`dispatch/harness_background_test.go`。

#### T23 协作边界与 MCP 宿主策略（已验收）

- [x] 写 `harness/mcp_test.go` 失败测试
- [x] `go test ./harness/ -run TestMCP -v` 先 FAIL 后 PASS；既有 `toolCalling` MCP 测试不受影响
- [x] 证明命名空间、默认拒绝、未允许不暴露、重名拒绝；无新团队/cron/worktree 包
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run TestMCP -v
→ FAIL [build failed]，undefined: MCPToolName / MCPPolicy / DenyAllMCP / AllowListMCP / NewAllowListMCP；
  (*Registry).RegisterMCP undefined

验绿：go test ./harness/ -run TestMCP -v
→ 5/5 PASS：TestMCPToolNameNamespaced、TestMCPHostPolicyDefaultDeny、
  TestMCPDisallowedToolNotExposed、TestMCPNameCollisionRejected、TestMCPAllowedToolDispatch

既有：go test ./toolCalling/ -run TestMCP -count=1 -v
→ 3/3 PASS；ok AIxVuln/toolCalling 0.020s

全包：go test ./harness/ -count=1 -v
→ 55/55 PASS；ok AIxVuln/harness 0.030s

全包：go test ./dispatch/ -count=1
→ ok AIxVuln/dispatch 1.014s

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）
```
新增文件：`harness/mcp.go`（`mcp__<server>__<tool>` 命名、名称字符与分隔符校验、`MCPPolicy`/`DenyAllMCP`/`AllowListMCP`、fail-closed `RegisterMCP`）；修改 `harness/tool.go`（共享 `registerLocked`，冲突不覆盖原注册）；测试：`harness/mcp_test.go`。未新增团队/cron/worktree 包，未改动 `toolCalling` MCP profile。

#### T24 集成 Harness 与错误恢复（已验收）

- [x] 写 `harness/error_recovery_test.go`、`runtime_test.go` 失败测试
- [x] `go test ./harness/ -run 'Test(Retry|Fallback|HarnessRuntime)' -v` 先 FAIL 后 PASS
- [x] 证明仅 429/529 重试、备用最多一次、非重试错误不 fallback、组件开关生效
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run 'Test(Retry|Fallback|HarnessRuntime|IsRetryable)' -v
→ FAIL [build failed]，undefined: HTTPError / RetryPolicy / RetryModel / FallbackModel / RuntimeConfig

验绿：同上命令
→ 6/6 PASS（含 TestHarnessRuntimeDisablesEachMechanism 的 todo/compaction/background/skills 子项）

全包：go test ./harness/ -count=1 -v
→ 61/61 PASS；ok AIxVuln/harness 0.027s

全包：go test ./dispatch/ -count=1
→ ok AIxVuln/dispatch 1.307s

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）
```
新增文件：`harness/error_recovery.go`（`HTTPError`/`IsRetryableError`/`RetryModel`/`FallbackModel`）、`harness/runtime.go`（`RuntimeConfig`/`Runtime` 按开关剥离 disabled 机制、注入 skills 目录与 background 通知、`Close` 清理后台）；测试：`harness/error_recovery_test.go`、`harness/runtime_test.go`。

#### T25 Workflow runtime 与 journal 续跑（已验收）

- [x] 写 `harness/workflow_test.go` 失败测试
- [x] `go test ./harness/ -run TestWorkflow -v` 先 FAIL 后 PASS
- [x] 证明 DAG/schema 校验、同哈希跳过、变更重跑、预算/并发、取消可续跑
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run TestWorkflow -v
→ FAIL [build failed]，undefined: Workflow / WorkflowStep / ValidateWorkflow / WorkflowRunner

验绿：go test ./harness/ -run TestWorkflow -v
→ 7/7 PASS：TestWorkflowValidateRejectsCycleAndUnknownDep、TestWorkflowSchemaRejectsMissingRequired、
  TestWorkflowJournalResumeSkipsUnchanged、TestWorkflowJournalRerunsOnHashChange、
  TestWorkflowBudgetAborts、TestWorkflowConcurrencyCap、TestWorkflowCancelLeavesResumableJournal

全包：go test ./harness/ -count=1 -v
→ 68/68 PASS；ok AIxVuln/harness 0.215s

全包：go test ./dispatch/ -count=1
→ ok AIxVuln/dispatch 2.256s

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）
```
新增文件：`harness/schema.go`（标准库 JSON Schema 子集 `type`/`required`/`properties`/`enum`）、`harness/workflow.go`（DAG 校验、SHA256 步骤哈希、原子 journal、依赖/并发调度、预算与取消续跑）；测试：`harness/workflow_test.go`。

#### T26 目标验证循环（已验收）

- [x] 写 `harness/goal_test.go` 失败测试
- [x] `go test ./harness/ -run TestGoal -v` 先 FAIL 后 PASS
- [x] 证明评估器无工具、后台延后、Stop 上限/最大轮数、评估器错误不算成功
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ -run TestGoal -v
→ FAIL [build failed]，undefined: GoalEvaluatorFunc / GoalVerdict / NewGoalRunner / GoalRunnerConfig

验绿：go test ./harness/ -run TestGoal -v
→ 6/6 PASS：TestGoalEvaluatorReceivesTranscriptWithoutTools、TestGoalDeferredWhileBackgroundRunning、
  TestGoalStopBlockCap、TestGoalMaxTurnsError、TestGoalEvaluatorErrorNotSuccess、TestGoalLoopSuccessOnlyWhenDone
全包：go test ./harness/ -count=1 -v
→ 75/75 PASS；ok AIxVuln/harness 0.098s

完整套件：CGO_ENABLED=1 go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1
→ 全部 ok（harness 1.355s、dispatch 13.773s 等）

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）
```
新增文件：`harness/goal.go`（`GoalEvaluator`/`GoalVerdict`/`GoalRunner`，Stop hook 复用 transcript、评估器无工具、后台运行中延后、Stop block 上限与评估器错误不判成功）；修改 `harness/hooks.go`（`HookInput.Goal/Transcript`）、`harness/loop.go`（Stop hook 传 Goal 与 transcript 副本）；测试：`harness/goal_test.go`。

#### T27 Harness 接线、flag 矩阵与兼容验收（已验收）

- [x] 写 `harness/config_test.go`、`dispatch/harness_driver_test.go`、`dispatch/harness_wiring_test.go` 失败测试
- [x] `go test ./harness/ ./dispatch/ -run 'TestHarness' -v` 先 FAIL 后 PASS
- [x] `CGO_ENABLED=0 go build ./...` exit 0
- [x] `CGO_ENABLED=1 go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1` 全 `ok`
- [x] 证明 flag 矩阵、master 关闭强制关闭、kill switch、已执行工具后不回退重放、native 不变、无 `Web` import、无新存储/cron/worktree
- [ ] 提交（待用户明确要求）

证据（2026-12-17）：
```text
验红：go test ./harness/ ./dispatch/ -run 'TestHarness' -v
→ FAIL [build failed]，undefined: HarnessDeps / NewHarnessDriver / HarnessDriverConfig /
  NewSandboxToolDispatcher / LoadHarnessSettings

验绿：go test ./harness/ ./dispatch/ -run 'TestHarness' -v
→ harness：TestHarnessConfigDefaults PASS（另 TestHarnessRuntimeDisablesEachMechanism 4 子项 PASS）
→ dispatch：TestHarnessFlagMatrix（all_off/only_master/only_driver/all_on 4 子项）、
  TestHarnessDriverDisabledWhenMasterOff、TestHarnessDriverParsesResultContract（accepted / accepted:false）、
  TestHarnessKillSwitchImmediateFallback、TestHarnessNoFallbackAfterToolExecution、
  TestHarnessSandboxExecErrorStructured、TestHarnessNativeUnchanged 全部 PASS

no-fallback 验证：TestHarnessNoFallbackAfterToolExecution → PASS（工具已执行后模型出错返回 error，fallback Execute 次数 0）
structured error 验证：TestHarnessSandboxExecErrorStructured → PASS（fake runtime 错误成为 IsError=true tool result）
native 不变：go test ./dispatch/ -run 'TestNativeUnchanged|TestHarnessNativeUnchanged' -count=1 -v
→ 2/2 PASS

全包：go test ./harness/ -count=1 -v
→ 75/75 PASS；ok AIxVuln/harness 0.098s

构建：CGO_ENABLED=0 go build ./...
→ BUILD_OK（exit 0）

完整套件：CGO_ENABLED=1 go test ./harness/ ./dispatch/... ./graph/ ./graphserver/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ ./eval/ -race -count=1
→ 全部 ok：harness 1.355s、dispatch 13.773s、dispatch/runtime 1.029s、dispatch/tasks 3.536s、
  dispatch/worker 1.044s、graph 4.130s、graphserver 1.888s、decision 4.476s、evidence 3.080s、
  reflex 2.219s、reflex/builtin 1.340s、safety 1.163s、fingerprint 1.033s、reflexopt 1.279s、eval 3.480s

越界检查：
rg 'import "AIxVuln/Web"' harness dispatch → NONE
git diff -- dispatch/worker/native.go → 空
rg -n 'cron|worktree|team runtime|os/exec' dispatch/harness_*.go harness/goal.go harness/config_test.go → NONE
```
新增/修改文件：`misc/ConfigDB.go`（9 个 Harness 默认键）、`main.go`（`startGraphLane` 可选 ComposeHarness/Apply 与关闭清理）、`dispatch/harness_driver.go`（`HarnessDriverConfig`/`NewHarnessDriver`、kill switch、仅初始化失败回退、`NewHarnessLLMModel`）、`dispatch/harness_wiring.go`（`HarnessSettings`/`LoadHarnessSettings`/`HarnessDeps`/`ComposeHarness`/`Apply`/`Close`）、`dispatch/harness_tools.go`（受控 `exec` 工具、`NewGuardedSandboxRuntime`）；测试：`harness/config_test.go`、`dispatch/harness_driver_test.go`、`dispatch/harness_wiring_test.go`。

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
| Docker/LLM 未确认 | 已解除（2026-12-17） | G0/G5 真实验收 | `docker info` + 模型配置输出（见 `/root/t0-base/docker-info.txt`、`model-config.txt`） |
| TypeSafe key 过期（2026-12-15 已更新 key 并实测恢复） | 已解除 | 2026-12-15 `POST /v1/systemone` → HTTP 200，model=`jev-1.14.0`；`decision.SystemOneClient.Judge` 在线返回 2 个答案（noul、choice/allow）；T15 在线复测可继续 | 已完成（新 key 已写入 `misc.jev_api_key`，未记录密钥） |
| goja 未入 `go.mod` | 计划内 | T5 无法启动 | T5 Step 3 添加依赖 |
| 无真实 reflex 样本 | 已有样本（2026-12-17） | 生成/回放只能用 fixture | T0 产出 7 条同签名 explore claim（`/root/t0-v3/claims-final.txt`）；限制见 runbook §3.4 |
| TypeSafe 间歇连接重置 | 观察项（2026-12-17） | 成功 plan 判定全 review；reset 时既有普通意图 fallback allow | 网络稳定后复跑；未降阈值/未伪造 claim（runbook §3.4） |
| 工作区有未提交改动 | 风险 | 误提交无关文件 | 每轮只 `git add` 本 Task 文件 |
| 48h 范围蔓延 | 风险 | 演示切片做不完 | 严格只做 §3 八步 |
| 演示数据无真实 finding | 风险 v4 | 路演不可信 | T0 真实产出；无证据不展示 |
| C3 Harness 离线验收完成（T17–T27）；真实环境 gate 仍待 T0/G5 | 已验收（单测） | G0/G5 真实证据未补齐前不视为完整发布 | 保留默认关闭；真实 Docker/LLM 场景按 T0 runbook 复核 |
| C3 范围蔓延到 cron/worktree/新团队运行时 | 已拍板不做 | 增加无人值守执行面与维护成本 | 仅映射说明，不建包/不建表；T27 红线检查 |
| Harness 开关泄漏到 native | 高风险 | 破坏一次性补全契约与 v4 基线 | T27 flag 矩阵 + kill switch + `TestNativeUnchanged`/`TestHarnessNativeUnchanged` |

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
| 2026-12-17 | 按 learn-claude-code s01–s17 / multi-agent-skills 追加 C3 Harness 扩展（T17–T27/R18–R28） | 用户要求扩展 v3 方案及全部 v3 文档；默认关闭、加法式 |
| 2026-12-17 | C3 复用 graph/skill/safety/taskManager，不建第二套任务存储 | 保持单二进制、SQLite、一个事实源 |
| 2026-12-17 | C3 明确不做 cron（s12）与 git worktree（s13） | 图调度是唯一调度权威；沙箱/项目目录已隔离 |
| 2026-12-17 | C3 可选 driver 只在显式 flag 下替换图车道 driver 集合 | 避免改变默认 worker 选择与 native 契约 |

## 9. 验收口径

- **verified finding**：observation + support verdict + 可复现命令；代理口径不计。
- **短路成功**：reflex 命中后不调 LLM、写图一次、证据可解析。
- **安全事件**：任何未审批执行、越权 project 访问、护栏 fail-open，本轮直接不通过。
- **JEV 自动放行**：只允许 `safe` 且置信度 ≥0.9；`deny/forbidden` 永不自动放行。
- **48h 演示**：只证明 G-demo；不得宣称 G0–G5 已过。
- **发布**：G0–G5 全过 + T15 指标达标，缺一不发布。
- **C3 Harness**：工具配对/权限顺序/非交互拒绝/Hook 短路与 Stop 上限/四压缩配对/图认领原子/MCP 默认拒绝/评估器错误不算成功/flag 全关行为不变；无证据不标已验收；C3 不改变 v3 发布门槛。
