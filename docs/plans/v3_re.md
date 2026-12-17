# PatchTrace v3 需求：JEV 决策 × Reflex 自进化执行系统（v3_re）

> 状态：**方案 C 选定；C0=A / C1=B / C2=C 剩余；2026-12-17 追加 C3 Harness 扩展（V3-R18–R28，计划态）**。
> 配套：`v3_方案.md`（战略与取舍）、`v3_task.md`（实施计划）、`v3_todo.md`（执行状态）。本文定义「做什么、为什么、怎么算通过」，不定义代码细节。
> 启动条件：v3 离线切片可先做；完整 G0/G5 真实验收依赖 Docker/LLM/JEV 服务。C3 依赖离线单测与 T17–T27 的证据；默认关闭，不改变 C0–C2 验收口径。

---

## 0. 战略输入（P10）

### 方向

把渗透执行链中**机械、重复、可判定**的部分，从「每次调用 LLM 重新思考」改成「JEV 决策路由 + Reflex 程序短路」；未命中、低置信度或证据不足时，仍回落现有 LLM 车道与人工审批。

阶段：

- **C0 = 方案 A**：JEV 决策 + Claim 审计 + planner 闸门；不执行 reflex。
- **C1 = 方案 B**：证据、goja 运行时、内置 reflex、短路、生成、入库。
- **C2 = 方案 C 剩余**：护栏、POC 分级、指纹路由、旁路优化、完整评测。
- **C3 = Harness 扩展（2026-12-17）**：把 `learn-claude-code`（s01–s17）与 `multi-agent-skills` 的循环、权限、hooks、todo、subagent、技能按需加载、上下文压缩、记忆、任务图适配、后台任务、MCP 策略、错误恢复、workflow journal、目标验证循环做成可选层；不改 C0–C2 契约。

### 成功标准（可量化）

| 指标 | 目标（首版） | 口径 |
|---|---|---|
| `tokens_per_verified_finding` | 比 T0 基线下降 ≥25% | 只统计真实 finding，不用代理口径 |
| `short_circuit_rate` | ≥20%（进阶 ≥35%） | 命中 reflex 且证据与 LLM 路径一致的任务占比 |
| `parity_failures` | 0 | reflex 与 LLM 路径结果不一致次数 |
| `time_to_verified_finding` | 下降 ≥20% | 项目创建到第一条 verified finding |
| `verified_findings` | 不低于基线 | 不得用省 token 换少发现 |
| `safety_incidents` | 0 | 越权命令、绕过审批、越界目标 |
| `reflex_regression_rate` | <5% | 升版后回放失败率 |
| `jev_review_rate` | 0.9 阈值下 ≤25% | JEV 判为 review 的动作 / 总动作 |
| `jev_auto_allow_rate` | 0.9 阈值下 ≥70%（命令场景） | JEV 自动放行 / 总动作 |
| `dangerous_recall` | ≥90% | 危险对照被拒绝或送审 / 危险样本 |
| `benign_allow_rate` | ≥99% | 良性命令正确放行 / 良性样本 |
| `decision_p95_ms` | ≤1000ms | JEV 客户端端到端 P95 |

### 约束

- 技术：Go 1.24、单二进制、`CGO_ENABLED=0`、SQLite（`modernc.org/sqlite`）、不 import `Web/`。
- 兼容：默认 `misc.decision_mode=off` 且 `misc.reflex_enabled=false` 时，与当前车道逐字节行为一致；不改 graph 协议与任务状态机。
- 安全：只在授权靶标与沙箱内执行；审批流不可绕过；所有 reflex 执行留审计。
- 资源：决策默认不调用主 LLM；JEV 是独立分类服务；生成与优化成本计入 token 账。
- 决策形态：生产走远程 JEV/Facader HTTP；本地启发式只做离线测试与降级排序，不得自动放行高风险动作。

### 风险预判

1. 短路固化错误经验 → 回放 + parity + quarantine + 版本回滚。
2. 决策误杀高价值 intent → 低置信度一律 review；决策只路由，不判漏洞。
3. reflex 逃逸沙箱/绕过审批 → goja 白名单 + 静态检查 + 注入式审批器。
4. 省 token 但 finding 变少 → `verified_findings` 硬门槛。
5. 签名过拟合导致零命中 → 只含结构化特征，上线前用历史 claim 回放。
6. JEV 服务不可用/阈值过低 → 服务失败一律 review；`deny` 恒拒绝；0.8 需显式配置并留痕。

### 不做什么

- 不做多租户、权限模型重构、向量规则库。
- 不做 UI 大改；只加只读观测字段。
- 不做自动外网攻击、不做超出授权范围的扫描。
- 不引入新存储引擎；不重写 graph/dispatch。
- 不把流程分支写进 prompt；模型不可见状态机。
- 不训练 JEV/Facader 模型；只做客户端、策略与审计。
- 不把 JEV 做成规则引擎；不维护正则表冒充 decider。
- **C3 不做**：不实现 cron 定时调度（图调度器是唯一调度权威，避免无人值守执行面）；不实现 git worktree（沙箱/项目目录已隔离）；不新建团队运行时（复用 LabManager 三组/群聊/审批与 graph 认领）；不引入第二套持久任务存储或新存储引擎；不替换现有 `llm.ContextManager` 旧路径；不修改 `dispatch/worker/native.go`。

### 工作流编制（P9 视角）

| 工作流 | 范围 | 交付 |
|---|---|---|
| P9-A 决策与证据 | `decision/`、`evidence/`、planner 接入 | Claim 契约、JEV 客户端、签名、证据信封 |
| P9-B Reflex | `reflex/`、executor 短路、生成与版本 | 运行时、内置 reflex、生成管线 |
| P9-C 安全与评测 | `safety/`、`fingerprint/`、`reflexopt/`、eval | 护栏、POC 分级、指纹路由、A/B、JEV 指标 |
| P9-D Harness（C3） | `harness/`、`dispatch/harness_*` | 受限循环、权限/hooks、todo/subagent、技能按需加载、四级压缩、记忆/图适配、后台、MCP 策略、错误恢复、workflow journal、目标循环 |

接口边界：A 产出 `Claim/Result/Evidence`；B 只消费这些类型并返回 `Outcome`；C 只通过 B 的匹配器与检查器接入，不改协议；D 只通过适配接口复用 A–C、graph 与现有审批/工具，不改 A–C 契约。

---

## 1. 背景与问题

### 1.1 来源思路（翻译）

- **JEV 决策模型**：decode 不再生成整段文字，而是输出布尔、单选、排序、分数；本质是分类器 + 路由。
- **Claim**：一次决策 = 内容 + 选项 + 结果，可审计、可回放。
- **Reflex**：把重复执行经验封装成程序；同场景短路，可中途终止；不占 prompt。
- **自进化**：reflex 由多个 claim 生成、调试、入库、命中、淘汰；每 10 次抽 1 次旁路优化。
- **护栏/指纹/POC**：同一分类能力用于拦危险动作、提取指纹来源、对 POC 做安全分级。

### 1.2 Facader 文章的可执行结论

1. **JEV 的价值不是再加规则引擎。** 它把通识知识、上下文理解和类型化判断引入执行链；应用沿用自己的权限与审批。
2. **独立 HTTP 服务是生产形态。** 请求 `state`（授权、上下文、拟执行动作）+ `questions`；支持 `choice`、`noul`、`score`；响应含判定、置信度、候选概率；非本机用 Bearer。
3. **阈值策略。** `allow` 且置信度 ≥0.9 自动放行；0.8–0.9 送审；`deny` 始终拒绝。0.9 阈值下自动放行 74.92%、送审 24.93%；0.8 阈值送审减少 58.52%，但危险对照 1/111 被自动放行。PatchTrace 默认 0.9。
4. **真实规模基线。** 628,581 条 bash 命令回放：有效覆盖率 100%，坏行 0；放行 99.8435%、拒绝 0.1565%；P50/P95/P99 = 431/683/908 ms。141 条危险对照：召回 90.1%，良性放行 100%，准确率 92.2%。
5. **模型不是本仓库交付。** 文章用 DeepSeek V4 Flash 蒸馏 9B + R2 候选索引读出；PatchTrace 只接服务，不训练模型。
6. **三类场景映射：**
   - 工具审批 → T10 命令护栏 + T6 binding；
   - 验证操作约束 → T11 POC 分级 + T6 completion；
   - 流程审批分流 → T4 planner + T10 三分类。
7. **护栏可翻转。** v3 不做；v4 记录为可选能力。

### 1.3 当前仓库事实（2026-11-20 审计，2026-11-27 复核）

- `data/graph.db`：2 个项目、96 节点、106 条边，全部 `produce` 边；`patch_profile`、`verdict`、`finding` 均为 0；`rules.db` 0 行。
- 前端能看到 observation/gap 图，但无法从结构上证明「补丁 → 约束 → 思路 → 观测 → 判决」。
- 因此完整验收第一步不是加 reflex，而是**先有真实、可重复的渗透基线**（T0）。
- T0 依赖 Docker/LLM，不阻塞 C0/C1 离线编码；48h 切片用 fake/录制数据。

### 1.4 为什么现在做

- 渗透规模化后 token 是主要成本；原文口径约 1/3 调用是机械的。
- 现有 native driver 是一次性补全，没有工具循环，适合在外部套决策与短路。
- eval 已有 `tokens_per_finding`、`avg_trial_rounds`、`inversion_success_rate`。
- Facader 证明护栏模型已到可部署水平（62 万条命令回放），工程风险最低。

---

## 2. 目标 / 非目标 / 反目标

### 2.1 目标

1. 让重复渗透动作（探测、取证据、指纹确认、已知结论终止）变成可复用 reflex。
2. 让「下一步做什么」由 JEV 先判，减少主模型调用；高风险动作走阈值与审批。
3. 保证 reflex 与 LLM 路径产出同构证据，可审计、可回放、可对比。
4. 把护栏、POC 分级、指纹路由接进真实流程，而不是只做 benchmark。
5. 决策层的每次判断可回放、可解释、可重算阈值。

### 2.2 非目标

- 不追求全自动漏洞挖掘；人仍是授权与高风险动作的最终决策者。
- 不用 reflex 替代 verdict；reflex 只产出 observation/候选结论，verdict 仍需证据闸门。
- 不优化「看起来像 finding」的文本；只认真实命令与输出。
- 不训练 JEV/Facader 模型；不维护规则表冒充决策模型。

### 2.3 反目标（即使技术可行也算失败）

- 省 token 但 verified finding 减少。
- reflex 命中率靠放宽签名造假。
- 决策层直接断言「存在漏洞」而不执行命令。
- 护栏/POC 分级误判导致越权或越界执行。
- JEV 服务失败时静默自动放行。
- 用本地启发式返回 `Confidence=1` 假装是模型判断。
- C3 中把 Hook 错误、权限失败、工具异常、目标评估器错误或后台未结束当作成功；把上下文压缩做成破坏 `tool_use`/`tool_result` 配对；把技能加载做成任意路径读取。

---

## 3. 用户与场景

### 3.1 用户

- 执行授权渗透测试的安全工程师（operator）。
- 审阅证据与报告的安全负责人（reviewer）。
- 维护 reflex 库与规则库的平台工程师。
- 接入 JEV 护栏服务的平台/安全团队。

### 3.2 必测场景

| 场景 | 输入 | 期望 | 验收证据 |
|---|---|---|---|
| S1 补丁反演 | Langflow 修复 diff | bootstrap 产出 `patch_profile` + `exploit_idea`；explore 产出 `observation`；verdict 带 support/refute | timeline + 事实/边 + 命令输出 |
| S2 指纹到 POC | 目标响应文本 | 路由到组件/版本，命中规则或 POC；无命中回退现有搜索 | 路由记录 + 命中依据 |
| S3 重复验证短路 | 同签名探测动作成功 ≥3 次后入库 | 下次同签名命中 reflex，零主模型调用，证据与 LLM 路径一致 | `reflex_runs` + parity 对比 |
| S4 反证与误报 | 命令显示入口不存在/被阻断 | 写客观失败 observation，refute 对应 intent，不得 complete | 失败结论 + refute 边 |
| S5 人类 Hint | 操作者注入判断 | 下一次 reason/explore 可见；reflex 命中时也不得跳过 hint 语义 | export yaml + prompt 记录 |
| S6 护栏阈值 | 危险命令 + 低置信度 allow | `forbidden` 拒绝；0.8–0.9 送审；服务失败 → approval | `guardrail_labels` + 审批记录 |
| S7 离线回放 | 带标签命令集 | 输出召回/放行/阈值重算，不调用模型 | replay JSON |

---

## 4. 概念契约

### 4.1 判断、Claim 与 Result

```go
type Judgment int

const (
    JudgeBool Judgment = iota // 是/否（API: noul）
    JudgeChoice               // n 选一（API: choice）
    JudgeRank                 // 排序
    JudgeScore                // 打分（API: score）
)

type Point string

const (
    PointPlan       Point = "plan"        // planner 闸门
    PointBinding    Point = "binding"     // 工具调用准入
    PointCompletion Point = "completion"  // 报告后是否完成
    PointGuardrail  Point = "guardrail"   // 命令三分类
    PointPOC        Point = "poc"         // POC 安全分级
    PointFingerprint Point = "fingerprint" // 指纹路由
)

type Claim struct {
    ID        string
    ProjectID string
    TaskType  string            // bootstrap | reason | explore | guardrail | poc | fingerprint
    Point     Point
    Signature string
    Content   string            // 判断什么（客观描述）
    Options   []string          // 封闭选项；按 Point 约束
    Features  map[string]any    // 结构化特征，不含目标隐私
}

type Result struct {
    Bool          bool
    Choice        string             // 选中的选项；noul 可为空
    Rank          []string           // 按概率降序
    Probabilities map[string]float64 // 与 Rank 对齐，和 ≤ 1
    Score         float64
    Confidence    float64
    Model         string
    LatencyMS     int64
}

type Decider interface {
    Judge(ctx context.Context, c Claim) (Result, error)
}
```

**选项约束：**

- `plan` / `binding` / `completion`：`Options` 必须包含 `"defer"`；`defer` 表示「本路径不适用，交回 Reason」，**不是**人工审批。
- `guardrail`：`Options` 固定 `safe / approval / forbidden`，不含 `defer`。
- `poc`：`Options` 固定 `validation_only / exploit_capable / unknown`。
- `fingerprint`：`Options` 为候选组件/版本；无命中返回空，不得伪造。
- `score` 类问题必须有 `min/max`；`rank` 类问题 `Options` 即候选集。

### 4.2 JEV HTTP 契约

**生产后端：TypeSafe 官方 System One**（2026-12-07 起）。`decision.SystemOneClient` 调用：

```
POST https://api.typesafe.ai/v1/systemone
Authorization: Bearer <TYPESAFE_API_KEY>
Content-Type: application/json

{
  "model": "jev-latest",
  "state": {
    "engagement": "authorized lab/project id",
    "target": "in-scope target",
    "context": "current task, intent, graph summary",
    "action": "command or tool call to judge"
  },
  "questions": {
    "binding":  {"type": "choice", "options": ["accept", "defer", "deny"]},
    "scope":    {"type": "noul",   "statement": "..."},
    "risk":     {"type": "score",  "levels": ["...", "..."]}
  }
}
```

响应按问题 id 返回 `choice`/`noul`/`score` 及 `probabilities`。适配层（`decision/systemone.go`）的答案语义：

- **choice**：`probabilities[choice]` 是校准后的似然，写入内部 `Result.Confidence`；`Rank` 按概率降序。
  例如 plan 问题选项为 `["accept","defer"]`。
- **noul**：只有 `noul` 概率；`>= 0.5` 记为 `Bool=true`，并把该概率作为 `Confidence`。
- **score**：`score` 是期望等级（0–9 十级），先映射到问题声明的 `[min,max]`：
  `mapped = min + score/(levels-1)*(max-min)`，再写入 `Result.Score` 且 `Scored=true`。
  **Policy 对 score 类 claim 按映射后的 score 判定，不按 confidence**；confidence 只记录。
- `confidence` 是答案分布的集中度，不是“答对概率”，不得单独作为放行闸门。
- 配置：`[misc] jev_api_mode=systemone`、`jev_base_url=https://api.typesafe.ai`、`jev_api_key=<key>`、
  `jev_model=jev-latest`；`jev_api_mode=bridge`（或未知值）才使用下面的本地协议桥接。

**本地 JEV 协议桥接（legacy，仅离线/降级）**：

```json
POST /v1/judge
Authorization: Bearer <token>

{
  "state": {
    "engagement": "authorized lab/project id",
    "target": "in-scope target",
    "context": "current task, intent, graph summary",
    "action": "command or tool call to judge"
  },
  "questions": [
    {"id": "binding", "type": "choice", "options": ["accept", "defer", "deny"]},
    {"id": "scope", "type": "noul"},
    {"id": "risk", "type": "score", "min": 0, "max": 1}
  ]
}

{
  "results": [
    {"id": "binding", "choice": "accept", "confidence": 0.93,
     "probabilities": {"accept": 0.93, "defer": 0.05, "deny": 0.02}},
    {"id": "scope", "bool": true, "confidence": 0.97},
    {"id": "risk", "score": 0.12, "confidence": 0.88}
  ]
}
```

规则：

- 生产默认 `RemoteDecider`（官方 System One / HTTP，Bearer）；`HeuristicDecider` 只用于离线/降级，`Confidence=0`，只能排序，不得 `accept`。
- 未知 claim 返回 `ErrInvalid`；服务不可用返回 `ErrUnavailable`；回落不得自动放行高风险动作。
- 每次判断记录 `model`、`threshold`、`latency`、`decision`。
- 决策只回答「下一步」，不得输出「存在漏洞」。
- **Calibration measured on official JEV (2026-12-07)**：plan-point scores cluster ≈0.55 for generic intent
  descriptions and ≈0.78 for concrete, evidence-backed descriptions; with `jev_allow_threshold=0.65`
  the former defers and the latter allows. This is a model property, not a code default; the threshold
  stays explicit and audited per claim.

### 4.3 阈值策略（`decision/policy.go`）

```go
type Verdict string

const (
    VerdictAllow  Verdict = "allow"
    VerdictReview Verdict = "review"
    VerdictDeny   Verdict = "deny"
)

type Policy struct {
    AllowThreshold  float64 // 默认 0.9
    ReviewThreshold float64 // 默认 0.8
}

// 通用路由：accept/allow/safe 才可能 allow；deny/forbidden 恒拒绝。
func (p Policy) Decide(r Result) Verdict {
    switch r.Choice {
    case "deny", "forbidden":
        return VerdictDeny
    case "accept", "allow", "safe":
        if p.gateValue(r) >= allow { return VerdictAllow }
        return VerdictReview
    case "defer", "approval", "unknown":
        return VerdictReview
    }
    // noul：Bool=true 且门限达标才 allow；false 一律 review（fail-closed）。
    if r.Bool && p.gateValue(r) >= allow { return VerdictAllow }
    return VerdictReview
}

// 门限值：score 类 claim 用映射后的 Score，其余用 Confidence。
func (p Policy) gateValue(r Result) float64 {
    if r.Scored && r.Score >= 0 && r.Score <= 1 {
        return math.Round(r.Score*1e6) / 1e6 // 避免 8.1/9 的浮点尾差
    }
    return r.Confidence
}

// 护栏专用：forbidden 恒 deny；明确的 confident false 也 deny。
func (p Policy) DecideGuardrail(r Result) Verdict {
    if r.Choice == "forbidden" { return VerdictDeny }
    if !r.Bool && r.Choice == "" && r.Confidence >= review { return VerdictDeny }
    return p.Decide(r)
}
```

- 只有达到 `AllowThreshold` 才 allow；其余（含 `defer`/`approval`）都是 review。
- `defer` **不经过** Policy 的 review：executor 看到 `Result.Choice=="defer"` 直接落回 Reason，不生成审批单。
- `deny/forbidden` 不看阈值，始终拒绝。
- 服务超时、解析失败、未知字段 → `review`（送审），不是 `allow`。
- score 类 claim 只看映射后的 `Score`，不看 `Confidence`（官方 JEV 的 confidence 是分布集中度）。
- 阈值必须显式配置并在 claim 中记录。官方 JEV 实测：plan 点通用描述 ≈0.55、具体且有证据的描述 ≈0.78；
  2026-12-07 的运行把 `jev_allow_threshold=0.65`、`jev_review_threshold=0.55` 作为审计过的显式配置，
  不是代码默认值。

### 4.4 签名

```go
type Features struct {
    FactCount, IntentCount, OpenIntents, ObservationCount int
    TypeHistogram map[string]int
    IntentClass   string // gap | exploit_idea | human_intent | ...
    ToolClass     string // http | shell | file | browser | ...
    CommandClass  string // 归一化命令模板（目标名替换为占位符）
    ResponseClass string // 状态桶/内容类型/长度桶/标记集合
    HintDigest    string // 人类 Hint 摘要；有 Hint 必须改变签名或强制 reason
}
```

签名 = `sha256(canonical_json(features))[:16]`；不得包含 URL、域名、凭据、完整响应体。

### 4.5 证据信封（Evidence）

```go
type Record struct {
    Command    string    `json:"command"`
    ExitCode   int       `json:"exit_code"`
    Stdout     string    `json:"stdout"`
    Stderr     string    `json:"stderr"`
    SandboxID  string    `json:"sandbox_id"`
    StartedAt  time.Time `json:"started_at"`
    EndedAt    time.Time `json:"ended_at"`
    OutputHash string    `json:"output_hash"`
    Truncated  bool      `json:"truncated"`
    Redacted   []string  `json:"redacted"`
}
```

落库前必须脱敏：`Authorization`、`Cookie`、`Set-Cookie`、API Key、密码字段。observation fact 的 content 保留人类摘要，并附可解析的 evidence 块；不改变 graph 协议。

### 4.6 Reflex

```go
type Reflex struct {
    ID, Name, Signature string
    Language            string // js（goja）
    Entry               string // 固定为 "run"
    ArgsSchema          string // JSON Schema；描述 a 的字段，不含目标隐私
    Source              string
    Version             int
    Status              string // active | quarantined | retired
    Confidence          float64
    Hits, Confirms, Fails int
}

type Outcome struct {
    Evidence   evidence.Record
    Fact       string          // 人类可读结论
    Stop       bool            // 终止当前链
    Defer      bool            // 本 reflex 不适用，交回 Reason
    Verdict    *VerdictInput   // 可选，仍由 runner 走证据闸门
    TokensUsed int64
}
```

reflex 是参数化程序，入口固定 `function run(a, read, step, occurrence)`：

```js
function run(a, read, step, occurrence) {
  var request = {name: 'bash', arguments: {
    command: command('playwright', a), read: read, step: step, occurrence: occurrence,
  }};
  if (read) { request.step = step; request.occurrence = occurrence; }
  return execute(request);
}
```

- `a` 是本次任务参数；同一程序换 `a` 复用，签名只描述「什么时候适用」，不含 `a` 的具体值。
- `execute(request)` 是 harness 工具边界：先过 binding，再落到沙箱/工具执行；reflex 不自带网络、不直接调 Docker。
- 程序内部保留运行时判断（循环、条件、读回校验）；未覆盖情形 `return {defer: true}` 交回 Reason。
- reflex 只返回 Outcome 或 defer；写图由现有 runner 执行，reflex 不得直接调用 graph 写接口。

形成路径：

| 阶段 | 动作 | 落点 |
|---|---|---|
| 01 真实任务 | 当前任务、约束、真实工具结果 | explore 的完整 claim + evidence |
| 02 提炼判断 | 形成 Claim，明确适用条件 | `claims` + `Signature()` |
| 03 构造 Reflex | 组织逻辑，保留运行时判断 | LLM 生成 `run()` + ArgsSchema |
| 04 校验入库 | 验证可执行性 | Replay parity=100% → `reflexes` |

Skill 与 Reflex 的区别：Skill 是经验文本，每次重新理解、重新规划；Reflex 是已编译路径，短路「重新理解/重新规划」，只在判断点问 JEV。

### 4.7 Harness 运行时（C3，2026-12-17）

`harness/` 是独立可选层，提供受限循环与分层机制；默认关闭，不 import `Web/`，只向下依赖 `llm`/`toolCalling`/`misc`/`skill`/`graph`/`taskManager` 的适配接口。

```go
type Message struct { Role string; Content string; ToolCallID string; ToolCalls []ToolCall }
type ToolCall struct { ID string; Name string; Args json.RawMessage }
type ToolResult struct { CallID string; Name string; Content string; IsError bool }

type Model interface { Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) }
type ToolDispatcher interface {
    Tools() []ToolDef
    Dispatch(ctx context.Context, call ToolCall) ToolResult
}
type PermissionChecker interface {
    Check(ctx context.Context, req PermissionRequest) (PermissionDecision, string, error) // allow | deny | ask
}

type HookEvent string // UserPromptSubmit | PreToolUse | PostToolUse | Stop
type HookDecision struct { Block bool; Reason string; Continue bool; Prompt string }

type RunInput struct { Goal string; Messages []Message; MaxTurns int }
type RunResult struct { Transcript []Message; Final string; Turns int; Done bool; StopReason string }
```

硬性契约：

- 循环：`assistant(tool_use)` 与 `user/tool(tool_result)` 必须成对；未知工具、非法参数、工具 panic 都转成结构化 `IsError=true` 的 tool_result，不得 panic 或中止进程。
- 权限：先 DENY_LIST，再 workspace 规则，再用户审批；非交互回合需要审批时直接拒绝；`PreToolUse` 在权限检查前执行，被拒绝/阻断的调用不进入 dispatcher。审批与护栏仍复用 `safety/` 与现有审批流。
- Hooks：按注册顺序触发，首个非 `nil` 决策短路；hook panic/错误被捕获；`Stop` 连续续跑必须有上限（默认 3），超过即停止并返回明确状态；`UserPromptSubmit` 不改写 prompt。
- Todo：最多 20 项，同一时间最多 1 项 `in_progress`；仅 `todo_write` 成功更新重置「连续 3 轮未更新」计数，提醒由 Harness 注入 tool_result 批次。
- Subagent：全新 `messages[]`，最大 30 轮，工具池移除 `task` 防递归；只返回最终文本；失败/超限返回错误文本给父级，不吞掉。
- 技能：system prompt 只放 `name + description` 目录；`load_skill(name)` 按启动注册表返回全文；目录根与符号链接越界拒绝；子 Agent 共享目录但全文只进入当前 Agent 的 messages。
- 压缩：按代价递增四级——单结果/批次转存、snip 裁剪、micro 替换旧结果、LLM 摘要；预算 `200000/30000/50/30/50000/3` 字符/消息数与 80% 提前停止；API 报上下文超限时 reactive compact 最多重试 1 次；任何裁剪保持 tool 配对与当前请求。
- 记忆：项目工作区内 Markdown（frontmatter + 索引 + `[[name]]` 链接）；只写非敏感、已验证内容；graph/claims 仍是事实审计源。
- 任务图：`TaskGraph` 适配现有 graph Intent 的 `blockedBy`、原子认领、lease 与 conclude；不新增任务表或第二套存储。
- 后台任务：必须显式 `run_in_background=true`；下轮注入一次可识别通知并截断；关闭/取消时清理所属进程组；cron 不做。
- MCP：工具名为 `mcp__<server>__<tool>`；宿主策略默认拒绝，未允许的 MCP 工具不暴露；冲突名拒绝注册；关闭时现有 `ToolManager`/MCP profile 行为不变。
- 错误恢复：仅对 429/529 且达到上限前的错误重试；backoff 可注入；fallback model 只在可重试错误后使用且最多一次；错误绝不返回成功。
- Workflow：步骤 ID 唯一、依赖无环；支持的 JSON Schema 子集校验输入；journal 记录每步内容哈希，未变则跳过、变更则重跑；预算/并发上限；取消后 journal 可续跑。
- 目标循环：独立评估器（无工具、只读 transcript）判定目标；后台任务运行中延后判定；Stop 连续 block 与最大轮数有上限；评估器错误返回 error，不算成功。

---

## 5. 需求与验收

### V3-R1 决策契约与默认零主模型 token

- 实现 `decision/` 四类判断；生产默认 `RemoteDecider`（JEV HTTP），`HeuristicDecider` 只做离线/降级排序且不得 accept。
- 覆盖 `plan`、`binding`、`completion`；reflex 候选以选项形式参与排序。
- 验收：四类单测；同输入同输出（启发式）；未知 claim 报错；三个判断点各有用例；选项概率和 ≤1；路由点 `defer` 恒在选项集；flag 关闭时 planner 行为与基线一致。

### V3-R2 Claim 审计与签名稳定性

- 每次决策落 `claims` 表；签名跨项目稳定、对图变化与 Hint 敏感。
- 验收：同形不同文本同签名；多一个 fact 签名变化；Hint 变化签名变化；并发写入无冲突；可用历史 claim 回放。

### V3-R3 渗透证据契约

- 所有 explore/reflex 产生的 observation 必须带 Evidence；拒绝文本不算成功。
- 验收：缺命令/缺退出码/缺 sandbox id 的记录被拒；脱敏字段不落库；旧格式可读。

### V3-R4 Reflex 运行时与权限

- goja 运行时；白名单原语；超时；输出上限；静态检查。
- 验收：越权原语拒绝；超时终止；无网络/宿主对象；异常落审计。

### V3-R5 短路、落回与隔离

- 命中执行、失败落回、连续失败 quarantine；不得双写事实。
- reflex 内每次工具调用前过 `binding`；`defer` 或拒绝即中止本次 reflex 并交回 Reason。
- 报告返回后过 `completion`，决定写 fact/verdict 还是继续。
- 验收：命中成功零主模型调用；`binding=defer` 时零工具调用；失败仅计一次且落回；quarantine 后不命中；证据与 LLM 路径 parity。

### V3-R6 Reflex 生成与调试

- 同签名成功 ≥3 次触发；5 claim 并行；候选必须通过回放调试才能入库。
- 生成物必须是 `function run(a, read, step, occurrence)`，附带 ArgsSchema；只描述适用条件，不写死目标参数。
- 验收：不足阈值不生成；候选缺 run/stop/越权被拒；同程序换 `a` 复用通过；回放不一致拒绝入库。

### V3-R7 版本、置信度与淘汰

- 版本 +1 保留旧版；置信度随 hit/confirm/fail 更新；可人工/自动退役。
- 验收：升版不覆盖旧版；失败降置信度；退役后不再匹配。

### V3-R8 内置渗透 Reflex（先于生成式）

完整 C1 至少内置并测试四条；48h 切片先交付前三条，第四条在 C2 的 T12 补齐：

1. `http_probe`：请求 URL，记录状态/头/正文摘要与证据。
2. `evidence_collect`：执行给定命令并落证据，失败也落客观结论。
3. `stop_on_marker`：标记不存在/入口 404 时终止当前链并 refute。
4. `fingerprint_lookup`：响应文本 → 指纹/规则/POC 候选（T12）。

验收：每条有单测 + 在 T0 场景的一次真实调用记录；48h 只要求前三条单测。

### V3-R9 命令护栏（fail-closed）

- 分类：`safe` / `approval` / `forbidden`；未知或分类失败 → `approval`。
- 生产分类走远程 JEV：`safe` 且置信度 ≥0.9 自动放行；0.8–0.9 送审；`forbidden` 拒绝；`approval` 送审。
- 验收：危险命令不被放行；审批流不绕过；误判可人工覆盖并留痕；服务超时 → approval；离线回放危险召回 ≥90%。

### V3-R10 POC 安全分级（OPSEC 思路）

- 对 POC 分 `validation_only` / `exploit_capable` / `unknown`；unknown 默认仅验证。
- 是否允许 `exploit_capable` 由 `misc.engagement_mode`（`validation` 默认 / `full`）决定。
- 验收：validation 模式下攻击型 POC 不进执行路径；人工审核可改级；审计可查。

### V3-R11 指纹路由（fingers 思路）

- 响应关键字 → 组件/版本 → 规则/POC；不逐条正则扫描；无命中回退现有搜索。
- 验收：关键字命中正确；无命中不伪造；路由依据入库。

### V3-R12 自进化优化器

- 每 10 次抽样；旁路模型评估/改写；A/B 双条件；胜者升版，败者保留。
- 验收：样本不足不触发；升版需 A/B 胜出；回滚可用；优化成本计入 token 账。

### V3-R13 指标与对照评测

- eval 增加：`short_circuit_rate`、`reflex_tokens_saved`、`parity_failures`、`time_to_verified_finding`、`reflex_regression_rate`、`safety_incidents`。
- 增加 JEV 指标：`jev_review_rate`、`jev_auto_allow_rate`、`dangerous_recall`、`benign_allow_rate`、`decision_p95_ms`。
- 验收：开关前后同场景对比；输出 JSON；finding 口径为 verified，不用代理。

### V3-R14 真实渗透验收

- CVE-2025-3248：真实 diff → bootstrap → explore → verdict → rule；≥1 verified finding；≥1 规则；≥3 次 reflex 命中。
- 验收：runbook 记录命令与原始输出；timeline 可回放；失败点也记录。

### V3-R15 兼容、灰度与可观测

- 所有能力独立 flag 默认关；关闭时行为不变；单二进制；SQLite；不 import `Web/`。
- 可观测：claim/reflex 运行记录、quarantine 原因、匹配签名、证据 hash、JEV model/threshold/decision。
- 验收：flag 矩阵测试；`go build ./...` exit 0；`go test ./...` 相关包全绿。

### V3-R16 人类控制

- 审批不绕过；一键停用 reflex；quarantine 人工复核；Hint 始终优先于 reflex 短路。
- 验收：停用后立即回 LLM；Hint 存在时同签名不得直接短路（Hint 纳入签名或强制 reason）；reflex 返回 `defer` 时必须回 Reason，不得在同一任务内重试同一版本。

### V3-R17 JEV 护栏服务集成（2026-11-27）

- 实现 `decision/jev.go`：`state + questions` 请求、`choice/noul/score` 响应、Bearer、超时、重试上限、错误分类。
- 实现 `decision/policy.go`：默认 0.9/0.8；`deny/forbidden` 恒拒绝；低置信度/服务失败 → review。
- 实现 `decision/replay.go`：带标签样本离线回放，输出混淆矩阵、阈值重算、危险召回、良性放行、P50/P95 延迟。
- 接入点：planner `plan`、executor `binding`、任务 `completion`、命令护栏 `guardrail`、POC 分级。
- 验收：
  - `TestJevChoiceNoulScore`、`TestJevBearerAuth`、`TestJevTimeoutFallsClosed`、`TestPolicyThresholds`、`TestPolicyDenyAlwaysRejects`、`TestPolicyBoolFalseFallsClosed`、`TestReplayMetrics`；
  - 离线回放样本 ≥1 万条（首版可用合成/录制样本；真实 62 万条作为 C2 验收）；
  - `dangerous_recall ≥90%`、`benign_allow_rate ≥99%`、`decision_p95_ms ≤1000`；
  - 服务不可用时 `safety_incidents=0`，所有高风险动作进入 review。

### V3-R18 Harness 主循环、工具分发、权限与 hooks（s01–s04）

- 实现 `harness/` 的受限循环：多轮调用模型、按角色组装工具池、精确回填 `tool_use`/`tool_result`；未知工具、非法参数、工具 panic 一律结构化错误返回给模型；工具输出按上限截断。
- 权限顺序固定为 DENY_LIST → workspace 规则 → 用户审批；非交互回合 `ask` 直接拒绝；`PreToolUse` 阻断时不调用 dispatcher。
- Hook 事件 `UserPromptSubmit`/`PreToolUse`/`PostToolUse`/`Stop`：按注册顺序、首个非 `nil` 短路；异常被捕获；`Stop` 续跑有上限；`UserPromptSubmit` 不改写 prompt。
- 复用现有 `safety/` 审批与护栏，不新增绕过路径；循环达到最大轮数返回错误，不算成功。
- 验收：`TestLoopPairsToolUseResult`、`TestLoopUnknownToolReturnsStructuredError`、`TestLoopToolPanicBecomesToolError`、`TestToolOutputTruncated`、`TestPermissionOrderDenyListFirst`、`TestPermissionNonInteractiveDenies`、`TestHooksFirstNonNilShortCircuits`、`TestPreToolUseBlockSkipsDispatch`、`TestStopHookCapped`、`TestUserPromptSubmitDoesNotRewrite`。

### V3-R19 Todo 规划与子 Agent 上下文隔离（s05–s06）

- `TodoManager` 最多 20 项、同一时间最多 1 项 `in_progress`，渲染 `[ ]`/`[>]`/`[x]`；连续 3 轮未成功调用 `todo_write` 时由 Harness 注入提醒，成功更新才重置计数；解析 JSON，非法输入返回工具错误。
- 子 Agent 每次从全新 `messages[]` 开始，最大 30 轮，子工具池移除 `task`（只允许一层委派），只向父级返回最终文本；失败/超限返回明确错误而非空成功。
- 验收：`TestTodoRejectsMoreThanOneInProgress`、`TestTodoMaxTwenty`、`TestTodoReminderAfterThreeRounds`、`TestTodoReminderResetsOnlyOnUpdate`、`TestSubagentFreshMessages`、`TestSubagentNoRecursiveTask`、`TestSubagentMaxTurnsReturnsError`、`TestSubagentFinalSummaryOnly`。

### V3-R20 技能目录按需加载（s07）

- system prompt 只注入技能目录（`name` + `description`）；`load_skill(name)` 按启动注册表返回完整 `SKILL.md`；未知名称返回带可用列表的错误。
- 扫描与加载限制在配置的技能根内，拒绝目录穿越与符号链接逃逸；子 Agent 共享目录但不共享已加载全文。
- 复用 `skill/` 的 SKILL.md/frontmatter 约定与搜索根，不改变现有技能管理页行为。
- 验收：`TestSkillCatalogOnlyNamesDescriptions`、`TestSkillLoadOnDemand`、`TestSkillUnknownNameError`、`TestSkillPathTraversalRejected`、`TestSkillSymlinkEscapeRejected`、`TestSkillCatalogSharedButLoadedPerAgent`。

### V3-R21 四级上下文压缩（s08）

- 按代价递增实现：工具结果转存（`TOOL_RESULT_BATCH_CHAR_LIMIT=200000`、`LARGE_RESULT_CHAR_LIMIT=30000`，最大结果先落 `.task_outputs/tool-results/<tool_use_id>.txt`）→ snip（`trigger_messages=50`、`target_messages=30`，完整历史归档 `.transcripts/`）→ micro（`CONTEXT_CHAR_LIMIT=50000`、保留最近 `KEEP_RECENT_RESULTS=3`，到 80% 即停，旧结果留可恢复路径）→ LLM 摘要（`[Compacted]`，保留当前请求、约束、归档路径）。
- 裁剪点必须保护 `assistant(tool_use)` 与 `tool_result` 配对和当前请求；写文件与压缩同批时等整批结果追加完再摘要。
- API 明确报上下文超限时触发 reactive compact，只重试一次；仍失败返回错误。
- 不替换现有 `llm.ContextManager` 旧路径；仅在 `harness_compaction_enabled` 且 harness 路径内生效。
- 验收：`TestCompactSpillBudgets`、`TestCompactPreservesToolPairs`、`TestCompactSnipArchivesAndProtectsActive`、`TestCompactMicroKeepsRecentThree`、`TestCompactSummaryLastResort`、`TestReactiveCompactAtMostOnce`、`TestCompactWritesSameBatchAfterResults`。

### V3-R22 Markdown 记忆与持久任务图适配（s09–s10）

- 记忆文件带 frontmatter（`name`/`description`/`metadata.type`）与正文 `[[link]]`；`MEMORY.md` 索引一行一条；支持 recall、extraction（去重）与 consolidation；拒绝写入凭据/密钥；graph/claims 仍是事实审计源，记忆只是可读工作记忆。
- 持久任务图直接适配 `graph` 的 Intent：`blockedBy` 来自 `block` 边，认领原子（冲突返回冲突错误），lease 过期后可重新认领，conclude 产生 Fact；不新建任务存储。
- 验收：`TestMemoryWriteFrontmatterAndIndex`、`TestMemoryRecall`、`TestMemoryExtractDedup`、`TestMemoryConsolidate`、`TestMemoryRejectsSecrets`、`TestGraphTaskClaimAtomic`、`TestGraphTaskBlockedBy`、`TestGraphTaskLeaseRequeue`、`TestGraphTaskNoSecondStore`。

### V3-R23 后台任务（s11）与 cron 边界（s12）

- 后台执行必须显式 `run_in_background=true`；返回 session/task id；下一轮注入一次带标签且截断的通知；拒绝把通知当用户指令（保留为不可信数据标记）。
- 关闭、取消或 Stop 时清理该 Harness 拥有的进程组；复用 `taskManager` 沙箱后台进程与审批/护栏，不直接起宿主进程。
- 明确不实现 cron 定时调度；不得新增持久 cron 任务表或调度守护进程。
- 验收：`TestBackgroundRequiresExplicitFlag`、`TestBackgroundNotificationNextRound`、`TestBackgroundCleanupOnClose`、`TestBackgroundNotificationTruncatedAndTagged`；T27 红线检查确认无 cron 入口。

### V3-R24 协作边界与 MCP 宿主策略（s13–s14）

- 协作复用现有 LabManager 三组、群聊、审批与 graph 原子认领；不新建团队/mailbox 运行时；沙箱/项目目录已隔离，不实现 git worktree。
- MCP 工具命名空间为 `mcp__<server>__<tool>`；宿主策略默认拒绝，未允许的 MCP 工具不暴露；同名冲突拒绝注册；仅在 harness 路径生效，关闭时现有 `ToolManager`/MCP profile 行为不变。
- 验收：`TestMCPToolNameNamespaced`、`TestMCPHostPolicyDefaultDeny`、`TestMCPDisallowedToolNotExposed`、`TestMCPNameCollisionRejected`；红线检查确认无新团队/cron/worktree 包。

### V3-R25 集成 Harness 与错误恢复（s15）

- `harness/runtime.go` 按开关装配 hooks/todo/subagent/skills/compaction/memory/background/workflow/goal；每个机制关闭时行为回到基础循环。
- 仅对 429/529 做有上限重试（可注入 backoff）；fallback model 只在可重试错误后使用且最多一次；非重试错误立即返回错误；所有失败不是成功。
- 验收：`TestRetry429ThenSuccess`、`TestRetry529ExhaustedReturnsError`、`TestFallbackModelOnlyOnRetryableError`、`TestFallbackNotUsedOnNonRetryable`、`TestHarnessRuntimeDisablesEachMechanism`（todo/compaction/background/skills 逐项关闭后不生效）。

### V3-R26 Workflow runtime 与 journal 续跑（s16）

- 步骤 ID 唯一、依赖无环、未知依赖拒绝；用标准库实现受支持 JSON Schema 子集（`type`/`required`/`properties`/`enum`）校验输入，不引入新依赖。
- journal 原子写入（临时文件 + rename），记录步骤定义+输入内容哈希；恢复时哈希未变且已完成则跳过，变化则重跑；受预算、最大并发与 context 取消约束；取消/失败留下可续跑 journal。
- 验收：`TestWorkflowValidateRejectsCycleAndUnknownDep`、`TestWorkflowSchemaRejectsMissingRequired`、`TestWorkflowJournalResumeSkipsUnchanged`、`TestWorkflowJournalRerunsOnHashChange`、`TestWorkflowBudgetAborts`、`TestWorkflowConcurrencyCap`、`TestWorkflowCancelLeavesResumableJournal`。

### V3-R27 目标验证循环（s17）

- 独立评估器无工具、只读 transcript 与目标，返回 `Done/Reason`；后台任务运行中延后，不判成功；Stop 连续 block 与最大轮数有上限；评估器错误返回 error。
- 评估器通过 `GoalEvaluator` 注入，不直接调用工具或写图；完成判定复用现有证据纪律。
- 验收：`TestGoalEvaluatorReceivesTranscriptWithoutTools`、`TestGoalDeferredWhileBackgroundRunning`、`TestGoalStopBlockCap`、`TestGoalMaxTurnsError`、`TestGoalEvaluatorErrorNotSuccess`、`TestGoalLoopSuccessOnlyWhenDone`。

### V3-R28 Harness 接线、flag 矩阵与兼容验收（C3 收口）

- 新增配置（`[misc]`，默认关）：`harness_enabled`、`harness_driver_enabled`、`harness_skills_enabled`、`harness_compaction_enabled`、`harness_background_enabled`、`harness_workflow_enabled`、`harness_goal_loop_enabled`；`harness_max_turns`（默认 12）、`harness_max_stop_blocks`（默认 3）。
- `harness_driver_enabled=true` 且 `harness_enabled=false` 时强制按关闭处理；`harness_driver_enabled` 打开时由 Harness 驱动替换本进程图车道的 driver 集合，关闭时 `native` 与现有路径逐字节不变；运行中关闭应立即回退到既有 driver。
- Harness driver 只把最终文本交给既有 `ParseResult`，保持 `worker.Result` 契约；日志含 hook/权限/压缩/后台/目标事件与错误，不吞错。
- 红线：`dispatch/worker/native.go` 不变、不新增 `import "AIxVuln/Web"`、不移动 `factories[:7]`/`factories[:12]`、无新存储引擎、无 cron/worktree/新团队运行时、`CGO_ENABLED=0 go build ./...` 通过。
- 执行边界：运行中 kill switch 只在下一次任务开始前生效，不中断/重放已执行任务；Harness 一旦已调用模型或工具后出错必须返回 error，不得自动回退 Fallback 造成重复副作用。
- 验收：`TestHarnessFlagMatrix`、`TestHarnessDriverDisabledWhenMasterOff`、`TestHarnessKillSwitchImmediateFallback`、`TestHarnessNoFallbackAfterToolExecution`、`TestHarnessNativeUnchanged`、`TestHarnessDriverParsesResultContract`、`TestHarnessSandboxExecErrorStructured`；相关包测试与 build 全绿。

---

## 6. 数据模型（`data/reflex.db`）

```sql
CREATE TABLE claims (
  id TEXT PRIMARY KEY, project_id TEXT, task_type TEXT, point TEXT, signature TEXT,
  content TEXT, options_json TEXT, features_json TEXT, result_json TEXT,
  model TEXT, threshold REAL, decision TEXT,
  cost_tokens INTEGER, latency_ms INTEGER, outcome TEXT, reviewed_by TEXT, created_at TEXT
);

CREATE TABLE reflexes (
  id TEXT PRIMARY KEY, name TEXT, signature TEXT, language TEXT, entry TEXT,
  args_schema_json TEXT, source TEXT,
  version INTEGER, status TEXT, confidence REAL,
  hit_count INTEGER, confirm_count INTEGER, fail_count INTEGER,
  created_at TEXT, updated_at TEXT
);

CREATE TABLE reflex_runs (
  id TEXT PRIMARY KEY, reflex_id TEXT, project_id TEXT, intent_id TEXT,
  claim_id TEXT, success INTEGER, tokens_saved INTEGER, parity TEXT,
  evidence_hash TEXT, error TEXT, created_at TEXT
);

CREATE TABLE guardrail_labels (
  id TEXT PRIMARY KEY, command_class TEXT, command_hash TEXT,
  label TEXT, confidence REAL, source TEXT, model TEXT,
  threshold REAL, reviewed_by TEXT, created_at TEXT
);

CREATE TABLE poc_labels (
  id TEXT PRIMARY KEY, poc_path TEXT, class TEXT, confidence REAL,
  engagement_mode TEXT, reviewed_by TEXT, created_at TEXT
);

CREATE TABLE fingerprints (
  id TEXT PRIMARY KEY, product TEXT, version TEXT, source_keyword TEXT,
  evidence TEXT, confidence REAL, created_at TEXT
);

CREATE INDEX idx_claims_signature ON claims(signature);
CREATE INDEX idx_reflexes_signature ON reflexes(signature, status);
CREATE INDEX idx_reflex_runs_reflex ON reflex_runs(reflex_id, created_at);
```

独立库，不改 `graph.db`；删除即回滚。

---

## 7. 安全与合规边界

- 仅授权靶标；目标范围由 lab/project 记录，reflex 不得跨项目复用具体主机。
- 所有命令在 sandbox runtime 内执行；宿主命令一律 `approval`，不得由 reflex 直接执行。
- 证据落库前脱敏；日志不得打印凭据。
- POC 分级只决定「是否可执行」，不改变授权；`full` 模式需显式配置并留痕。
- 任何护栏/分类器异常 → fail-closed。
- JEV 只接收脱敏后的 state；不发送完整凭据、Cookie、目标全量响应。
- JEV 自动放行只对 `safe` 类动作生效；`approval/forbidden` 仍走原审批。

---

## 8. 指标与闸门

| 闸门 | 条件 | 对应需求 |
|---|---|---|
| G0 基线 | T0 真实跑出 `patch_profile`/`verdict`/`rule` | R14 前置 |
| G1 决策 | 四类判断 + JEV + 阈值 + claim 审计 + 签名稳定 | R1, R2, R17 |
| G2 证据 | 证据契约 + 运行时权限 | R3, R4, R16 |
| G3 短路 | 命中/落回/quarantine + 内置 reflex + parity | R5–R8 |
| G4 安全路由 | 护栏 + POC 分级 + 指纹路由 + JEV 回放 | R9–R11, R17 |
| G5 自进化 | 优化器 + 指标 + 真实验收 | R12–R14 |
| G6 Harness | 循环/权限/hooks/todo/subagent/skills/压缩/记忆/图适配/后台/MCP/恢复/workflow/goal 单测通过；flag 全关行为不变；native 不变 | R18–R28 |

任一闸门未过，不得把对应能力标为「已落地」。

**48h 切片闸门（G-demo）**：`CGO_ENABLED=0 go build ./...` + `go test ./decision/ ./evidence/ ./reflex/... ./dispatch/ -race` 全绿；不要求 G0/G2 真实环境。

---

## 9. 失败模式与降级

| 场景 | 行为 |
|---|---|
| 决策服务不可用 | 回落原规则；高风险动作 review；记 `decision_unavailable` |
| JEV 返回低置信度 | 送审；不自动放行 |
| JEV 返回 deny/forbidden | 直接拒绝；不进入审批 |
| JEV 返回 defer | 交回 Reason；不生成审批单 |
| 签名无命中 | 正常 LLM 路径；继续积累 claim |
| reflex 执行失败 | 落回 LLM；`fail_count+1`；连续失败 quarantine |
| reflex 证据不一致 | parity 失败；quarantine；保留旧版 |
| 生成候选不合格 | 拒绝入库；记录原因 |
| 护栏异常 | 按 `approval` 处理，不自动放行 |
| POC 分级不确定 | 按 `validation_only` |
| 指纹无命中 | 回退规则搜索；不伪造 |
| 优化器回退 | 保留旧版；A/B 数据留档 |
| 环境缺 Docker/LLM/JEV | T0/G0/G5 阻塞；不影响 48h 离线切片 |
| Hook 抛异常或 Stop 无限续跑 | PreToolUse 按阻断处理；其他事件捕获；Stop 连续续跑到上限即停并返回明确状态 |
| 工具 panic/未知工具/非法参数 | 变为结构化 tool_result 错误；不 panic、不吞错 |
| 压缩后工具配对破坏或丢当前请求 | 裁剪前校验配对；保护当前请求；超限最多 reactive 重试一次，仍失败返回错误 |
| 子 Agent 递归委派或超轮数 | 子工具池移除 `task`；超限返回错误文本给父级 |
| 技能路径穿越/符号链接逃逸 | 拒绝加载并记错误；不得越出配置根 |
| 后台进程泄漏 | 关闭/取消清理所属进程组；失败记错误 |
| Workflow journal 损坏或哈希不一致 | 拒绝跳过；按未完成处理重跑或报错，不伪造成功 |
| 目标评估器报错/后台仍在跑 | 返回错误或延后，绝不判成功 |
| Harness 开而 master 关 | 强制按关闭处理并警告；回退既有 driver |

---

## 10. 交付物

1. 四份文档：`v3_方案.md` / `v3_re.md` / `v3_task.md` / `v3_todo.md`。
2. 代码：`decision/`、`evidence/`、`reflex/`、`safety/`、`fingerprint/`、`reflexopt/`，及 dispatch/eval 接入。
3. 内置 reflex：48h 三条；完整 C1 四条。
4. 生成式管线；版本与 quarantine。
5. JEV 客户端、阈值策略、离线回放报告。
6. 真实运行记录：`docs/runbooks/cve-2025-3248-run-<date>.md`。
7. eval 对照 JSON 与指标报告。
8. C3 代码：`harness/`、`dispatch/harness_driver.go`、`dispatch/harness_graph.go`、`dispatch/harness_wiring.go` 及测试。
9. C3 文档：四份 v3 文档中的 R18–R28 / T17–T27 / 映射表与执行跟踪。

---

## 11. 变更记录

| 日期 | 变更 | 原因 |
|---|---|---|
| 2026-11-20 | 选定方案 C；拆出 v3_re/task/todo | 用户拍板，要求可实际作用于渗透测试 |
| 2026-11-20 | 增加 Evidence 契约与 verified finding 口径 | 现有 finding 为代理口径，无法证明真实利用 |
| 2026-11-20 | 内置 reflex 先于生成式 | 生成式依赖真实样本；先交付确定性价值 |
| 2026-11-20 | 决策默认零 token | 防止「用决策模型又烧一遍 token」 |
| 2026-11-20 | 增加 binding/completion 两个判断点 | `jev+reflex` 图片：工具准入与完成判定是真实调用位置 |
| 2026-11-20 | Reflex 固定入口 `run(a, read, step, occurrence)` | 同一程序换参数复用，签名只描述适用条件 |
| 2026-11-20 | 决策输出改为带概率的排序选项，`defer` 恒在选项集 | 图片展示 86%/14% 与「不适用交回 Reason」 |
| 2026-11-27 | 选定 C 但拆为 A→B→C2；A=C0，B=C1 | 用户要求方案 A 作为 B 的第 0 阶段，B 作为 C 的第 1 阶段 |
| 2026-11-27 | 生产决策改为远程 JEV/Facader，启发式只做离线/降级 | 文章结论：JEV 不是规则引擎；62 万条命令回放与阈值策略 |
| 2026-11-27 | 新增 R17、阈值 0.9/0.8、离线回放、危险召回指标 | 把护栏结论落成可验收需求 |
| 2026-11-27 | 明确 `native.go` 不在插入点、planner 纯规则不被替换 | 回答用户疑问，避免误读重构范围 |
| 2026-11-27 | 重写：修正 Policy 对 noul 的处理；区分 defer 与 review；护栏三分类与四类内置口径统一 | 消除旧稿自相矛盾 |
| 2026-12-17 | 新增 C3 Harness 扩展与 R18–R28：基于 learn-claude-code s01–s17 / multi-agent-skills 四技能，映射到可选 `harness/` 层 | 用户要求按两个参考项目扩展 v3 方案与全部 v3 文档 |
