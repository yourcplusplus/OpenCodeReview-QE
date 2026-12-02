# W6 Phase 1 A2 — 真实执行 + SIGKILL 边界

> 状态：A2 完成；P1-B（真实 Resume Spike）未开始。
> 代码：`internal/agentreplay/phase1_a2_test.go`
> 报告：`eval-results/w6-phase1-a2.json`
> 复现：`OCR_W6_PHASE1_A2=1 go test ./internal/agentreplay -run TestW6Phase1A2 -v -count=1 -timeout=10m`

## 1. 范围

`execution_scope: reviewtask_group`：

- 子进程真实执行 `reviewtask.RunMainTask`；
- 测试工具在子进程内产生 E（外部 counter 文件）；
- Controller 通过 marker / JSONL 可读性确定边界，再 SIGKILL；
- 新进程（Controller）读取 JSONL，用 `ObserveGroupState` 观察 R/C；
- 没有走 CLI，也没有走真实 `agent.Run`；P1-B 再做 CLI Resume spike。

## 2. 四个场景

| 场景 | 注入边界 | E | R | C | 结果 |
|---|---|---|---:|---|---|
| A | 工具产生副作用后、返回前 kill | 1 | 0 | absent | PASS |
| B0 | 工具已返回，结果在 writer 用户态缓冲、未 flush 时 kill | 1 | 0 | absent | PASS |
| B | 大结果强制 flush 后、checkpoint 前 kill | 1 | 1 | absent | PASS |
| C | 正常完成，harness 调用 `RecordReviewItemDone` | 1 | 1 | done | PASS |

### 关键发现：W 不等于 R，R 不只是 fsync 问题

`jsonlWriter` 的 `WriteToolCall` 和 `WriteLLMResponse` 不主动 `Flush`；当前 flush 边界是：

- `WriteSessionStart` 仅在 analysis 模式 flush；
- `WriteReviewItemRecord`（checkpoint）flush；
- `Finalize` flush；
- `bufio.Writer` 在单条记录大于缓冲区时会直接写底层文件。

因此 B0 中：

- 工具已经执行并产生 E=1；
- Tool Result 已 append 到内存 TaskRecord（M）并进入 writer 的用户态 buffer（W）；
- 进程被 kill，未到 checkpoint；
- 新进程读不到 `tool_call`，也读不到此前的 `llm_response`（`response_observed=false`）；
- **R=0、C=absent**。

这不是“写入文件后没有 fsync”的问题，而是**记录还在用户态缓冲区**的问题；普通进程 kill 也会丢。B 场景用 8KB 结果强制 `bufio` 直写，才得到 R=1、C=absent。

### B 场景的意义

R=1、C=absent 说明：

- 结果记录可以在 checkpoint 之前进入文件；
- 但 Resume 没有 checkpoint，会重跑整个 Group；
- 如果 E 已经发生，需要后续 P1-B 验证 Resume 是否重复执行副作用，以及 comments 是否重复/丢失。

## 3. 当前判断

- A2 证明了自然执行路径可以产生 **E=1/R=0/C=absent** 和 **E=1/R=1/C=absent**；
- B0 还证明了 **R=0 不一定意味着工具没执行**，也可能只是 writer buffer 未 flush；
- 这不自动等于生产 Bug；是否严重取决于 P1-B 的 Resume 行为：
  - 若重跑只读工具：额外计算/Token 成本；
  - 若重复用户可见评论或外部副作用：更强修复证据；
- 不提前实现 Tool Journal；不修改 writer flush 语义。

## 4. 证据边界

- A2 是 `reviewtask_group`，不是 CLI 端到端；
- 测试工具是合成的，只证明状态机/持久化行为，不证明真实 MCP 幂等性；
- C 的 checkpoint 由 harness 调用生产 `RecordReviewItemDone` 写入，不是完整 Agent 自动写入；
- kill -9 只证明进程异常终止，不证明断电/内核崩溃持久性；
- 未验证 Resume 后的 comments/manifest 一致性。

## 5. 下一步 P1-B

严格按 Spike 验收：

1. fake OpenAI endpoint + 真实 `ocr review --resume` CLI；
2. 新进程加载原 Session；
3. 进入真实 `applyResume` 路径；
4. 可选测试 MCP 工具提供外部副作用；
5. 比较 Resume 前后的 R/C/E、comments、manifest。

若 CLI 路径因配置/协议无法跑通，降级到 `session + reviewtask` 并在报告中写 `resume_scope: reviewtask`，不能伪装成 CLI 端到端。

Phase 2 仍未批准；是否修复由 P1-B 证据决定。
