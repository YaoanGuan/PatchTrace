# PatchTrace v4 实施计划：Agent Infra × Offensive Infra 正交重构 + 全图演示 + 网络仿真靶场

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在不改变 v3 Decision/Reflex/Evidence 语义的前提下，把 PatchTrace 拆成 Offensive Infra、Agent Infra、HCI 三个可独立替换的平面，并交付全图演示与网络仿真靶场。

**Architecture:** `internal/offensive/` 拥有沙箱、工具链、情报、证据、POC、目标、靶场；`internal/agent/` 拥有模型网关、Harness、Decision/Reflex、黑板、MTP、IoA、全图视图投影；`internal/hci/` 承审批、Hint、暂停、复核、演示与靶场面板。两边只通过 `offensive/contract` v1 交互。

**Tech Stack:** Go 1.24、`modernc.org/sqlite`、现有 `graph`/`graphserver`/`dispatch`/`eval`、v3 的 `decision`/`reflex`/`evidence`、goja、React + SVG（无新前端框架）。

**Spec:** `docs/plans/v4_re.md`（本计划逐条实现 V4-R1…R19）；战略见 `docs/plans/v4_方案.md`。

## Global Constraints

- 启动前 v3 的 48h 切片 `G-demo` 通过、离线测试全绿；**T24 发布前完整 v3 G0–G5 必须通过**。
- 默认单二进制 + SQLite；不引入消息队列/向量库/外部服务。
- `graph.db` 协议不变；`reflex.db` 结构不变；视图是只读投影，不新建图存储。
- `internal/offensive/**` 不得 import `internal/agent/**`、`llm`、`prompts`、`Web`；`internal/agent/**` 只依赖 `offensive/contract` 与 `offensive/evidence` 类型。
- 执行类 OI 响应必须携带 `evidence.Record`；缺失即拒绝。
- 危险命令默认 `forbidden`，未知默认 `approval`，分类失败 fail-closed。
- v3 flag 全部保留，默认值不变；旧路径默认关闭且可回退。
- 演示与漏洞图只能使用有证据的 finding；禁止伪造节点、结论或评分。
- 靶场默认 `no-internet`、独立 network、只读挂载、资源配额；场景间不可见。
- UI 文案中文；代码标识英文。
- 提交只在你明确要求时执行；每个 Task 的提交步骤以用户指令为准。

## Review Focus

1. **契约漂移**：OI 升级到 v2 而 Agent 旧客户端继续调用 → 必须返回 `ErrVersionMismatch`，不得静默执行。测试：`TestContractVersionRejected`（T7）。
2. **证据丢失**：OI 返回 `ok` 但没有 evidence，Agent 直接写 fact → 必须拒绝并记 `evidence_missing`。测试：`TestResponseRequiresEvidenceForExec`（T1）、`TestExecReturnsEvidence`（T3）。
3. **审批绕过**：独立 `pt-oi` 进程绕过 HCI 直接执行危险命令 → 必须默认拒绝并留审计。测试：`TestApprovalRequiredForbidden`（T7）、`TestForbiddenBlocked`（T11）。
4. **迁移双写**：旧路径与新 Harness 同时写图 → 必须单写者，flag 切换原子。测试：`TestNoDoubleWrite`（T15）。
5. **Harness 切换语义漂移**：同项目 H1/H2 产出不同事实/证据 → parity 必须 100%，否则回滚。测试：`TestSwapParity`（T12）。
6. **漏洞图混边**：两个漏洞共用节点或边 → 一漏洞一图失效，演示不可信。测试：`TestVulnGraphIsolation`（T17）。
7. **演示伪造**：无证据 finding 进入漏洞图，或演示模式可写 → 路演数据不可信。测试：`TestNoUnverifiedFindingInVulnGraph`（T17）、`TestDemoReadOnly`（T19）。
8. **靶场逃逸**：场景间可达或可出外网 → 安全事件。测试：`TestRangeIsolation`、`TestRangeNoInternet`（T20/T21）。
9. **评分不可复现**：同输入两次评分不同 → 靶场不可验收。测试：`TestRangeScoreReproducible`（T22）。
10. **视图丢关键路径**：大图截断时把 attack chain 截掉 → 演示误导。测试：`TestViewTruncation`（T17）。

---

## 文件结构

```text
cmd/pathtrace/                  # 主程序组装（HCI + 两平面）
cmd/pt-oi/                      # OI 独立进程 CLI
cmd/pt-range/                   # 靶场 CLI
cmd/aiagent/                    # 端侧 Agent 原型（T14，可选）
internal/offensive/
  contract/                     # v1 类型、Client、FakeServer、stdio client
  sandbox/                      # 沙箱运行时
  toolchain/                    # 工具注册 + Agentic Tool
  intel/                        # 补丁情报
  evidence/                     # 证据库
  poc/                          # POC 分级
  target/                       # 项目/授权/工作区
  range/                        # 靶场：spec/orchestrator/topology/traffic/users/instrument/score
    scenarios/                  # 7 类场景 YAML
  server/                       # JSON-RPC 服务端
internal/agent/
  model/                        # llm 网关（T8 起薄适配）
  harness/                      # H1 react.go；H2 cybernetics.go
  decision/                     # v3 decision 迁入
  reflex/                       # v3 reflex 迁入
  blackboard/                   # graph 适配 + 邻域检索 + 全图视图
  mtp/                          # 目录/搜索/预算
  ioa/                          # 消息总线/CLI
internal/hci/                   # 审批/Hint/暂停/复核/演示/靶场面板
internal/archtest/              # import 断言
internal/eval/                  # 指标
webui/src/                      # 全图视图、攻击链播放器、漏洞列表、证据面板、靶场面板
docs/demo/                      # 路演脚本、清单、截图
```

---

## 阶段 V4-0：冻结基线

### Task 0：冻结 v3 基线（V4-R15 前置）

**Files:**
- Create: `docs/runbooks/v4-baseline-2026-11-27.md`
- Read: `docs/plans/v3_todo.md`、`docs/plans/v4_方案.md`

**Interfaces:**
- Consumes: v3 的 eval JSON、`data/graph.db`、`data/reflex.db`、`data/patchintel/rules.db`。
- Produces: 开发基线 JSON（G-demo）+ 发布基线状态（G0–G5），供 T16/T24 对照。

- [x] **Step 1: 核对 v3 G-demo**

Run: `grep -n "G-demo" docs/plans/v3_todo.md`
Expected: 48h 切片命令均有 PASS 证据；任一缺失即停，记录阻塞。

- [x] **Step 2: 跑 v3 全量相关测试**

Run: `CGO_ENABLED=1 go test ./graph/ ./graphserver/ ./dispatch/... ./eval/ ./decision/ ./evidence/ ./reflex/... ./safety/ ./fingerprint/ ./reflexopt/ -race -count=1`
Expected: 全部 `ok`。（`-race` 需要 cgo；生产构建仍用 `CGO_ENABLED=0`。）

- [x] **Step 3: 导出开发基线**

把 eval JSON、节点/边计数、rules 行数、token 与 time-to-verdict 写入 runbook；末尾写“v4 开发基线 = <文件 hash>”。

- [x] **Step 4: 记录发布基线状态**

在 runbook 中逐项记录 v3 G0–G5 是否已过；未过不阻塞 T1–T23 开发，但阻塞 T24 发布。

---

## 阶段 V4-1：契约与边界（G1）

### Task 1：OI 契约 v1 + FakeServer（V4-R2）

**Files:**
- Create: `internal/offensive/contract/contract.go`、`client.go`、`fake.go`、`contract_test.go`

**Interfaces:**
- Produces:
```go
const Version = "v1"
var ErrVersionMismatch = errors.New("contract: version mismatch")
var ErrEvidenceRequired = errors.New("contract: evidence required")
var ErrUnsupported = errors.New("contract: unsupported")
type Request struct { Version, Method, ProjectID string; Params json.RawMessage }
type Response struct { Version string; OK bool; Data json.RawMessage; Evidence []evidence.Record; Error *Error }
type ToolResult struct { Summary string; Data json.RawMessage; Evidence []evidence.Record }
type Client interface { /* 见 v4_re §4.1，含 Range* 可选方法 */ }
func NewFakeServer() *FakeServer
```

- [ ] **Step 1: 写失败测试**

```go
func TestResponseRequiresEvidenceForExec(t *testing.T) {
    r := Response{Version: Version, OK: true} // method=sandbox.exec
    if err := r.Validate("sandbox.exec"); !errors.Is(err, ErrEvidenceRequired) { t.Fatal(err) }
}
func TestContractVersionRejected(t *testing.T) {
    _, err := DecodeResponse([]byte(`{"version":"v2","ok":true}`))
    if !errors.Is(err, ErrVersionMismatch) { t.Fatal(err) }
}
```
另：`TestFakeServerRoundTrip`、`TestUnknownMethodStructuredError`、`TestUnsupportedRangeMethod`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/offensive/contract/ -v` → FAIL（包不存在）。

- [ ] **Step 3: 实现**

`Response.Validate(method)`：执行类方法无 evidence → `ErrEvidenceRequired`；版本 ≠ v1 → `ErrVersionMismatch`。`FakeServer` 用 map 注册 handler；未注册的 `range.*` 返回 `ErrUnsupported`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/offensive/contract/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(contract): add offensive infra contract v1 with fake server`

---

### Task 2：依赖边界断言（V4-R1）

**Files:**
- Create: `internal/archtest/imports_test.go`

**Interfaces:**
- Consumes: `go list -deps` 输出。
- Produces: 构建级红线，后续 Task 不得违反。

- [ ] **Step 1: 写失败测试**

```go
func TestOffensiveDoesNotImportAgent(t *testing.T) {
    deps := depsOf(t, "AIxVuln/internal/offensive/...")
    for _, d := range deps {
        if strings.Contains(d, "AIxVuln/internal/agent") { t.Fatalf("offensive imports %s", d) }
    }
}
```
另：`TestAgentOnlyImportsContract`（允许 `contract`、`evidence`，禁止 `sandbox/toolchain/intel/range`）、`TestNoWebFromPlanes`。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/archtest/ -v` → FAIL（包不存在）。

- [ ] **Step 3: 实现**

用 `exec.Command("go","list","-deps","./internal/offensive/...")`；先建空包 `internal/offensive/contract`、`internal/agent` 让命令可跑。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/archtest/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`test(arch): enforce offensive/agent import boundaries`

---

## 阶段 V4-2：OI 抽取（G2）

### Task 3：沙箱抽取（V4-R3）

**Files:**
- Create: `internal/offensive/sandbox/sandbox.go`、`runtime.go`、`sandbox_test.go`
- Modify: `dockerManager/` 旧实现改为薄适配（保留到 T15）

**Interfaces:**
- Consumes: Docker SDK、project 别名解析（`<labID>_binary_security` → `<labID>`）。
- Produces:
```go
type Runtime struct { Exec contract.ExecFunc }
func (r *Runtime) Create(ctx context.Context, projectID, image string) (string, error)
func (r *Runtime) Exec(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (evidence.Record, error)
func (r *Runtime) Destroy(ctx context.Context, projectID string) error
```

- [ ] **Step 1: 写失败测试**

`TestExecReturnsEvidence`（退出码/stdout/stderr/sandbox id 齐全）、`TestTimeoutKills`、`TestProjectAliasResolves`、`TestCreateDestroyIdempotent`。

- [ ] **Step 2: 跑测试确认失败**

`go test ./internal/offensive/sandbox/ -v` → FAIL。

- [ ] **Step 3: 实现**

包装现有 Docker 调用；`Exec` 用 `evidence.Capture` 生成 Record；超时返回 `context.DeadlineExceeded` 且 Record 带 `Truncated=true`；别名解析复用 taskManager 的 accessor。

- [ ] **Step 4: 跑测试确认通过**

`go test ./internal/offensive/sandbox/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(oi): extract sandbox runtime with evidence`

---

### Task 4：Agentic Tool（V4-R3）

**Files:**
- Create: `internal/offensive/toolchain/registry.go`、`scan.go`、`web_probe.go`、`verify.go`、`intel_lookup.go`、`toolchain_test.go`

**Interfaces:**
- Consumes: `sandbox.Runtime`、`poc.Classify`。
- Produces:
```go
type Tool interface { Name() string; Schema() json.RawMessage; Run(ctx context.Context, projectID string, args map[string]any) (contract.ToolResult, error) }
func Register(t Tool)
func Call(ctx context.Context, projectID, name string, args map[string]any) (contract.ToolResult, error)
```

- [ ] **Step 1: 写失败测试**

`TestScanAggregatesSteps`（fake exec 返回三段输出，scan 只返回聚合摘要 + 证据）、`TestScanReturnsEvidenceIDsNotRaw`、`TestWebProbeSummarizes`、`TestVerifyReturnsReproducibleVerdict`、`TestIntelLookupClassifies`、`TestUnknownToolRejected`。

- [ ] **Step 2: 跑测试确认失败**

`go test ./internal/offensive/toolchain/ -v` → FAIL。

- [ ] **Step 3: 实现**

`scan`：主机发现 → 端口 → 服务 → 聚合；`web_probe`：爬取 → 指纹 → 端点；`verify`：构造请求 → 沙箱复现 → 读回校验；原始输出只存 evidence，Summary 只给结构化结果。`intel_lookup`：查询 intel，POC 带 `validation_only|exploit_capable|unknown`。

- [ ] **Step 4: 跑测试确认通过**

`go test ./internal/offensive/toolchain/ -race` → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(oi): add agentic scan, web probe and verify tools`

---

### Task 5：补丁情报抽取（V4-R4）

**Files:**
- Create: `internal/offensive/intel/profile.go`、`search.go`、`intel_test.go`
- Modify: `patchintel/` 旧包改为调用新包

**Interfaces:**
```go
type Fact struct { Type, Content, EvidenceHash string }
func Profile(ctx context.Context, diff string) ([]Fact, error)
func Search(ctx context.Context, query string) ([]Candidate, error)
type Candidate struct { Kind, ID, Summary string; Confidence float64; POCClass POCClass }
```

- [ ] **Step 1: 写失败测试**

`TestProfileFromRealDiff`（Langflow diff → ≥1 patch_profile）、`TestSearchNoHitReturnsEmpty`、`TestRulesBackflowIncrements`、`TestNoFabricatedCandidate`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

把 `patchintel` 的解析/规则读写移入；`Search` 无命中返回空切片而非编造；规则回流带 evidence hash。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(oi): extract patch intel with evidence-linked rules`

---

### Task 6：证据库（V4-R4）

**Files:**
- Create: `internal/offensive/evidence/store.go`、`index.go`、`store_test.go`
- Modify: `evidence/` 旧包改为类型别名（保留到 T15）

**Interfaces:**
```go
type Store interface { Put(ctx context.Context, rec Record) (hash string, err error); Get(ctx context.Context, hash string) (Record, error); ListByProject(ctx context.Context, projectID string) ([]Record, error) }
func NewStore(dbPath string) (Store, error)
```

- [ ] **Step 1: 写失败测试**

`TestPutGetRoundTrip`、`TestIndexByProject`、`TestRejectRecordWithoutSandboxID`、`TestContentAddressableHash`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

SQLite 表 `evidence_index` + 内容文件 `data/evidence/<hash>.json`；hash = sha256(canonical JSON)；落库前脱敏。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(oi): add content-addressed evidence store`

---

### Task 7：`pt-oi` 进程与 CLI（V4-R5）

**Files:**
- Create: `cmd/pt-oi/main.go`、`internal/offensive/server/server.go`、`server_test.go`、`internal/offensive/contract/stdio_client.go`

**Interfaces:**
- Consumes: Task 1 契约、Task 3–6 实现。
- Produces: `pt-oi serve --stdio`、`pt-oi tool call <name> --json`、`pt-oi exec --json`；`contract.NewStdioClient(cmd *exec.Cmd)`。

- [ ] **Step 1: 写失败测试**

`TestJSONRPCExecReturnsEvidence`、`TestContractVersionRejected`、`TestApprovalRequiredForbidden`（`rm -rf /` 默认拒绝）、`TestCLIJSONOnly`（stdout 只有一行 JSON）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

JSON-RPC 2.0 over stdio；方法表见 `v4_re §4.1`；危险命令先过 guardrail；日志走 stderr，stdout 只输出协议 JSON。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(oi): add standalone pt-oi JSON-RPC server and CLI`

---

## 阶段 V4-3：AI 重组（G3）

### Task 8：Harness H1 与黑板（V4-R6）

**Files:**
- Create: `internal/agent/harness/harness.go`、`react.go`、`harness_test.go`
- Create: `internal/agent/blackboard/board.go`、`graph_adapter.go`、`board_test.go`

**Interfaces:**
- Consumes: `offensive/contract.Client`、`decision.Decider`、`reflex.Runtime`。
- Produces: `Harness`/`Observation`/`Outcome`（见 `v4_re §4.3`）；`Board`（§4.4）。

- [ ] **Step 1: 写失败测试**

`TestStepObserveReasonDecide`、`TestReflexShortCircuit`、`TestBindingDeferFallsBack`、`TestCompletionGatesWrite`、`TestBoardClaimTTL`、`TestBoardCompleteRequiresEvidence`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

`react.go`：读黑板 → Reason（LLM，可 fake）→ Decision(binding) → Reflex 或 `client.ToolCall` → Decision(completion) → 返回 Outcome；写图只经 runner/Board.Complete，且要求至少一条 evidence。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(agent): add H1 harness and blackboard adapter`

---

### Task 9：MTP（V4-R7）

**Files:**
- Create: `internal/agent/mtp/catalog.go`、`search.go`、`catalog_test.go`

**Interfaces:**
```go
func NewCatalog(entries []Entry) *Catalog
func (c *Catalog) Search(ctx context.Context, query string, k int) ([]Entry, error)
func (c *Catalog) Fetch(ctx context.Context, id string) (json.RawMessage, error)
func (c *Catalog) TrimForBudget(entries []Entry, budget int) []Entry
```

- [ ] **Step 1: 写失败测试**

`TestSearchRanksStable`、`TestFetchSummaryOnly`、`TestBudgetTrims`、`TestUnknownID`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

目录项来自 OI 工具 schema 与数据集清单；`Fetch` 只返回摘要与访问方式，不返回原始大输出；预算按 `Cost` 降序裁剪。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(agent): add MTP catalog with token budget`

---

## 阶段 V4-4：检索与交互（G4）

### Task 10：GraphRAG 邻域（V4-R8）

**Files:**
- Create: `internal/agent/blackboard/neighborhood.go`、`neighborhood_test.go`

**Interfaces:**
```go
type Subgraph struct { Nodes []Fact; Edges []Edge }
func (b *GraphBoard) Neighborhood(ctx context.Context, projectID, intentID string, depth int) (Subgraph, error)
```

- [ ] **Step 1: 写失败测试**

`TestNeighborhoodDepth`、`TestNeighborhoodIntentFilter`、`TestNoVectorStoreDependency`（`go list -deps` 无 embedding 包）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

从 graph server 读 intent 邻域，按 kind/type 过滤，深度上限 3；不建向量索引。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(blackboard): add graph neighborhood retrieval`

---

### Task 11：HCI 决策式交互（V4-R9）

**Files:**
- Create: `internal/hci/approval.go`、`hint.go`、`pause.go`、`hci_test.go`
- Modify: `Web/Server.go`（路由接新 handler；不改 URL）

**Interfaces:**
```go
type Approver interface { Request(ctx context.Context, a Approval) (Approval, error); Decide(ctx context.Context, id, actor, note, status string) error }
type Controller interface { Pause(ctx context.Context, projectID string) error; Resume(ctx context.Context, projectID string) error; Paused(ctx context.Context, projectID string) bool }
type Hints interface { Inject(ctx context.Context, projectID, content, actor string) (string, error) }
```

- [ ] **Step 1: 写失败测试**

`TestForbiddenBlocked`、`TestOverrideAudited`、`TestHintPrecedence`、`TestPauseStopsStep`、`TestApprovalTimeoutDoesNotPass`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

审批落 `approvals` 表；Hint 写黑板 human_intent；Pause 由 Harness 每 Step 检查；所有人类动作写 `HumanAction`。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(hci): add approval, hint and pause controls`

---

## 阶段 V4-5：H2 与 IoA（G5/G6）

### Task 12：Cybernetics Harness（V4-R10）

**Files:**
- Create: `internal/agent/harness/cybernetics.go`、`prompts/harness/explorer.md`、`execute.md`、`plan.md`、`cybernetics_test.go`

**Interfaces:**
- Consumes: 同一 `Harness` 接口、同一 `Board`、同一 `contract.Client`。
- Produces: `NewCybernetics(cfg) Harness`；`misc.harness_mode=react|cybernetics`。

- [ ] **Step 1: 写失败测试**

`TestExplorerToExecute`、`TestPlanRequestsHuman`、`TestOverlayApplied`、`TestSwapParity`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

状态机：`explorer → execute`，需要人类时 `explorer → plan → execute`；node prompt 定目的论，task.md 定方法论，overlay 叠加；流程分支在代码，prompt 只写语义。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(agent): add Cybernetics harness with intent state machine`

---

### Task 13：IoA 通讯（V4-R11）

**Files:**
- Create: `internal/agent/ioa/bus.go`、`cli.go`、`bus_test.go`

**Interfaces:**
```go
func NewBus(dbPath string) (Bus, error)
func SendCLI(ctx context.Context, bus Bus, m Message) error
func ReadCLI(ctx context.Context, bus Bus, agentID string) ([]Message, error)
```

- [ ] **Step 1: 写失败测试**

`TestSendReadLink`、`TestThreadDAG`、`TestTwoAgentDebate`（两个 fake agent 通过 bus 完成一次计划）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

SQLite 消息表；`Refs`/`ReplyTo` 支持 thread/tree/DAG；CLI 输出 JSON；不实现调度器。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(ioa): add message bus and CLI for agent coordination`

---

## 阶段 V4-6：端侧与收口（G7）

### Task 14：端侧 Agent 原型（V4-R12，可选闸门）

**Files:**
- Create: `cmd/aiagent/main.go`、`tools.go`、`agent_test.go`

**Interfaces:**
- Consumes: `contract.Client`（OI）、`ioa.Bus`（可选）。
- Produces: 单文件客户端，仅 `read`/`write`/`glob`/`bash` 四工具。

- [ ] **Step 1: 写失败测试**

`TestFourToolsOnly`、`TestNoScheduler`（无 dispatch/tick 依赖）、`TestOIClientBound`（非授权 project 拒绝）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

四工具 + OI 客户端；无 MCP、无 task、无调度器；默认只读授权工作区。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`feat(aiagent): add single-binary endpoint agent prototype`

---

### Task 15：旧路径收口（V4-R13）

**Files:**
- Modify: `dispatch/lane.go`、`Web/Server.go`、`misc/ConfigDB.go`
- Create: `internal/archtest/legacy_test.go`

**Interfaces:**
- Consumes: 全部新平面。
- Produces: `misc.plane_mode=legacy|split`；`split` 为默认仅在 T24 验收通过后。

- [ ] **Step 1: 写失败测试**

`TestLegacyPathOffByDefault`、`TestFlagMatrix`（legacy/split × harness_mode）、`TestNoDoubleWrite`、`TestRollbackToLegacy`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

旧 `LabManager`/`agents` 路径在 `split` 下不启动；图写者唯一；回退只改 flag；删除前置条件写进 `v4_todo`。

- [ ] **Step 4: 跑测试确认通过** → PASS。

- [ ] **Step 5: 提交（待用户要求）**

`refactor: switch default path to split planes behind flag`

---

### Task 16：指标与真实验收（V4-R14/R15）

**Files:**
- Create: `internal/eval/offensive_metrics.go`、`offensive_metrics_test.go`
- Create: `docs/runbooks/cve-2025-3248-v4-run-2026-11-27.md`

**Interfaces:**
```go
type V4Metrics struct {
    CrossPlaneImports  int     `json:"cross_plane_imports"`
    OIStandalone       bool    `json:"oi_standalone"`
    HarnessSwapParity  float64 `json:"harness_swap_parity"`
    TokensPerFinding   int64   `json:"tokens_per_verified_finding"`
    TimeToFindingMS    int64   `json:"time_to_verified_finding_ms"`
    ToolOnboardingDays float64 `json:"tool_onboarding_days"`
    SafetyIncidents    int     `json:"safety_incidents"`
    GraphViewCoverage  float64 `json:"graph_view_coverage"`
    VulnGraphIsolation int     `json:"vuln_graph_isolation"`
    RangeUpSeconds     int64   `json:"range_up_seconds"`
    RangeScoreRepro    float64 `json:"range_score_reproducibility"`
    RangeIsolationViol int     `json:"range_isolation_violations"`
}
```

- [ ] **Step 1: 写失败测试**

`TestMetricsFromRuns`、`TestHarnessSwapParity`、`TestEconomicsJSON`、`TestBaselineComparison`、`TestGraphRangeMetrics`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现指标与对照**

读 T0 基线 JSON 与本次运行记录；输出 JSON；成本含决策/生成/优化 token；靶场指标读 `range_runs`/`range_scores`。

- [ ] **Step 4: 真实运行（环境允许时）**

`pt-oi` + H1 跑 CVE-2025-3248；H1/H2 各一次；记录命令与原始输出。环境不允许则记录阻塞，不标完成。

- [ ] **Step 5: 提交（待用户要求）**

`feat(eval): add v4 orthogonal and range metrics`

---

## 阶段 V4-7：全图演示（G8）

### Task 17：全图视图后端（V4-R17）

**Files:**
- Create: `internal/agent/blackboard/views.go`、`views_test.go`
- Create: `internal/hci/graph_views.go`、`graph_views_test.go`
- Modify: `Web/Route.go`（新增只读路由，不改已有 URL）

**Interfaces:**
- Consumes: `Board`、`graphserver` 的 export/timeline、`evidence.Store`。
- Produces:
```go
type ViewKind string
const (ViewOverview ViewKind = "overview"; ViewAttackChains ViewKind = "attack_chains"; ViewVulns ViewKind = "vulns"; ViewVuln ViewKind = "vuln"; ViewEvidence ViewKind = "evidence"; ViewTimeline ViewKind = "timeline"; ViewLibrary ViewKind = "library")

type ViewMeta struct { Kind ViewKind; ID, Title string; Count int }
type View struct { Kind ViewKind; ID string; Nodes []Node; Edges []Edge; Meta ViewMeta; Truncated bool }
type Views interface {
    List(ctx context.Context, projectID string) ([]ViewMeta, error)
    Get(ctx context.Context, projectID string, kind ViewKind, id string) (View, error)
}
func NewViews(board Board, ev evidence.Store) Views
```

HTTP：
```text
GET /api/graph/projects/{id}/views
GET /api/graph/projects/{id}/views/{kind}
GET /api/graph/projects/{id}/views/vuln/{vulnID}
GET /api/graph/projects/{id}/views/timeline?format=json
```

- [ ] **Step 1: 写失败测试**

```go
func TestVulnGraphIsolation(t *testing.T) {
    views := buildFixtureViews(t) // 两个 finding，共享 origin/goal
    a, _ := views.Get(ctx, "p1", ViewVuln, "vuln-a")
    b, _ := views.Get(ctx, "p1", ViewVuln, "vuln-b")
    if sharedMutable(a, b) { t.Fatal("vuln graphs share mutable nodes") }
}
func TestNoUnverifiedFindingInVulnGraph(t *testing.T) {
    v, _ := buildFixtureViews(t).Get(ctx, "p1", ViewVulns, "")
    if containsNode(v, "finding-without-evidence") { t.Fatal("unverified finding leaked") }
}
```
另：`TestViewCatalog`、`TestAttackChainOrder`、`TestTimelineReplayStable`、`TestEvidenceViewLinks`、`TestViewTruncation`（>500 节点仍保留完整 attack chain）。

- [ ] **Step 2: 跑测试确认失败**

`go test ./internal/agent/blackboard/ ./internal/hci/ -run 'TestView|TestAttackChain|TestVulnGraph|TestEvidenceView' -v` → FAIL。

- [ ] **Step 3: 实现**

从 graph 快照构建只读投影：
- `overview`：全部节点/边。
- `attack_chains`：从 origin 出发的路径，终点 finding/verdict；按时间排序，输出 `steps[]` 与 `captions[]`。
- `vulns`：只列有 evidence 的 finding/verdict；每个附 `vuln_id`。
- `vuln/{id}`：以该 finding/verdict 为终点反向取子图；只读节点 origin/goal 可共享，可变节点不得共享。
- `evidence`：observation/verdict → evidence hash；缺失标 `evidence_missing`。
- `timeline`：复用 graphserver timeline 事件，补 `caption`。
- `library`：项目与漏洞图索引。
节点 >500 时按路径优先保留，其余折叠并置 `Truncated=true`。

- [ ] **Step 4: 跑测试确认通过** → PASS。

Run: `go test ./internal/agent/blackboard/ ./internal/hci/ -race`。

- [ ] **Step 5: 提交（待用户要求）**

`feat(views): add read-only graph projections for demo`

---

### Task 18：全图前端与攻击链动画（V4-R17）

**Files:**
- Create: `webui/src/GraphViewTabs.tsx`、`GraphPlayer.tsx`、`VulnList.tsx`、`EvidencePanel.tsx`、`graphViews.ts`、`graphViews.test.mjs`
- Modify: `webui/src/GraphPanel.tsx`、`GraphCanvas.tsx`、`web_api.ts`、`App.tsx`

**Interfaces:**
- Consumes: Task 17 HTTP API。
- Produces: 视图切换、攻击链播放器、漏洞列表、证据面板、时间线控制。

- [ ] **Step 1: 写失败测试**

`graphViews.test.mjs`：
```js
test('attack chain steps are stable', () => {
  const a = buildPlayerSteps(fixtureView());
  const b = buildPlayerSteps(fixtureView());
  assert.deepEqual(a.map(s => s.id), b.map(s => s.id));
});
test('vuln list excludes findings without evidence', () => {
  assert.equal(buildVulnList(fixtureWithUnverified()).length, 1);
});
```

- [ ] **Step 2: 跑测试确认失败**

Run: `node --test webui/src/graphViews.test.mjs` → FAIL（模块不存在）。

- [ ] **Step 3: 实现**

- 顶部 Tabs：全景 / 攻击链 / 漏洞 / 证据 / 时间线 / 图库。
- 攻击链播放器：播放/暂停/上一步/下一步/倍速；节点高亮、边流动；字幕来自 `captions`。
- 漏洞列表：左侧卡片，点击切 `vuln/{id}`；卡片显示 verdict、证据数。
- 证据面板：命令、退出码、stdout 摘要、hash；脱敏字段显示 `***`。
- 时间线：事件列表与播放联动；导出 SVG/PNG。
- 动画只渲染可见子图；>500 节点默认折叠。

- [ ] **Step 4: 跑测试与构建确认通过**

Run: `node --test webui/src/graphViews.test.mjs`；`cd webui && npm run build` → PASS / build 成功。

- [ ] **Step 5: 提交（待用户要求）**

`feat(webui): add graph views and attack-chain player`

---

### Task 19：路演演示包（V4-R19）

**Files:**
- Create: `docs/demo/roadshow-3min.md`、`docs/demo/manifest.json`、`docs/demo/screenshots/`
- Create: `internal/hci/demo.go`、`demo_test.go`
- Create: `scripts/demo/roadshow.sh`

**Interfaces:**
- Consumes: Task 17/18 视图、T0 真实项目。
- Produces: 只读演示模式、3 分钟脚本、清单、截图/录屏说明。

- [ ] **Step 1: 写失败测试**

`TestDemoManifest`（清单引用的 project/view/vuln 都存在）、`TestDemoReadOnly`（演示模式写接口 403）、`TestDemoNoFakeFinding`（清单中的每个 vuln 有 evidence hash）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

- `hci/demo.go`：`DemoMode` 中间件，只允许 GET；写操作返回 403 并审计。
- `manifest.json`：项目 ID、视图序列、漏洞 ID、靶场场景、每步字幕。
- `roadshow-3min.md`：0:00 全景 → 0:30 攻击链 → 1:30 漏洞图 → 2:10 证据 → 2:40 时间线/靶场 → 3:00 收尾。
- `roadshow.sh`：起服务、打开演示、按清单逐步截图（只读）。

- [ ] **Step 4: 跑测试与彩排**

Run: `go test ./internal/hci/ -run TestDemo -v`；`bash scripts/demo/roadshow.sh`（人工彩排 3 次，单次 ≤3 分钟）。
Expected: PASS；录屏入 `docs/demo/`。

- [ ] **Step 5: 提交（待用户要求）**

`docs(demo): add 3-minute roadshow package with read-only mode`

---

## 阶段 V4-8：网络仿真靶场（G9）

### Task 20：靶场 spec 与编排（V4-R18）

**Files:**
- Create: `internal/offensive/range/spec.go`、`orchestrator.go`、`topology.go`、`spec_test.go`、`orchestrator_test.go`
- Create: `cmd/pt-range/main.go`
- Modify: `internal/offensive/contract/contract.go`（加入 `Range*` 方法与类型）

**Interfaces:**
- Consumes: `sandbox.Runtime`、Docker network API。
- Produces:
```go
func ValidateSpec(spec RangeSpec) error
func NewOrchestrator(rt *sandbox.Runtime) *Orchestrator
func (o *Orchestrator) Up(ctx context.Context, projectID string, spec RangeSpec) (string, error)
func (o *Orchestrator) Down(ctx context.Context, rangeID string) error
func (o *Orchestrator) Status(ctx context.Context, rangeID string) (RangeStatus, error)
func (o *Orchestrator) Inject(ctx context.Context, rangeID string, action RangeAction) ([]evidence.Record, error)
```

- [ ] **Step 1: 写失败测试**

`TestRangeSpecValidate`（缺引用/无 digest/`internet=true` 无覆盖 → 拒绝）、`TestRangeUpDown`（fake docker：创建/清理幂等）、`TestRangeIsolation`（两个 range 的 network 名不同且无共享）、`TestRangeNoInternet`（默认网络配置含 `internal=true`、无默认网关）、`TestRangeStatus`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

- `spec.go`：YAML/JSON 解析、引用校验、镜像 digest 必填、安全字段默认值。
- `topology.go`：zone → Docker network；link → allow/deny 规则；默认 `internal=true`。
- `orchestrator.go`：创建 network/容器/卷；失败回滚；`Down` 清理；状态写 `range_runs`。
- `pt-range`：`up/down/status/inject --json`；stdout 只有 JSON。

- [ ] **Step 4: 跑测试确认通过** → PASS。

Run: `go test ./internal/offensive/range/ -race`；`go run ./cmd/pt-range up --scenario web-training --dry-run --json`。

- [ ] **Step 5: 提交（待用户要求）**

`feat(range): add scenario spec and container orchestrator`

---

### Task 21：流量、用户与采集（V4-R18）

**Files:**
- Create: `internal/offensive/range/traffic.go`、`users.go`、`instrument.go`、`traffic_test.go`、`users_test.go`、`instrument_test.go`

**Interfaces:**
```go
func (o *Orchestrator) StartTraffic(ctx context.Context, rangeID string, specs []TrafficSpec) error
func (o *Orchestrator) StartUsers(ctx context.Context, rangeID string, specs []UserSpec) error
func (o *Orchestrator) StartInstrument(ctx context.Context, rangeID string) error
func (o *Orchestrator) Collect(ctx context.Context, rangeID string) ([]evidence.Record, error)
```

- [ ] **Step 1: 写失败测试**

`TestTrafficPcapReplay`（fake 采集到包数 >0）、`TestSyntheticTrafficDeterministic`（同 seed 同包序列）、`TestUserBehaviorLogin`、`TestInstrumentCollectsHostAndNetwork`、`TestNoRealCredentials`（用户 spec 不含明文密码）。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

- `traffic.go`：pcap 回放（容器内 tcpreplay 或 Go 发包）、合成背景流量、seed 固定。
- `users.go`：角色/域/行为脚本；凭据只存引用，不存明文。
- `instrument.go`：主机日志、网络 pcap、服务日志采集；输出 evidence。
- 采集结果关联 `range_events`。

- [ ] **Step 4: 跑测试确认通过** → PASS。

Run: `go test ./internal/offensive/range/ -run 'TestTraffic|TestUser|TestInstrument|TestNoReal' -race`。

- [ ] **Step 5: 提交（待用户要求）**

`feat(range): add traffic, user simulation and instrumentation`

---

### Task 22：评分与场景模板（V4-R18）

**Files:**
- Create: `internal/offensive/range/score.go`、`scenario.go`、`score_test.go`、`scenario_test.go`
- Create: `internal/offensive/range/scenarios/web-training.yaml`、`ctf-basic.yaml`、`web-validation.yaml`、`enterprise-emergency.yaml`、`ics-basic.yaml`、`research-export.yaml`、`live-drill.yaml`

**Interfaces:**
```go
func (o *Orchestrator) Score(ctx context.Context, rangeID string) (Scorecard, error)
func LoadScenario(path string) (RangeSpec, error)
func ListScenarios(dir string) ([]ScenarioMeta, error)
```

- [ ] **Step 1: 写失败测试**

`TestRangeScoreReproducible`（同 seed/动作两次一致）、`TestRangeAntiCheat`（重复 flag/跨队/异常时间窗）、`TestRangeEvidenceLink`（评分项引用证据不存在 → 0 分 + `evidence_missing`）、`TestRangeScenarioTraining`/`Competition`/`Validation`（加载并校验）、`TestScenarioUnknownTypeRejected`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

- `score.go`：Flag 哈希比对、检查点、攻击路径、防守动作；反作弊；输出 `Scorecard` 并写 `range_scores`。
- `scenario.go`：加载/列出场景；类型白名单；v4 必交付 `training`/`competition`/`validation`，其余模板可加载但标记 `experimental`。
- 7 个 YAML 场景：3 个完整可跑，4 个模板（`experimental: true`）。

- [ ] **Step 4: 跑测试确认通过** → PASS。

Run: `go test ./internal/offensive/range/ -run 'TestRangeScore|TestRangeAnti|TestRangeEvidence|TestRangeScenario|TestScenario' -race`。

- [ ] **Step 5: 提交（待用户要求）**

`feat(range): add scoring, anti-cheat and scenario templates`

---

### Task 23：靶场 UI 与演示（V4-R18/R19）

**Files:**
- Create: `internal/hci/range_panel.go`、`range_panel_test.go`
- Create: `webui/src/RangePanel.tsx`、`rangeView.ts`、`rangeView.test.mjs`
- Modify: `webui/src/App.tsx`、`web_api.ts`、`Web/Route.go`
- Create: `docs/demo/range-demo.md`

**Interfaces:**
- Consumes: `pt-range`/OI `Range*`、`scorecard`。
- Produces: 靶场面板（场景列表、起停、拓扑、评分、证据）、演示脚本。

- [ ] **Step 1: 写失败测试**

`TestRangePanelReadOnlyInDemo`、`TestRangePanelScoreLinksEvidence`；`rangeView.test.mjs`：`test('score items link to evidence', ...)`。

- [ ] **Step 2: 跑测试确认失败** → FAIL。

- [ ] **Step 3: 实现**

- 面板：场景列表 → 起靶 → 拓扑图 → 攻击链/评分 → 证据。
- 演示模式只读；起停按钮在演示模式隐藏。
- `range-demo.md`：起靶 → 攻击 → 评分 → 导出，≤2 分钟。

- [ ] **Step 4: 跑测试与构建**

Run: `go test ./internal/hci/ -run TestRangePanel -v`；`node --test webui/src/rangeView.test.mjs`；`cd webui && npm run build`。

- [ ] **Step 5: 提交（待用户要求）**

`feat(webui): add cyber range panel and demo`

---

## 阶段 V4-9：发布收口（G7/G8/G9）

### Task 24：发布收口（V4-R13/R14/R15/R19）

**Files:**
- Create: `docs/runbooks/v4-release-2026-11-27.md`
- Modify: `docs/plans/v4_todo.md`、`README.md`
- Modify: `internal/eval/offensive_metrics.go`（补全指标读 `range.db`）

**Interfaces:**
- Consumes: T0–T23 全部产物。
- Produces: 发布检查单、完整指标 JSON、路演彩排记录。

- [ ] **Step 1: 全量闸门检查**

Run: `grep -n "G0\|G1\|G2\|G3\|G4\|G5\|G6\|G7\|G8\|G9" docs/plans/v4_todo.md`
Expected: 每个闸门都有证据链接；缺一即停。

- [ ] **Step 2: 全量测试**

Run: `CGO_ENABLED=1 go test ./... -race -count=1`；`cd webui && npm run build`。
Expected: 全部 `ok`；build 成功。

- [ ] **Step 3: 完整 v3 发布基线复核**

确认 v3 G0–G5 全部通过；未过则 v4 不发布、不切默认 `plane_mode=split`。

- [ ] **Step 4: 路演彩排与录屏**

按 `docs/demo/roadshow-3min.md` 彩排 3 次，记录耗时；录屏入 `docs/demo/`；确认无伪造 finding、演示模式只读。

- [ ] **Step 5: 提交（待用户要求）**

`release: v4 orthogonal planes, graph demo and cyber range`

---

## Self-Review

**1. Spec coverage:**
- V4-R1→T2；R2→T1；R3→T3/T4；R4→T5/T6；R5→T7；R6→T8；R7→T9；R8→T10；R9→T11；R10→T12；R11→T13；R12→T14；R13→T15/T24；R14→T16/T24；R15→T0/T16/T24；R16→T1/T3/T7/T11。
- **R17→T17/T18**；**R18→T20/T21/T22/T23**；**R19→T19/T23/T24**。
无遗漏。

**2. Step scan:** 每 Task 五步（红、验红、实现、验绿、提交）；测试名与关键断言已给出，无 TBD。前端 Task 以 `node --test` + `npm run build` 双验收。

**3. Type consistency:** `contract.Client` 在 T1 定义并贯穿 T3–T14；`Range*` 方法在 T20 扩展同一接口；`evidence.Record` 在 T6 定稿、T3/T8/T21 复用；`Harness`/`Board` 在 T8 定义，T12 复用；`Views`/`ViewKind` 在 T17 定义，T18/T19 复用；`RangeSpec`/`Scorecard` 在 T20/T22 定义，T23 复用；`V4Metrics` 在 T16 扩展，T24 补全。

**4. Review Focus:** 十条风险各有测试：契约漂移 T7、证据丢失 T1/T3、审批绕过 T7/T11、迁移双写 T15、切换漂移 T12、漏洞图混边 T17、演示伪造 T17/T19、靶场逃逸 T20/T21、评分不可复现 T22、视图丢路径 T17。

**5. Proportion:** 计划以接口签名、测试名、验收命令为主；只为证据/版本/边界/隔离/评分五处给出实现细节，因为这些决定正确性。

## Execution Handoff

- 启动前提：`v3_todo.md` 的 `G-demo` 有证据；否则本计划保持 `未开始`。
- 先做 T0，再做 T1–T2；T3–T7 可并行；T8 起依赖 OI 契约。
- **演示优先**：T17–T19 可在 T8/T11 后并行启动，不必等 T12–T16；路演前至少完成 T17–T19。
- **靶场并行**：T20–T23 可在 T3/T7 后并行启动；先交付 3 类场景。
- T24 发布前必须满足：完整 v3 G0–G5、v4 G1–G9、全量测试绿、演示彩排通过。
- 每个 Task 完成即回写 `v4_todo.md`，附命令与原始输出。
