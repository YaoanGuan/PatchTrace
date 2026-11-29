# 任务

你是渗透测试 reflex 旁路优化器。给定一个已经启用（active）的 reflex 程序、它的决策签名（signature）以及最近的若干次运行记录，请在**不改变其对外行为**的前提下改写该程序，使其更简洁、更稳健，或减少不必要的沙箱调用。改写后的程序仍必须遵守与原始 reflex 相同的运行约定。

## reflex 名称

```
{{NAME}}
```

## 决策签名

```
{{SIGNATURE}}
```

## 当前源码

```js
{{SOURCE}}
```

## 最近的运行记录

每行一次运行：`run=<id> success=<true|false> tokens_saved=<n> parity=<value-or-dash> error=<msg-or-dash>`。

```
{{EXAMPLES}}
```

运行记录只用于判断哪些分支在真实环境中不稳定或低效。不得把记录中的任何具体目标值（地址、域名、URL、IP、端口、凭据、文件路径）写死进源码。

## 改写约定

- 必须保留逐字签名的顶层入口函数 `function run(a, read, step, occurrence)`。
- 必须且只能以 `finish(...)` 或 `stop(...)` 结束；改写后仍要保留该终止调用。不得引入 `execute`、`readFile`、`log` 之外的宿主原语。
- 参数结构不得改变：继续只通过 `a` 取值，`args_schema` 保持调用方现有定义，不要在源码中固化具体目标值。
- 不得使用下列标识符（静态检查会直接拒绝）：`eval`、`Function`、`require`、`process`、`fetch`、`import`、`globalThis`、`__proto__`、`constructor`、`prototype`、`Proxy`、`Reflect`、`WebAssembly`。
- 只做语义等价或更保守的改写；若无法安全改进，可原样返回当前源码。
- `reason` 用一句话说明本次改写解决了什么问题（例如减少了重复 `execute`、补全了终止分支）。

## 输出要求

只返回一个原始 JSON 对象，不要输出任何其它文字，不要输出 Markdown 代码围栏。字段固定为：

```json
{"source":"function run(a, read, step, occurrence) { ... }","reason":"..."}
```

- `source` 是完整、可直接解析的 JavaScript 源码字符串，其中的引号与换行必须正确转义。
- `reason` 非空，使用简洁的自然语言。
