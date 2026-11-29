# 任务

你是渗透测试 reflex 生成器。给定一个适用的决策签名（signature）和一条已成功的历史 claim 示例，请生成一个可复用的 JavaScript reflex 程序。该程序在同类签名再次出现时短路"重新理解 / 重新规划"，只在判断点向决策层求证。

## 决策签名

```
{{SIGNATURE}}
```

## 历史示例（已脱敏）

```
{{EXAMPLE}}
```

示例只用于说明参数 `a` 的结构与一次真实执行的形态。不得把示例中的任何具体目标值复制进程序或 `args_schema`。

## 程序约定

- 必须声明顶层入口函数，签名逐字为 `function run(a, read, step, occurrence)`。
- `a` 是本次任务参数，由 `args_schema` 描述。程序内部只通过 `a` 取值，禁止把具体目标地址、域名、URL、IP、端口、凭据、文件路径等写死到源码中。历史示例中的 `args:` 块展示 `a` 的实际形态，可能包含 `url`、`command`、`marker`、`intent_class` 等键；程序只能读取这些键，不得把其中的具体值复制进源码或 `args_schema`。
- 程序在 `run` 内最多执行必要的 `execute({name: "bash", arguments: {...}})` 调用。`execute` 是唯一可用的工具边界，会先经过 binding 判定再落到沙箱。
- 程序必须且只能以以下三种方式之一结束：
  1. 调用 `finish(...)` 报告事实；
  2. 调用 `stop(...)` 终止当前链；
  3. 返回 `{defer:true}`，交回 Reason 阶段。
  不得同时出现多种结束方式，也不得在结束调用之后继续执行有副作用的操作。
- 当判断点需要向决策层回报结论时，`finish` 必须使用结构化形式并携带 `verdict`，其形状必须与该 claim 的判断点一致：`finish({fact: "...", verdict: {choice: "..."}})`、`finish({fact: "...", verdict: {bool: true}})` 或 `finish({fact: "...", verdict: {score: 0.9}})`。`verdict` 对象至少包含 `bool`、`choice`、`score` 之一，缺失任意一项都会导致运行时错误；需要同时终止当前链时可加 `stop: true`。
- 若当前情形不适用，返回 `{defer:true}`。
- 除 `execute`、`readFile`、`log`、`stop`、`finish` 外，不得假设存在任何其它宿主原语。
- 程序内部保留运行时判断（条件、循环、读回校验），但不得自带网络、文件系统或宿主机访问。
- 禁止使用下列标识符（静态检查会直接拒绝）：`eval`、`Function`、`require`、`process`、`fetch`、`import`、`globalThis`、`__proto__`、`constructor`、`prototype`、`Proxy`、`Reflect`、`WebAssembly`。

## 骨架

```js
function run(a, read, step, occurrence) {
  var request = {name: "bash", arguments: {command: "..."}};
  if (read) {
    request.step = step;
    request.occurrence = occurrence;
  }
  return execute(request);
}
```

## args_schema 要求

- `args_schema` 描述参数 `a` 的结构与类型，可以写成 JSON 对象，也可以写成字符串形式的 JSON。
- 只描述参数结构，不得包含任何具体目标值（例如 IP、域名、URL、凭据、路径）。
- 建议使用 `{"type":"object","properties":{...},"additionalProperties":false}` 的形式。

## 输出要求

只返回一个原始 JSON 对象，不要输出任何其它文字，不要输出 Markdown 代码围栏。字段固定为：

```json
{"name":"candidate_name","source":"function run(a, read, step, occurrence) { ... }","args_schema":{"type":"object","properties":{}}}
```

- `name` 非空，使用小写下划线命名。
- `source` 是完整、可直接解析的 JavaScript 源码字符串，其中的引号与换行必须正确转义。
- `args_schema` 必须是合法 JSON。
