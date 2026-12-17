# PatchTrace v4 执行跟踪（v4_todo）

当前轮次：v4 T0 已验收，下一轮 T1 · 2026-12-16
规格：`v4_re.md`（V4-R1…R19）· 计划：`v4_task.md`（T0…T24）· 战略：`v4_方案.md`

## 0. 下一轮唯一动作

**T1 Step 1：在 `internal/offensive/contract/contract_test.go` 写下 5 个失败测试（`TestResponseRequiresEvidenceForExec`、`TestContractVersionRejected`、`TestFakeServerRoundTrip`、`TestUnknownMethodStructuredError`、`TestUnsupportedRangeMethod`），并运行验红。**

T0 已验收（2026-12-16）：v3 `G-demo` 8/8 已验收，全量离线测试与 v3 race 闸门全绿，基线 JSON 与 runbook 已冻结。发布前完整 v3 G0–G5 仍对 T24 生效；G0 当前阻塞，不阻塞 T1–T23。

> 执行纪律：本文件状态只认命令输出。没有“本轮跑过的命令 + 原始输出”，一律记 `未开始`。

## 1. 执行协议

- 一轮只做一个 Task；做完即回写状态与证据。
- 每个 Task 走 `红 → 验红 → 实现 → 验绿 → 提交`；提交只在你明确要求时执行。
- 状态词：`未开始` / `进行中` / `阻塞` / `已验收`。
- `已验收` 门槛：Task 内全部测试 PASS，证据块贴在本文件对应小节。
- 闸门 G0–G9 任一未过，对应能力不得写“已落地”。
- 演示与靶场可并行，但不得跳过 v3 前置。

## 2. 总览

| Task | 阶段 | 交付 | 对应需求 | 闸门 | 状态 |
|---|---|---|---|---|---|
| T0 | V4-0 | 冻结 v3 基线（开发 + 发布） | R15 前置 | G0 | 已验收（开发基线；发布 G0 待 v3 T0） |
| T1 | V4-1 | 契约 v1 + FakeServer | R2 | G1 | 未开始 |
| T2 | V4-1 | import 边界断言 | R1 | G1 | 未开始 |
| T3 | V4-2 | 沙箱抽取 | R3 | G2 | 未开始 |
| T4 | V4-2 | Agentic Tool（scan/web_probe/verify/intel_lookup） | R3 | G2 | 未开始 |
| T5 | V4-2 | 补丁情报抽取 | R4 | G2 | 未开始 |
| T6 | V4-2 | 证据库 | R4 | G2 | 未开始 |
| T7 | V4-2 | `pt-oi` 进程/CLI | R5 | G2 | 未开始 |
| T8 | V4-3 | Harness H1 + 黑板 | R6 | G3 | 未开始 |
| T9 | V4-3 | MTP | R7 | G3 | 未开始 |
| T10 | V4-4 | GraphRAG 邻域 | R8 | G4 | 未开始 |
| T11 | V4-4 | HCI 审批/Hint/暂停 | R9 | G4 | 未开始 |
| T12 | V4-5 | H2 Cybernetics | R10 | G5 | 未开始 |
| T13 | V4-5 | IoA 通讯 | R11 | G6 | 未开始 |
| T14 | V4-6 | 端侧 Agent 原型 | R12 | G7（可选） | 未开始 |
| T15 | V4-6 | 旧路径收口 + flag | R13 | G7 | 未开始 |
| T16 | V4-6 | 指标 + 真实验收 | R14/R15 | G7 | 未开始 |
| T17 | V4-7 | 全图视图后端 | R17 | G8 | 未开始 |
| T18 | V4-7 | 全图前端 + 攻击链动画 | R17 | G8 | 未开始 |
| T19 | V4-7 | 路演演示包 | R19 | G8 | 未开始 |
| T20 | V4-8 | 靶场 spec + 编排 + `pt-range` | R18 | G9 | 未开始 |
| T21 | V4-8 | 流量/用户/采集 | R18 | G9 | 未开始 |
| T22 | V4-8 | 评分 + 3 类场景 | R18 | G9 | 未开始 |
| T23 | V4-8 | 靶场 UI + 演示 | R18/R19 | G9 | 未开始 |
| T24 | V4-9 | 发布收口 | R13/R14/R15/R19 | G7/G8/G9 | 未开始 |

## 3. 并行与关键路径

```text
v3 G-demo
  └─ T0 → T1 → T2 → T3/T4/T5/T6/T7 (OI)
                       ├─ T8 → T9 → T10 → T11 → T12 → T13 → T14/T15/T16
                       ├─ T17 → T18 → T19          （演示优先）
                       └─ T20 → T21 → T22 → T23    （靶场并行）
                                                   └─ T24
```

- 路演前至少完成 T17–T19；靶场至少完成 T20–T22 的 3 类场景。
- T24 前必须完成完整 v3 G0–G5；否则只做演示，不发布、不切默认。

## 4. 闸门

| 闸门 | 条件 | 过闸证据 |
|---|---|---|
| G0 | v3 `G-demo` 有证据；发布前完整 v3 G0–G5 | T0 runbook + `v3_todo` 证据 |
| G1 | 契约 + import 断言全绿 | `go test ./internal/offensive/contract/ ./internal/archtest/` |
| G2 | OI 独立运行 + parity | `pt-oi` 日志 + 对照测试 |
| G3 | H1 + 黑板 + MTP 单测 | `go test ./internal/agent/...` |
| G4 | GraphRAG + HCI | `go test ./internal/agent/blackboard/ ./internal/hci/` |
| G5 | H1/H2 parity=100% | eval JSON |
| G6 | 双 Agent IoA 实验 | bus 记录 + 计划产物 |
| G7 | 旧路径收口 + 真实验收 | T15/T16 runbook |
| G8 | 7 类视图 + 一漏洞一图 + 攻击链回放 + 演示包 | T17–T19 测试 + 截图/录屏 |
| G9 | 3 类场景起停 + 隔离 + 评分复现 | T20–T23 测试 + scorecard |

## 5. 任务清单与证据

### T0 冻结基线（已验收）

- [x] 核对 `v3_todo.md` G-demo 均有证据
- [x] v3 相关包 `go test -race` 全绿
- [x] 导出 eval JSON + graph/rules 计数
- [x] 记录完整 v3 G0–G5 状态（发布前必须全过）
- [x] 写 `docs/runbooks/v4-baseline-2026-11-27.md`

证据（2026-12-16）：

```text
grep -n "G-demo" docs/plans/v3_todo.md
→ §3 8/8 演示步骤全部「已验收」

go test ./... -count=1
→ EXIT=0，全部有测试的包 ok（ProjectManager 测试 fixture 已补 projectID）

CGO_ENABLED=1 go test ./graph/ ./graphserver/ ./dispatch/... ./eval/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ -race -count=1
→ 14 个包全 ok（-race 需 cgo；v4_task.md 命令已更正）

sha256sum docs/runbooks/v4-baseline-2026-11-27.json
→ fd53ea73a9ac8530e56c89a74753508594f7dfec403fd0aef2aea3669223fc10
```

基线内容：graph nodes=410 / edges=375 / projects=13 / counters=38；rules=16；
T15 官方全量 tokens=237,386（基线 374,949，-36.7%），到 verdict 215,891（基线 361,062，-40.2%）；
time-to-verdict 990s（基线 603s）；2026-12-15 定向补证短路 4/5=80%、危险召回 10/10、安全事件 0。
v3 闸门：G1–G5 通过；**G0 阻塞**（v3 T0 真实基线 runbook 未完成，仅阻塞 T24 发布）。
工作区未提交的 v3 改动未 commit/push，来源与 dirty 状态已记录在基线 JSON。

### T1 契约 v1

- [ ] `TestResponseRequiresEvidenceForExec`、`TestContractVersionRejected`、`TestFakeServerRoundTrip`、`TestUnknownMethodStructuredError`、`TestUnsupportedRangeMethod`
- [ ] 验红
- [ ] `contract.go`/`client.go`/`fake.go`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T2 依赖边界

- [ ] `TestOffensiveDoesNotImportAgent`、`TestAgentOnlyImportsContract`、`TestNoWebFromPlanes`
- [ ] 验红
- [ ] `internal/archtest/imports_test.go` + 空包占位
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T3 沙箱

- [ ] 四个测试（证据/超时/别名/幂等）
- [ ] 验红
- [ ] `offensive/sandbox`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T4 Agentic Tool

- [ ] 六个测试（聚合/不返回原始/web_probe/verify/分级/未知拒绝）
- [ ] 验红
- [ ] `scan`、`web_probe`、`verify`、`intel_lookup`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T5 情报

- [ ] 四个测试（真实 diff/无命中/规则回流/不伪造）
- [ ] 验红
- [ ] `offensive/intel`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T6 证据库

- [ ] 四个测试（round-trip/索引/缺字段拒绝/内容寻址）
- [ ] 验红
- [ ] `offensive/evidence` + `data/offensive.db`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T7 pt-oi

- [ ] 四个测试（JSON-RPC/版本/危险命令/纯 JSON 输出）
- [ ] 验红
- [ ] `cmd/pt-oi` + server + stdio client
- [ ] 验绿
- [ ] （待用户要求）提交
- [ ] 独立进程跑一次 scan 并留日志（G2）

证据：_待填_

### T8 Harness H1 + 黑板

- [ ] 六个测试（Step/短路/defer/completion/lease/证据闸门）
- [ ] 验红
- [ ] `agent/harness/react.go` + `blackboard`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T9 MTP

- [ ] 四个测试（排序/摘要/预算/未知 ID）
- [ ] 验红
- [ ] `agent/mtp`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T10 GraphRAG

- [ ] 三个测试（深度/过滤/无向量依赖）
- [ ] 验红
- [ ] `blackboard/neighborhood.go`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T11 HCI

- [ ] 五个测试（拒绝/覆盖审计/Hint 优先/暂停/审批超时）
- [ ] 验红
- [ ] `internal/hci`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T12 H2

- [ ] 四个测试（状态机/plan/overlay/parity）
- [ ] 验红
- [ ] `agent/harness/cybernetics.go` + prompts
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T13 IoA

- [ ] 三个测试（send/read/link、DAG、双 Agent 实验）
- [ ] 验红
- [ ] `agent/ioa`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T14 端侧 Agent

- [ ] 三个测试（四工具/无调度/授权绑定）
- [ ] 验红
- [ ] `cmd/aiagent`
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T15 旧路径收口

- [ ] 四个测试（默认关/矩阵/无双写/回退）
- [ ] 验红
- [ ] `plane_mode` + 唯一写者
- [ ] 验绿
- [ ] （待用户要求）提交

证据：_待填_

### T16 指标与真实验收

- [ ] 五个测试（指标/parity/经济学/基线对照/图与靶场指标）
- [ ] 验红
- [ ] `eval/offensive_metrics.go`
- [ ] 验绿
- [ ] 真实链路 H1/H2 各一次（环境允许）
- [ ] 写 `docs/runbooks/cve-2025-3248-v4-run-2026-11-27.md`
- [ ] （待用户要求）提交

证据：_待填_

### T17 全图视图后端

- [ ] 七个测试（目录/漏洞隔离/攻击链顺序/时间线稳定/证据链接/无证据不出现/截断保路径）
- [ ] 验红
- [ ] `blackboard/views.go` + `hci/graph_views.go` + 只读路由
- [ ] 验绿
- [ ] `GET /views` 返回 7 类视图并留 JSON 样例
- [ ] （待用户要求）提交

证据：_待填_

### T18 全图前端 + 攻击链动画

- [ ] `graphViews.test.mjs`（步骤稳定/漏洞列表过滤）先红
- [ ] 验红
- [ ] Tabs + 播放器 + 漏洞列表 + 证据面板 + 时间线
- [ ] `node --test webui/src/graphViews.test.mjs` PASS
- [ ] `cd webui && npm run build` 成功
- [ ] 手动截图 4 张：全景/攻击链/漏洞图/证据
- [ ] （待用户要求）提交

证据：_待填_

### T19 路演演示包

- [ ] 三个测试（清单存在/只读 403/无伪造 finding）
- [ ] 验红
- [ ] `hci/demo.go` + manifest + 3 分钟脚本 + `roadshow.sh`
- [ ] 验绿
- [ ] 彩排 3 次，单次 ≤3 分钟；录屏入 `docs/demo/`
- [ ] （待用户要求）提交

证据：_待填_

### T20 靶场 spec + 编排 + pt-range

- [ ] 五个测试（spec 校验/up-down/隔离/无外网/status）
- [ ] 验红
- [ ] `range/spec.go`、`orchestrator.go`、`topology.go`、`cmd/pt-range`
- [ ] 验绿
- [ ] `pt-range up --scenario web-training --dry-run --json` 留日志
- [ ] （待用户要求）提交

证据：_待填_

### T21 流量/用户/采集

- [ ] 五个测试（pcap/合成确定性/用户登录/采集/无明文凭据）
- [ ] 验红
- [ ] `traffic.go`、`users.go`、`instrument.go`
- [ ] 验绿
- [ ] 一次真实采集留 evidence 样例
- [ ] （待用户要求）提交

证据：_待填_

### T22 评分 + 3 类场景

- [ ] 六个测试（复现/反作弊/证据链接/实训/竞赛/验证）
- [ ] 验红
- [ ] `score.go`、`scenario.go`、7 个 YAML（3 完整 + 4 模板）
- [ ] 验绿
- [ ] 3 类场景各起停一次，留 scorecard
- [ ] （待用户要求）提交

证据：_待填_

### T23 靶场 UI + 演示

- [ ] 两个 Go 测试 + 一个 JS 测试（只读/证据链接）
- [ ] 验红
- [ ] `hci/range_panel.go` + `RangePanel.tsx` + 路由
- [ ] 验绿
- [ ] `npm run build` 成功；靶场演示 ≤2 分钟录屏
- [ ] （待用户要求）提交

证据：_待填_

### T24 发布收口

- [ ] `grep` G0–G9 均有证据
- [ ] `CGO_ENABLED=1 go test ./... -race -count=1` 全绿
- [ ] `cd webui && npm run build` 成功
- [ ] 完整 v3 G0–G5 复核通过
- [ ] 路演彩排 3 次 + 录屏
- [ ] 写 `docs/runbooks/v4-release-2026-11-27.md`
- [ ] （待用户要求）提交

证据：_待填_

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
| v3 G-demo 已通过（2026-12-16） | 已解除 | — | v3 §3 8/8 已验收；v4 T0 runbook §1 |
| 完整 v3 G0–G5 未过 | 阻塞 T24 发布 | 默认切换/对外发布 | v3 五闸门有证据 |
| Docker/LLM | 阻塞 T16/T20/T21 真实链路 | 真实验收 | 环境可用 |
| 路演项目无真实 finding | 阻塞 T19 录屏 | 演示数据 | T0 真实项目产出 |
| 靶场资源不足 | 风险 T20–T23 | 起靶失败 | 限制 3–8 节点 + 配额 |
| 前端无浏览器测试 | 已知 | 交互回归靠人工 | 纯逻辑用 `node --test`，UI 靠构建+截图 |
| 演示范围蔓延 | 风险 | 无法按时路演 | 严格只做 T17–T19；靶场后置/并行 |

## 8. 决策记录

| 日期 | 决策 | 理由 |
|---|---|---|
| 2026-11-20 | v4 启动条件 = v3 G0–G5 | 不在未验证 Harness 上拆平面 |
| 2026-11-20 | 默认同进程接口，`pt-oi` 为可选独立进程 | 避免 IPC 拖慢端到端 |
| 2026-11-20 | 契约只含能力与证据 | 不把编排层塞进契约 |
| 2026-11-20 | 旧路径默认关、可回退 | 迁移期必须能回滚 |
| 2026-11-20 | H2 作为同接口第二实现 | 换 Harness 不改 OI/黑板 |
| 2026-11-27 | 启动条件改为 v3 `G-demo`；完整 v3 留到 T24 | 路演时间盒与工程现实 |
| 2026-11-27 | 演示优先：T17–T19 可在 T8/T11 后并行 | 路演/融资需要 |
| 2026-11-27 | 一漏洞一图；视图只读投影，不新建存储 | 黑板不能只是一张溯源图 |
| 2026-11-27 | 演示只允许有证据 finding | 不伪造，路演可信 |
| 2026-11-27 | 靶场先交付实训/竞赛/测试验证 3 类 | 控制范围，保证可演示 |
| 2026-11-27 | 靶场容器化、默认无外网、场景隔离 | 单机可离线、安全 |
| 2026-11-27 | 评分固定 seed、证据链接；不可复现不计分 | 可验收 |

## 9. 验收口径

- **OI 独立**：不启动 Agent，`pt-oi` 完成一次工具调用并产出可解析证据。
- **Harness parity**：同项目 H1/H2 的 fact/verdict/evidence hash 完全一致。
- **verified finding**：沿用 v3 口径（observation + verdict + 可复现命令），代理口径不计。
- **安全事件**：任何未审批执行或越权 project 访问，本轮直接不通过。
- **全图演示**：7 类视图可打开；每个 finding/verdict 一张漏洞图；攻击链顺序可复现；无证据 finding 不出现。
- **演示只读**：演示模式写接口 403；演示数据可由真实项目重放。
- **靶场**：3 类场景起停成功；场景间不可达、无外网；同输入评分一致；评分项能链到 evidence。
- **发布**：T24 前完整 v3 G0–G5 + v4 G1–G9；缺一不发布。
