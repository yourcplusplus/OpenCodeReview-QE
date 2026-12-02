# W6 Phase 1 A0/A1 — E/M/R/C 状态契约与恢复逻辑矩阵

> 状态：A0/A1 完成；A2（真实执行 + SIGKILL）与 P1-B（真实 Resume）未开始。
> 代码：`internal/agentreplay/state.go`、`internal/agentreplay/state_test.go`
> 报告：`eval-results/w6-phase1-p1a.json`
> 复现：`OCR_W6_PHASE1_P1A=1 go test ./internal/agentreplay -run 'TestW6Phase1P1A|TestObserveGroupStateRequiresResultRecord' -v -count=1`

## 1. 状态定义

| 状态 | 定义 | 可观测性 |
|---|---|---|
| **E** | 工具副作用已经发生（外部计数/文件 marker） | 只能由进程外观察；Session 文件不含 E |
| **M** | `ToolResult` 已 append 到进程内 `TaskRecord` | 只在进程存活时存在；kill 后不可作为恢复状态 |
| **W** | `ToolResult` 已进入 `bufio.Writer` 用户态 buffer，但尚未 Flush | 进程内状态；kill 后不可观察；**W 不等于 R** |
| **R** | `tool_call` **结果记录**已被新进程从 JSONL 读取 | 读文件可确认；记录必须含 result/ok |
| **C** | `review_item_done` / `review_item_failed` checkpoint 已被新进程读取 | `ResumeState` / manifest 可确认 |

关键修正：

- `tool_call` 记录是**结果**记录（字段包含 `tool_name`、`arguments`、`result`、`ok`），不是请求记录；
- 仍然要求 `ok != nil` 且 `result` 字段存在，才计为 R；只有 `tool_name/arguments` 的 request-shaped 记录不算；
- `kill -9` 不会清空内核 page cache；flush 后的 JSONL 通常能被新进程读取；没有 fsync 影响的是断电/内核崩溃，不是普通进程终止；
- `M` 不是崩溃恢复状态，不能在 kill 后观察。

R/C 保留细粒度：

```json
{
  "expected_results": 1,
  "persisted_results": 1,
  "missing_result_indices": [],
  "checkpoints": {"a.go": "done"}
}
```

C 的状态是 `absent | done | failed`，不是单一布尔值；多文件 Group 保留逐文件映射。

## 2. A0：Session Probe

`ObserveGroupState(path, group)` 从 JSONL 读取：

- `llm_response` 的 tool calls（期望结果数）；
- `tool_call` 结果记录（R）；
- `review_item_done` / `review_item_failed`（C）；
- 结果记录与调用的顺序/名称/参数匹配；
- `missing_result_indices` 报告缺失；
- `MemoryObservable=false`；`EffectCount=-1`（需外部提供）。

验证了：request-shaped `tool_call`（没有 `ok`/`result`）不会被计为 R。

## 3. A1：手工四象限

**证据等级：人工构造 Session。** 它只证明 `LoadReviewResumeState` / `ReusableItem` 面对指定输入的行为，不证明生产执行路径会自然产生这些状态。

| 状态 | persisted | checkpoint | Resume Item | ReusableItem | 结论 |
|---|---|---:|---:|---:|---|
| R1_C1 | 1/1 | done | true | true | 正常完成，Resume 可复用 |
| R1_C0 | 1/1 | absent | false | false | 结果存在但无 checkpoint，Resume 不会复用，Group 会重跑 |
| R0_C1 | 0/1 | done | true | true | **人工状态**：checkpoint/manifest 存在但结果缺失，Resume 仍会复用 |
| R0_C0 | 0/1 | absent | false | false | 无结果无 checkpoint，Group 重跑 |

发现：

- `ReusableItem` 的复用门槛是 **checkpoint + parent manifest**，不检查 Tool Result 是否齐全；
- 因此 R0_C1 下，恢复逻辑会信任 checkpoint 并复用，哪怕结果记录缺失；
- 但 R0_C1 在自然执行路径中是否可达尚未证明，A1 不能把它报告为生产故障；
- R1_C0 下 Resume 不会复用，Group 重跑是预期行为；是否造成重复副作用由 A2 的 E 计数判断。

## 4. A1 边界

- 人工构造 Session，不是真实执行后 SIGKILL；
- 没有外部副作用计数器；E 未在 A1 中测量；
- 只覆盖单文件 Group；多文件 checkpoint 细粒度已保留但未展开；
- 没有验证 `review_item_failed` 与 `review_item_done` 在 Resume 中的差异；当前实现按状态映射保留，后续 A2/B 再测。

## 5. 下一步

**A2：真实执行 + SIGKILL**

- 测试工具在产生 E 后写 marker；
- 控制器在 writer 之前 kill：期望 E=1、R=0；
- 控制器在结果 JSONL 可读、checkpoint 之前 kill：期望 R=1、C=0；
- 新进程读取 Session，观察 R/C/E 组合；
- 不通过生产代码 sleep/特殊分支构造边界；无可控边界时记录为测试能力缺口。

**P1-B：真实 Resume Spike**

- 验证 fake OpenAI endpoint + 测试 MCP 能否跑通真实 `ocr review --resume`；
- 若不能，降级到 session + reviewtask 级 Resume，并明确标注测试范围。

**Phase 2 仍未批准。**
