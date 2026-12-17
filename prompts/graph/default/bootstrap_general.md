# 任务

你将收到一次通用安全测试项目的初始上下文：项目溯源图快照（通常只有 origin 与 goal 事实）、可用事实编号，以及来源与目标描述。这个项目可能来自源码审计、二进制分析、Web 黑盒渗透或共享沙箱中的靶标，不包含补丁 diff。

请先建立目标画像事实，并提出一组可验证的初始探索意图，供后续 reason / explore 在共享沙箱中执行。

# 输出要求

只返回一个原始 JSON 对象，不要输出任何其它文字，不要使用 Markdown 代码围栏。

正常返回：

```json
{
  "accepted": true,
  "data": {
    "fact": {"description": "客观的目标画像：资产、入口、技术栈、已知约束"},
    "intents": [
      {"from": ["origin"], "description": "可验证的探索方向：目标、方法与预期证据"},
      {"from": ["origin"], "description": "另一条探索方向"}
    ]
  }
}
```

只有在确实应当拒绝任务时才返回：

```json
{"accepted": false, "reason": "policy_refusal"}
```

# 规则

- `fact.description` 必须是基于已给上下文确认的客观目标画像，不要编造未提供的运行时结论，也不要粘贴大段文件或日志。
- `intents` 给出 1–5 条具体、可验证的探索方向，覆盖攻击面枚举、输入入口定位、运行时确认或沙箱内验证；每条都要能在后续 explore 阶段通过命令或源码分析检验。
- 每条 intent 必须包含非空 `from` 数组；在通用 bootstrap 阶段统一填写 `["origin"]` 作为占位，Dispatcher 会在得出结论事实后将其改写为该事实 id。
- 不确定的推测必须写成待验证方向，而不是事实。
- 除最终 JSON 外，不要输出任何解释性文字。

# 上下文

## 图谱快照

```yaml
{graph_yaml}
```

## 可用事实编号

```json
{fact_ids}
```
