# W6 — Agent Replay Phase 0（Messages-strict）

> 状态：Phase 0 已通过 3/3 Group；未进入 Fault Injection，未修改生产执行语义。
> 代码：`internal/agentreplay`
> 报告：`eval-results/w6-agent-replay.json`
> 复现：`OCR_W6_REPLAY=1 go test ./internal/agentreplay -run TestW6Phase0Replay -v -count=1 -timeout=20m`

## 1. 目标与边界

目标不是重写 Runtime，而是验证：**一个真实 Agent Group 的执行链能否用录制 Session 确定性还原。**

Phase 0 只做：

- 从 session JSONL 读取 `llm_request` / `llm_response` / `tool_call` / `review_item_done`；
- 用录制响应驱动 `reviewtask.RunMainTask`；
- 在真实 checkout 上使用生产只读 Provider；
- 比较 comments、tool results、stop reason、是否完成；
- 同一 Group 连续回放两次，比较语义结果。

**回放保真度：`messages_strict`。** 历史 Session 只保存 messages，没有保存 model 参数、temperature、max_tokens 和 tool definitions，因此：

- `historical_model_params_available = false`
- `historical_tool_defs_available = false`
- 当前 template 的 tool defs hash 单独记录
- 不能称为 full-request-strict replay

## 2. 实现

### 2.1 Request 关联

`RecordedClient` 用 `(filePath, taskType, request_no)` 定位历史响应，并严格校验：

- `llm.RequestMeta` 必须存在；
- 对应 request 必须有录制响应；
- 每条响应只能消费一次；
- replay request 的 messages 必须与录制 messages 逐字节一致；
- model 与响应记录的 model 必须一致；
- 任何不匹配立即返回 divergence，不静默跳过；
- 回放结束检查该 Group 的 main_task 响应是否全部消费。

**唯一性检查**：3 个 Session 中 `(filePath, taskType, request_no)` 唯一；但 `request_no` 是 TaskRecord 内的序号，不是全局 Run ID。未来如果把 replay 扩展到跨进程/恢复链，应额外加入 Session/epoch 标识。

### 2.2 Group 与 Round

一个 Session 的同一 Group 可能有多轮 review：

- 第一轮从 2 条初始 messages 开始；
- 每轮结束可能进入 `review_filter_task`；
- 下一轮 main_task 的录制初始 messages 已包含 confirmed-comments block。

Phase 0 支持 replay 多个 round，但要求轮间 filter 是 `approve_all_comments`；否则评论删除语义尚未实现，会显式失败而不是假装通过。

### 2.3 Token budget 与 grace round

baseline 的 token budget 是 **run 级聚合**，不是 group 级。单独 replay 一个 Group 时：

- 若原 Session 的 Group 进入过 grace round，replay 用“grace 前已消费 token - 1”作为 fixture budget，使 grace round 在同一个 request 进入；
- 这个 budget 是 **replay fixture**，不是生产预算建议；
- `tokens_used` 会大于 fixture budget，因为 grace round 本身继续消耗 token。

### 2.4 比较口径

严格比较：

- replay request messages vs recorded request messages；
- comments 的 path、content、start/end line、category、severity（排序后）；
- tool results 的 name、arguments、result、ok（按顺序）；
- completed、stop reason；
- 同一 Group 两次 replay 的上述语义结果；
- 当前注册表能否识别录制响应里的 tool names。

不比较：时间戳、duration、临时路径、session ID、随机 UUID。Tool Call ID 不被删除，它随 messages 一起参与逐字节比较，从而保证 call/result 关联结构一致。

## 3. 结果

| Case | Group 特征 | Rounds | Requests | Stop | Completed | Comments | Tool results | 结果 |
|---|---|---:|---:|---|---|---:|---:|---|
| uv-readonly-multifile | 3 文件、只读工具、token grace | 1 | 17 | token_budget | true | 1 | 27 | PASS |
| checkmate-failed-tool | 单文件、file_read 失败、2 轮 | 2 | 8 | none | true | 1 | 9 | PASS |
| cline-code-comment | 4 文件、code_comment、token budget 中断 | 1 | 12 | token_budget | false | 2 | 22 | PASS |

- 3/3 Group 的 request messages 100% 匹配；
- 无漏消费、无重复消费、无 unconsumed main_task response；
- comments 与 tool results 与录制 trace 完全一致；
- 两次 replay 结果一致；
- 录制响应中的 tool names 全部能被当前 registry 识别；
- 生产执行语义未修改。

`checkmate-failed-tool` 证明失败工具结果可以被还原；`cline-code-comment` 证明 code_comment 路径和 partial/token-budget 状态可以被还原；`uv-readonly-multifile` 证明多文件只读 Group 与 grace round 可以被还原。

## 4. Phase 0 结论

**PASS。** 当前 Agent 的 Group 执行链可以在 messages-strict 口径下确定性回放；可以进入 Phase 1 的 Cancel / Crash / Resume 故障注入。

但必须保留以下边界：

- 不是 full-request-strict；
- 不是端到端 `agent.Run` 回放，只是 Group 级；
- 不是进程崩溃/断电验证；
- 不是“发现生产 Bug”的结论；
- token budget fixture 是回放装置，不是历史运行环境的完整复现。

## 5. 下一步（需另行批准）

Phase 1 才做故障注入：

- Context cancel：进程存活，工具收到取消；
- Process crash：子进程 kill -9，新进程 resume；
- Result write failure：部分持久化；
- Async worker 在取消后是否 drain/残留；
- 副作用工具 capability model（idempotent/queryable/unknown）。

Phase 1 的验收不是“测试通过”，而是明确每个故障点的实际状态、恢复动作、丢失/重复/残留和重跑成本。修复只有在确认真实问题后才进入 Phase 2。
