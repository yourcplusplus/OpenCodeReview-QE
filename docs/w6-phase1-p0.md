# W6 Phase 1 P0 — Context Cancel 与 async code_comment drain

> 状态：诊断完成；未修改生产代码；未进入修复。
> 代码：`internal/agentreplay/phase1_p0_test.go`
> 报告：`eval-results/w6-phase1-p0.json`
> 复现：`OCR_W6_PHASE1_P0=1 go test ./internal/agentreplay -run TestW6Phase1P0 -v -count=1 -timeout=10m`

## 1. 目标

回答两个生命周期问题：

1. **工具执行中取消**：Provider 是否收到取消信号，`RunMainTask` 是否及时返回，是否有 goroutine 残留？
2. **async code_comment worker**：取消后 worker 是否仍在执行，`CollectPendingComments` 是否会被阻塞，取消是否传播到 re-location LLM？

这是故障诊断，不是修复；没有引入 Tool Journal，也没有改 `reviewtask`/`llmloop`。

## 2. 实验设计

### P0-A：工具执行中 Cancel

- 一个阻塞型 Provider：开始执行后等待 `ctx.Done()`，记录是否收到取消。
- fake LLM 返回该工具调用，然后 `RunMainTask` 在 goroutine 中执行。
- 在 Provider 已开始后 cancel context，等待 run 返回。
- 记录：Provider 是否观察取消、run 是否返回、错误、耗时、goroutine 前后差。

### P0-B：async code_comment worker drain

- fake LLM 返回 `code_comment`，评论的 `existing_code` 故意无法在 diff 中定位，触发 re-location。
- code_comment 走 async worker pool；re-location LLM 调用被 fake client 阻塞。
- 主任务在 task_done 后返回；此时 cancel context。
- 调用 `CollectPendingComments`（内部 `Await`），观察：
  - cancel 后是否立即返回；
  - worker 是否观察到 cancel；
  - release 后是否产生评论；
  - goroutine 是否残留。

## 3. 结果

### P0-A

| 指标 | 结果 |
|---|---|
| Provider 收到 cancel | **是** |
| RunMainTask 返回 | **是**（约 65ms；-race 约 268ms） |
| RunMainTask error | `context canceled` |
| Completed | false |
| goroutine delta | **0** |

结论：工具执行路径对 context cancel 是协作式响应的；没有发现取消后工具继续执行或 goroutine 残留。

### P0-B

| 指标 | 结果 |
|---|---|
| re-location 已开始 | 是 |
| 主任务在 cancel 前完成 | 是 |
| cancel 后 `CollectPendingComments` 阻塞 | **是** |
| worker 观察到 cancel | **否**（`context.WithoutCancel`） |
| release 后产生评论 | 1 |
| goroutine delta | **0** |
| await 额外耗时 | 约 102ms（fake client 固定阻塞；不代表真实 LLM 延迟） |

结论：**context cancel 不会传播到 async code_comment 的 re-location worker。** 主任务虽然已经完成，调用方在 drain worker 时仍要等待 worker 结束。当前实验里 worker 是有界阻塞（fake client 在 release 后立即返回），所以没有 goroutine 泄漏；但这说明：取消延迟的上界取决于 worker 使用的 LLM/client 超时，而不是调用方的 context。

这不是“已确认的生产 Bug”；它暴露的是一个需要 Phase 1 后续验证的生命周期边界：

- 如果真实 LLM 请求在 cancel 后长时间不返回，用户会看到 cancel 已触发但进程/任务仍在等待；
- 若 worker 有独立超时并有界 drain，这可能是可接受设计；
- 需要继续测 re-location 的真实超时、worker 并发上限、以及 cancel 后是否还会写入 comments/session。

## 4. 已知边界

- P0 使用 fake LLM/Provider，不是真实 Session 的故障注入；Phase 0 的真实 Group replay 仍作为基线。
- fake worker 固定阻塞 100ms，仅用于观察 drain 语义，不代表生产延迟。
- 未验证进程 kill -9、JSONL 持久化边界、checkpoint 边界；这些属于 P1。
- 未修改生产代码；若后续需要生产注入点，应单独提出变更和理由。

## 5. 下一步

按 Phase 1 排序继续：

1. **P1 — Tool Result / Checkpoint 边界**：结果已写/未写 × checkpoint 已写/未写矩阵；
2. **P1 — kill -9 + Resume**：子进程终止、保存 session、新进程恢复；
3. **P2 — Capability Model**：只在真实副作用工具盘点后分类，不用合成计数器宣称外部幂等性。

P0 不触发修复 Gate：目前只有一个“取消后 worker drain 可能延迟”的候选问题，尚未证明严重或用户可见；不提前实现 Tool Journal。
