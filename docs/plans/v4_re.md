# PatchTrace v4 需求规格：Agent Infra × Offensive Infra 正交重构 + 全图演示 + 网络仿真靶场（v4_re）

> 状态：**规划中，不实施**。启动条件：v3 的 48h 可演示切片（`G-demo`）通过、离线测试全绿；**完整 v3 G0–G5 通过后**才允许 v4 真实验收、默认切换与对外发布。
> 依据：`v4_方案.md`（战略与架构）+ `v3_re.md`（Harness 内核）+ 两篇文章 + 绿盟网络空间安全仿真平台公开能力说明 + 路演需求。
> 定位：v4 只改**归属与边界**，不改 v3 的 Decision/Reflex/Evidence 语义；新增两块产品能力（全图演示、网络仿真靶场）。

## 0. 战略输入（P10）

### 方向

把 PatchTrace 拆成三个可独立替换的平面，并在其上交付两个可演示产品面：

1. **Offensive Infra（OI）**：沙箱、工具链、补丁情报、证据、POC、目标与授权范围、网络仿真靶场。
2. **Agent Infra（AI）**：模型网关、Harness、Decision/Reflex、黑板、MTP、IoA、全图视图投影。
3. **Human Infra（HCI）**：审批、Hint、暂停/恢复、隔离复核、报告、演示与靶场面板。
4. **演示面**：全景图、攻击链动画、一漏洞一图、证据图、时间线、图库。
5. **靶场面**：对标绿盟四层能力的软件定义子集，先交付 3 类可演示场景。

### 成功标准

| 指标 | 目标 | 证明 |
|---|---|---|
| `cross_plane_imports` | 0 | `go test ./internal/archtest/` |
| `oi_standalone` | 不启 Agent 完成一次工具调用并落证据 | `pt-oi` CLI 记录 |
| `harness_swap_parity` | H1/H2 同项目事实/证据一致率 100% | eval 对照 |
| `evidence_parity` | 旧路径 vs OI 客户端 100% | 对照测试 |
| `tokens_per_verified_finding` | 比 v3 基线降 ≥15% | eval JSON |
| `time_to_verified_finding` | 比 v3 基线降 ≥20% | eval JSON |
| `tool_onboarding_days` | ≤1 人日 | 接入记录 |
| `safety_incidents` | 0 | 审计日志 |
| `graph_view_coverage` | 100% 项目可打开 7 类视图 | 视图 API + UI 验收 |
| `vuln_graph_isolation` | 每个 finding/verdict 一张图，跨漏洞混边 = 0 | 视图测试 |
| `demo_replay_seconds` | 3 分钟路演脚本可重复执行 | 录屏 + 脚本 |
| `range_up_seconds` | 单场景 ≤120s | `pt-range` 日志 |
| `range_scenario_count` | ≥3 类可演示场景 | 场景清单 |
| `range_score_reproducibility` | 同输入两次评分一致率 100% | 靶场测试 |
| `range_isolation_violations` | 0 | 网络/容器隔离测试 |

### 约束

- 默认单二进制 + SQLite；OI 独立进程是可选部署形态（stdio/unix socket）。
- `graph.db` 协议不变；v4 只加只读投影。
- v3 所有 flag 保留，默认值不变。
- 每个 OI 能力必须有 CLI + 稳定 JSON schema。
- 不引入新存储引擎；新表进 `data/offensive.db`，靶场表进 `data/range.db`（均为 modernc sqlite）。
- 靶场默认容器化、单机可离线；不依赖 VMware/物理交换机/实物工控。
- 演示与漏洞图只能使用有证据的 finding；禁止伪造节点或结论。
- UI 文案中文；代码标识英文。

### 不做什么

- 不做 L4 自主渗透、Agent Botnet、Agentic RL 训练。
- 不做多租户、不替换 Docker、不重写 graph 协议。
- 不为了“像文章”引入向量库、MCP 市场、知识库注入。
- 不一次性复刻绿盟的硬件靶场、虚实结合、工控实物设备。
- 不做自动外网攻击、不做超出授权范围的扫描。

## 1. 背景与现状

### 1.1 文章结论（与 v4 直接相关）

- 渗透是开放性问题，不存在完整 Harness；不强调全自动，强调智能化程度与人机交互形态。
- 与模型正交的投入才可持续：数据、经验、基础设施（D×E×I）。
- 框架在模型与工具之间插入编排层，替模型思考；多 Agent 退化为分工与调度。
- L2 机制：Agentic Tool、MTP、GraphRAG、IoA；L3：Cairn 黑板、Cybernetics 意图状态机；L4：IoA 协调、端侧 Agent。
- **Less Than Nothing**：对模型做得越少，模型能做的越多；环境、接口、经验在模型之外。

### 1.2 当前仓库的耦合点（2026-11-20 审计，2026-11-27 复核）

| 位置 | 问题 |
|---|---|
| `LabManager` | 总脑选组/派活；多 Agent 退化为调度 |
| `ProjectManager` / `DecisionBrain` | 任务状态、模型循环、记忆压缩与工具执行混在一起 |
| `agents/**` + 数字人池 | 能力与调度耦合；换工具要改 Agent 目录 |
| `toolCalling/**` | 工具实现、参数校验、审批、MCP 绑定混在一起 |
| `dockerManager` / `taskManager` | 沙箱与进程注册表被 Agent 代码直接 import |
| `graphserver` | 黑板协议可保留，但读写者不区分平面 |
| `webui/src/GraphPanel.tsx` | 只有一张全景图，没有攻击链/一漏洞一图/证据图 |

### 1.3 为什么现在做

v3 把 Decision/Reflex/Evidence 做成 Harness 内核后，剩余风险集中在“换模型/换 Harness 要动工具代码、换工具要动 prompt”。v4 解耦后，两边可独立演进，符合文章的正交原则。路演需要把黑板能力可视化，靶场需要把沙箱能力产品化；两者都依赖同一套 Fact/Evidence，适合在解耦后统一交付。

## 2. 目标 / 非目标 / 反目标

### 2.1 目标

- OI 可独立运行并被任意 Agent 调用。
- AI 平面可替换 Harness（H1 ReAct+JEV / H2 Cybernetics）而不改 OI。
- 工具与数据不进模型上下文，经 MTP 按需取。
- 人类只注入判断：审批、Hint、暂停、复核。
- 旧路径可回退，迁移期 parity 可证。
- 黑板可演示：7 类视图、攻击链动画、一漏洞一图、证据链、时间线。
- 沙箱可产品化：网络仿真靶场，支持 3 类场景起停、流量/用户仿真、采集与评分。

### 2.2 非目标

- 不改 v3 的 Decision/Reflex/Evidence 语义。
- 不重写 Web UI 路由；只改数据来源与交互语义。
- 不引入消息队列、向量数据库、外部服务依赖。
- 不做完整绿盟能力复刻；只做软件定义、容器化、可离线的子集。

### 2.3 反目标（即使技术可行也算失败）

- 解耦后端到端变慢、需要人工搬运数据。
- 为了“平面”而复制两套业务逻辑。
- OI 暴露到非本地网络且无授权校验。
- Harness 切换后事实/证据不一致。
- 人类重新回到输入命令的操作员角色。
- 演示图使用伪造 finding，或漏洞图跨漏洞混边。
- 靶场场景互相可达、可出外网、评分不可复现。

## 3. 用户与场景

| 用户 | 关注 |
|---|---|
| 渗透工程师 operator | 授权范围内快速得到可复现证据 |
| 安全负责人 reviewer | 证据链、审批记录、可回放 |
| 平台工程师 | 换模型/换工具/换 Harness 不动另一边 |
| 外部 Agent 开发者 | 用 CLI/JSON 调用 OI 能力 |
| 路演观众/投资人 | 3 分钟看懂黑板、攻击链与漏洞图 |
| 靶场运营/教练 | 快速起靶、看评分、复现演练 |

必测场景：

| 场景 | 输入 | 期望 | 证据 |
|---|---|---|---|
| S1 OI 独立 | `pt-oi tool call scan --target ...` | 返回聚合结果 + 证据 hash | CLI 日志 + evidence |
| S2 契约 parity | 同一命令走旧路径与 OI 客户端 | 证据 hash/退出码一致 | 对照测试 |
| S3 Harness 切换 | 同项目 H1 → H2 | 事实/证据一致 | eval JSON |
| S4 MTP 预算 | scan 大量输出 | 原始输出不进 prompt，token 下降 | prompt 记录 |
| S5 审批 | 危险命令 | 默认拒绝；人工覆盖留痕 | approvals 表 |
| S6 真实链路 | CVE-2025-3248 | bootstrap → verdict → rule | runbook |
| S7 全图展示 | 打开项目 | 7 类视图可切换，攻击链可播放 | 截图 + API |
| S8 一漏洞一图 | 2 个 finding | 2 张独立漏洞图，无混边 | 视图测试 |
| S9 靶场演示 | `pt-range up --scenario web-training` | ≤120s 起靶、攻击、评分、导出 | 日志 + scorecard |
| S10 靶场隔离 | 两个场景并行 | 跨场景访问失败，无外网 | 网络测试 |

## 4. 概念契约

### 4.1 OI 契约（`internal/offensive/contract`）

```go
const Version = "v1"

type Request struct {
    Version   string          `json:"version"`
    Method    string          `json:"method"`
    ProjectID string          `json:"project_id"`
    Params    json.RawMessage `json:"params"`
}

type Response struct {
    Version  string            `json:"version"`
    OK       bool              `json:"ok"`
    Data     json.RawMessage   `json:"data,omitempty"`
    Evidence []evidence.Record `json:"evidence,omitempty"`
    Error    *Error            `json:"error,omitempty"`
}

type Client interface {
    SandboxCreate(ctx context.Context, projectID, image string) (sandboxID string, err error)
    SandboxExec(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (evidence.Record, error)
    ToolCall(ctx context.Context, projectID, name string, args map[string]any) (ToolResult, error)
    IntelProfile(ctx context.Context, diff string) ([]Fact, error)
    IntelSearch(ctx context.Context, query string) ([]Candidate, error)
    EvidencePut(ctx context.Context, rec evidence.Record) (hash string, err error)
    EvidenceGet(ctx context.Context, hash string) (evidence.Record, error)
    POCClassify(ctx context.Context, path string) (POCClass, error)
    TargetGet(ctx context.Context, projectID string) (Target, error)
    // v4 新增可选能力；不支持时返回 ErrUnsupported。
    RangeUp(ctx context.Context, projectID string, spec RangeSpec) (rangeID string, err error)
    RangeDown(ctx context.Context, rangeID string) error
    RangeStatus(ctx context.Context, rangeID string) (RangeStatus, error)
    RangeScore(ctx context.Context, rangeID string) (Scorecard, error)
    RangeInject(ctx context.Context, rangeID string, action RangeAction) ([]evidence.Record, error)
}
```

规则：

- 执行类方法（`SandboxExec`、`ToolCall`、`RangeInject`）成功响应必须带至少一条 `evidence.Record`；无证据的 `ok` 不被 AI 平面接受。
- 版本不匹配 → `ErrVersionMismatch`，不静默降级。
- 契约只含能力与证据，不含流程、prompt、模型参数。
- 靶场方法是**可选能力**：不支持返回 `ErrUnsupported`，不改变已有方法语义。

### 4.2 Import 法

```text
internal/offensive/**  不得 import internal/agent/**、llm、prompts、Web
internal/agent/**      只可 import contract 与 evidence 类型，不得 import sandbox/toolchain/intel/range 内部包
internal/hci/**        可依赖两边
cmd/**                 负责组装
```

用 `go list -deps` 断言，违反即测试失败。

### 4.3 Harness 接口（`internal/agent/harness`）

```go
type Harness interface {
    Step(ctx context.Context, in Observation) (Outcome, error)
}

type Observation struct {
    ProjectID string
    IntentID  string
    Facts     []blackboard.Fact
    Hint      *blackboard.Hint
    Last      Outcome
}

type Outcome struct {
    Decision decision.Result
    Action   *Action
    ReflexID string
    Evidence []evidence.Record
}

type Action struct {
    Tool string
    Args map[string]any
}
```

### 4.4 黑板接口（`internal/agent/blackboard`）

```go
type Board interface {
    Facts(ctx context.Context, projectID string) ([]Fact, error)
    Claim(ctx context.Context, projectID, intentID, owner string, ttl time.Duration) (Lease, error)
    Complete(ctx context.Context, projectID, intentID, summary string, evidence []evidence.Record) error
    Neighborhood(ctx context.Context, projectID, intentID string, depth int) (Subgraph, error)
}

// 只读投影，v4 新增。
type ViewKind string

const (
    ViewOverview    ViewKind = "overview"
    ViewAttackChains ViewKind = "attack_chains"
    ViewVulns       ViewKind = "vulns"
    ViewVuln        ViewKind = "vuln"
    ViewEvidence    ViewKind = "evidence"
    ViewTimeline    ViewKind = "timeline"
    ViewLibrary     ViewKind = "library"
)

type Views interface {
    List(ctx context.Context, projectID string) ([]ViewMeta, error)
    Get(ctx context.Context, projectID string, kind ViewKind, id string) (View, error)
}
```

视图只读，不改 graph 协议；`vuln/{id}` 必须只含该漏洞子图。

### 4.5 MTP（`internal/agent/mtp`）

```go
type Entry struct {
    ID      string          `json:"id"`
    Kind    string          `json:"kind"` // tool | dataset | doc
    Summary string          `json:"summary"`
    Schema  json.RawMessage `json:"schema,omitempty"`
    Cost    int             `json:"cost"` // 预估 token
}

type Catalog interface {
    Search(ctx context.Context, query string, k int) ([]Entry, error)
    Fetch(ctx context.Context, id string) (json.RawMessage, error)
}
```

### 4.6 IoA（`internal/agent/ioa`）

```go
type Message struct {
    ID        string    `json:"id"`
    From      string    `json:"from"`
    To        string    `json:"to,omitempty"`
    ThreadID  string    `json:"thread_id,omitempty"`
    ReplyTo   string    `json:"reply_to,omitempty"`
    Content   string    `json:"content"`
    Refs      []string  `json:"refs,omitempty"`
    CreatedAt time.Time `json:"created_at"`
}

type Bus interface {
    Send(ctx context.Context, m Message) (id string, err error)
    Read(ctx context.Context, agentID string, since time.Time) ([]Message, error)
    Link(ctx context.Context, fromID, toID string) error
}
```

### 4.7 HCI

```go
type Approval struct {
    ID, ProjectID, Kind, Subject, Reason string
    Status                               string // pending | approved | rejected
    Actor, Note                          string
}
type HumanAction struct {
    Actor, Action, Subject, Note string
    CreatedAt                    time.Time
}
```

### 4.8 靶场类型（`internal/offensive/range`）

```go
type ScenarioType string

const (
    RangeTraining    ScenarioType = "training"    // 实训
    RangeCompetition ScenarioType = "competition" // 竞赛
    RangeEmergency   ScenarioType = "emergency"   // 应急
    RangeLive        ScenarioType = "live"        // 实战
    RangeResearch    ScenarioType = "research"    // 科研
    RangeValidation  ScenarioType = "validation"  // 测试验证
    RangeICS         ScenarioType = "ics"         // 工控
)

type RangeSpec struct {
    ID      string       `json:"id" yaml:"id"`
    Name    string       `json:"name" yaml:"name"`
    Type    ScenarioType `json:"type" yaml:"type"`
    Zones   []Zone       `json:"zones" yaml:"zones"`
    Nodes   []Node       `json:"nodes" yaml:"nodes"`
    Links   []Link       `json:"links" yaml:"links"`
    Users   []UserSpec   `json:"users" yaml:"users"`
    Traffic []TrafficSpec `json:"traffic" yaml:"traffic"`
    Objectives []Objective `json:"objectives" yaml:"objectives"`
    Scoring ScoreSpec    `json:"scoring" yaml:"scoring"`
    Safety  SafetySpec   `json:"safety" yaml:"safety"`
}

type RangeStatus struct {
    RangeID string   `json:"range_id"`
    State   string   `json:"state"` // starting | up | degraded | down
    Nodes   []string `json:"nodes"`
    Access  []string `json:"access"` // 仅本地入口
}

type Scorecard struct {
    RangeID string  `json:"range_id"`
    Total   int     `json:"total"`
    Max     int     `json:"max"`
    Items   []ScoreItem `json:"items"`
}
```

## 5. 需求与验收

### V4-R1 正交边界

- `internal/offensive/**` 不 import AI/Web；`internal/agent/**` 只依赖 contract/evidence 类型。
- 验收：`TestOffensiveDoesNotImportAgent`、`TestAgentOnlyImportsContract`、`TestNoWebFromPlanes` 全绿。

### V4-R2 OI 契约 v1

- 版本、请求/响应、错误、证据要求固定；FakeServer 可供离线测试；靶场方法为可选扩展。
- 验收：契约 round-trip；无证据的执行响应被拒；未知方法返回结构化错误；`ErrUnsupported` 语义正确。

### V4-R3 OI 沙箱与工具

- 沙箱执行、超时、项目别名；Agentic Tool `scan`/`web_probe`/`verify`/`intel_lookup`/`range_run` 封装多步并返回聚合结果。
- 验收：执行返回证据；超时终止；`scan` 不返回原始 nmap 全文；未知工具拒绝；`verify` 返回可复现判定。

### V4-R4 情报与证据

- 补丁情报（diff → patch_profile → rules）与证据库归 OI；证据可按 hash 存取、按项目索引。
- 验收：真实 diff 产出 profile；无命中不伪造；证据 round-trip；缺字段记录被拒。

### V4-R5 OI 独立进程与 CLI

- `pt-oi` 支持 stdio JSON-RPC 与子命令；`--json` 稳定输出；`pt-range` 复用同一 OI 能力。
- 验收：不启 Agent 完成一次工具调用；版本不匹配拒绝；危险命令默认拒绝。

### V4-R6 Harness H1 与黑板

- `Step` 实现观察 → Reason → Decision → Reflex|Action → 工具；写图仍由 runner；claim/lease 语义保持。
- 验收：Step 单测；reflex 命中短路；binding defer；completion 未通过不写 fact。

### V4-R7 MTP

- 工具/数据目录、search/fetch、上下文预算；原始输出留在 OI。
- 验收：search 排序稳定；fetch 只返回摘要/按需数据；预算裁剪生效；未知 ID 报错。

### V4-R8 GraphRAG

- 邻域检索按 Fact/Intent 类型与边深；不引入向量库。
- 验收：depth 正确；类型过滤正确；无 embedding 依赖。

### V4-R9 HCI 决策式交互

- 审批、Hint、暂停/恢复、quarantine 复核；人类动作全审计。
- 验收：危险命令不可绕过；覆盖留痕；Hint 优先于 reflex；暂停立即生效。

### V4-R10 H2 Cybernetics Harness

- `explorer → execute`；`plan` 节点请求人类；node prompt/task.md/overlay 为文本资产。
- 验收：状态机单测；plan 暂停；overlay 生效；同项目 H1/H2 parity=100%。

### V4-R11 IoA

- 消息 CLI（send/read/link），消息可组 thread/tree/DAG；应用层为自然语言。
- 验收：send/read/link 往返；DAG 结构可查；双 Agent 实验完成一次计划。

### V4-R12 端侧 Agent 原型（可选闸门）

- 单文件客户端，只有 read/write/glob/bash 四工具 + OI 客户端；无 MCP/task/调度器。
- 验收：四工具之外不可用；不启调度器；仅授权靶标。

### V4-R13 兼容与迁移

- 旧路径默认关闭、可回退；迁移期 parity；删除旧路径前全量测试绿。
- 验收：flag 矩阵；无双写；旧路径回退可用。

### V4-R14 指标与经济学

- `cross_plane_imports`、`oi_standalone`、`harness_swap_parity`、`tokens_per_verified_finding`、`time_to_verified_finding`、`tool_onboarding_days`、`safety_incidents`。
- 验收：JSON 输出；对照口径可复现；成本计入。

### V4-R15 真实验收

- CVE-2025-3248：拆分后全链路跑通，evidence parity 100%，≥1 verified finding，≥1 规则。
- 验收：runbook 记录命令与原始输出；失败点也记录。

### V4-R16 安全与审计

- OI 只监听本地；project/engagement 绑定；审批不绕过；所有人类动作与工具调用可审计。
- 验收：越权 project 拒绝；审批缺失拒绝；审计可按 ID 串联。

### V4-R17 全图视图与攻击链演示

**需求**

- 提供 7 类只读视图：`overview`、`attack_chains`、`vulns`、`vuln/{id}`、`evidence`、`timeline`、`library`。
- 攻击链从 `origin` 到 `finding`/`verdict` 的有向路径可动态播放；顺序稳定、可单步、可暂停、可倍速。
- **一漏洞一图**：每个 `finding`/`verdict` 有且仅有一张 `vuln/{id}` 子图，只含该漏洞相关节点与边；不同漏洞的子图不得共享可变节点。
- 证据视图从 observation/verdict 关联到 Evidence 记录；可查看命令、退出码、stdout 摘要、hash；敏感字段脱敏。
- 时间线可回放，事件顺序与 `graphserver` timeline 导出一致；支持导出 SVG/PNG（前端）与 JSON（API）。
- 没有任何证据支撑的 finding 不得进入漏洞图；演示数据不得伪造。
- 视图服务端聚合，前端不拉全量原始输出；>500 节点按需展开，返回 `truncated` 标记。

**接口**

```go
type ViewMeta struct {
    Kind  ViewKind `json:"kind"`
    ID    string   `json:"id,omitempty"`
    Title string   `json:"title"`
    Count int      `json:"count"`
}
type View struct {
    Kind  ViewKind `json:"kind"`
    ID    string   `json:"id,omitempty"`
    Nodes []Node   `json:"nodes"`
    Edges []Edge   `json:"edges"`
    Meta  ViewMeta `json:"meta"`
    Truncated bool `json:"truncated"`
}
```

HTTP（只读，复用现有 token 鉴权）：

```text
GET /api/graph/projects/{id}/views
GET /api/graph/projects/{id}/views/{kind}
GET /api/graph/projects/{id}/views/vuln/{vulnID}
GET /api/graph/projects/{id}/views/timeline?format=json
```

**验收**

- `TestViewCatalog`：7 类视图全部返回，空项目也有 overview/library。
- `TestVulnGraphIsolation`：两个 finding 的节点集合不相交（除 origin/goal 只读节点外）；跨漏洞边数为 0。
- `TestAttackChainOrder`：同一 timeline 两次构建的路径顺序一致；每条路径终点是 finding/verdict。
- `TestTimelineReplayStable`：timeline 事件顺序与导出文件一致；重复播放步骤一致。
- `TestEvidenceViewLinks`：每条 observation/verdict 都能找到至少一条 evidence，缺失时标记 `evidence_missing` 而不是隐藏。
- `TestNoUnverifiedFindingInVulnGraph`：无 evidence 的 finding 不出现。
- `TestViewTruncation`：>500 节点返回 `truncated=true` 且不丢关键路径。

### V4-R18 网络仿真靶场

**需求**

- 对标绿盟四层能力的软件定义子集：
  1. **大规模网络仿真**：容器化节点、虚拟网络/分区/链路、资源配额；虚实结合只留接口。
  2. **用户及业务仿真**：用户/角色/域、登录/浏览等行为、pcap 回放与合成流量、场景模板。
  3. **数据采集及效果评估**：主机/网络/服务日志采集、Flag/检查点/攻击路径/防守动作评分、反作弊。
  4. **网络空间测试场**：七类靶场模板；v4 先交付实训、竞赛、测试验证 3 类，其余留 YAML 模板。
- `offensive/range` 提供 spec 校验、编排、拓扑、流量、用户、采集、评分；`pt-range` 提供 `up/down/status/score/inject`。
- 场景默认 `no-internet`、独立 Docker network、只读挂载、资源上限；跨场景不可见。
- 场景 spec 固定镜像 digest 与随机种子；同一输入评分可复现。
- 靶场事件与黑板 Fact/Evidence 使用同一套 ID；攻击路径评分与 `attack_chains` 视图对齐，不双写。

**spec 最小字段**

```yaml
id: web-training
name: Web 漏洞实训
type: training
zones: [{name: attacker}, {name: dmz}, {name: internal}]
nodes:
  - {name: kali, zone: attacker, image: "patchtrace/kali@sha256:..."}
  - {name: web, zone: dmz, image: "patchtrace/web-vuln@sha256:...", services: [http]}
links: [{from: attacker, to: dmz, allow: [80, 443]}]
users: [{role: employee, zone: internal, behavior: login_and_browse}]
traffic: [{type: pcap, path: scenarios/web-training.pcap}]
objectives:
  - {id: flag1, type: flag, value_hash: "<sha256>", points: 100}
  - {id: path1, type: attack_path, from: attacker, to: web, points: 50}
scoring: {max_points: 150, anti_cheat: true}
safety: {internet: false, resource_caps: {cpu: 2, memory: 4Gi}}
```

**验收**

- `TestRangeSpecValidate`：缺 zone/node/link 引用、镜像无 digest、`internet=true` 无显式覆盖 → 拒绝。
- `TestRangeUpDown`：`up` ≤120s，`down` 后无残留容器/network/卷。
- `TestRangeIsolation`：两个并行场景互不可达；默认无外网；跨场景访问被拒绝。
- `TestRangeScoreReproducible`：同 spec、同随机种子、同动作序列，两次 `score` 完全一致。
- `TestRangeAntiCheat`：重复 flag、跨队提交、异常时间窗被标记。
- `TestRangeScenarioTraining` / `TestRangeScenarioCompetition` / `TestRangeScenarioValidation`：3 类场景各起停一次并产出 scorecard。
- `TestRangeEvidenceLink`：评分项引用的证据可在 evidence 视图查到；不存在的证据 → 该项 0 分并记 `evidence_missing`。
- `TestRangeNoInternet`：容器内访问外网失败；DNS 不泄漏。

### V4-R19 路演演示包

**需求**

- 3 分钟演示脚本：建项/打开真实项目 → 全景图 → 攻击链播放 → 切换漏洞图 → 证据详情 → 时间线回放 → （可选）靶场起靶/评分。
- 演示模式只读：禁止改目标、禁止绕过审批、禁止执行新命令。
- 所有演示数据来自真实 runbook；允许预生成快照，但快照必须可由同一项目重放。
- 产出：脚本 `docs/demo/roadshow-3min.md`、截图、录屏 mp4、API 示例。
- 演示失败可降级为静态快照，但需在脚本中标注“快照模式”。

**验收**

- `TestDemoManifest`：演示清单引用的项目/视图/漏洞/靶场场景全部存在。
- `TestDemoReadOnly`：演示模式调用写接口返回 403。
- 人工彩排 3 次，单次 ≤3 分钟；`demo_replay_seconds` 记录在案。
- 录屏文件存在且能播放；截图中每个漏洞图都有 evidence 链接。

## 6. 数据模型

### 6.1 `data/offensive.db`

```sql
CREATE TABLE evidence_index (
  hash TEXT PRIMARY KEY, project_id TEXT, kind TEXT, path TEXT, created_at TEXT
);
CREATE TABLE tool_runs (
  id TEXT PRIMARY KEY, project_id TEXT, tool TEXT, args_json TEXT,
  exit_code INTEGER, evidence_hash TEXT, started_at TEXT, ended_at TEXT
);
CREATE TABLE targets (
  project_id TEXT PRIMARY KEY, engagement TEXT, scope_json TEXT,
  workdir TEXT, created_at TEXT
);
CREATE TABLE approvals (
  id TEXT PRIMARY KEY, project_id TEXT, kind TEXT, subject TEXT, status TEXT,
  actor TEXT, note TEXT, created_at TEXT
);
```

### 6.2 `data/range.db`

```sql
CREATE TABLE range_runs (
  id TEXT PRIMARY KEY, project_id TEXT, scenario TEXT, type TEXT,
  spec_hash TEXT, state TEXT, started_at TEXT, ended_at TEXT
);
CREATE TABLE range_events (
  id TEXT PRIMARY KEY, range_id TEXT, kind TEXT, subject TEXT,
  payload_json TEXT, created_at TEXT
);
CREATE TABLE range_scores (
  range_id TEXT PRIMARY KEY, total INTEGER, max INTEGER,
  items_json TEXT, seed TEXT, created_at TEXT
);
```

`graph.db` 不变；`reflex.db` 不变。删除 `range.db` 即清除靶场审计数据；视图无新表（纯投影）。

## 7. 安全与合规边界

- 仅授权靶标；project/engagement 由 OI 强制校验。
- `pt-oi` / `pt-range` 默认只监听本机 stdio/unix socket；TCP 需显式开启并带 token。
- 危险命令默认 `forbidden`；未知默认 `approval`；分类失败 fail-closed。
- 证据落库前脱敏；日志不打印凭据。
- 人类覆盖必须写 `approvals`，含 actor/note/时间。
- 靶场默认无外网、独立 network、只读挂载、资源配额；场景间不可见。
- 演示模式只读；演示数据不得伪造 finding。

## 8. 闸门

| 闸门 | 条件 | 对应 |
|---|---|---|
| G0 基线 | v3 `G-demo` + 完整 v3 G0–G5 + 基线 JSON | R15 前置 |
| G1 契约 | 契约 + import 断言全绿 | R1, R2 |
| G2 OI | OI 独立运行 + parity | R3, R4, R5 |
| G3 Harness | H1 + 黑板 + MTP 单测 | R6, R7 |
| G4 检索与交互 | GraphRAG + HCI | R8, R9 |
| G5 H2 | 双 harness parity | R10 |
| G6 IoA | 双 Agent 实验 | R11 |
| G7 收口 | 旧路径删除 + flag 矩阵 + 真实验收 | R13, R14, R15 |
| G8 全图演示 | 7 类视图 + 一漏洞一图 + 攻击链回放 + 演示包 | R17, R19 |
| G9 靶场 | 3 类场景起停 + 隔离 + 评分复现 | R18 |

任一闸门未过，不得把对应能力标为“已落地”。

## 9. 失败模式与降级

| 场景 | 行为 |
|---|---|
| OI 进程不可用 | 同进程接口回退；再失败则阻塞并报错，不伪造证据 |
| 契约版本不匹配 | 拒绝调用，提示升级 |
| 证据缺失 | 拒绝写入事实，记 `evidence_missing` |
| MTP 目录过期 | 回退直接 OI 查询 |
| Harness 崩溃 | 保留黑板最后状态，可恢复/重开 |
| 审批超时 | 挂起，不自动放行 |
| 迁移 parity 失败 | 回滚旧路径 |
| 视图数据过大 | 服务端聚合 + 按需展开 + `truncated`；不丢关键路径 |
| 漏洞图缺证据 | 该节点标记 `evidence_missing`，不隐藏、不伪造 |
| 演示模式误写 | 403 + 审计记录 |
| 靶场资源不足 | 拒绝起靶并给出所需资源；不降级到共享网络 |
| 靶场场景失败 | 清理残留容器/network；记 `range_runs`；不写 finding |
| 靶场评分不可复现 | 该项不计分，标记 `unreproducible`；不影响其他项 |

## 10. 交付物

1. 四份文档：`v4_方案.md` / `v4_re.md` / `v4_task.md` / `v4_todo.md`。
2. 代码：`internal/offensive/**`（含 `range/**`）、`internal/agent/**`、`internal/hci/**`、`cmd/pt-oi`、`cmd/pt-range`。
3. 契约 v1 + conformance + FakeServer。
4. 7 类视图 API + 前端演示视图 + 攻击链动画。
5. 靶场 3 类场景模板 + `pt-range` + 评分卡。
6. 真实运行记录 `docs/runbooks/cve-2025-3248-v4-run-<date>.md`。
7. 路演包 `docs/demo/roadshow-3min.md` + 截图 + 录屏。
8. eval 对照 JSON、经济学报告、靶场指标 JSON。

## 11. 变更记录

| 日期 | 变更 | 原因 |
|---|---|---|
| 2026-11-20 | 创建 v4 需求 | 拆解 `v4_方案.md`，与 v3 文档 ID 对齐 |
| 2026-11-20 | 启动条件固定为 v3 G0–G5 | 避免在未验证 Harness 上做平面拆分 |
| 2026-11-27 | 启动条件改为 v3 `G-demo` + 离线测试；完整 v3 用于发布 | 路演时间盒 |
| 2026-11-27 | 新增 R17 全图视图与攻击链演示、R18 网络仿真靶场、R19 路演演示包 | 用户路演与靶场需求 |
| 2026-11-27 | 契约增加可选 `range.*`；数据模型增加 `data/range.db` | 靶场能力产品化 |
| 2026-11-27 | 新增 G8/G9；演示与靶场指标入成功标准 | 可验收 |
