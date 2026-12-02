# W6 P1-B Stage 2A — Failed Item Resume 与非幂等副作用

> 状态：Gate 1 与 Stage 2A 核心实验通过；Phase 2 未批准。
> 代码：`internal/agentreplay/stage2a_gate1_test.go`
> 报告：`eval-results/w6-phase1-p1b-stage2a.json`
> 复现：`OCR_W6_STAGE2A_GATE1=1 go test ./internal/agentreplay -run TestW6Stage2AGate1 -v -count=1`

## 1. 实验结构

- 单文件 fixture repo；
- 临时 HOME + 自定义 provider 指向 loopback Fake OpenAI；
- 远程 Fake MCP（Streamable HTTP）暴露 `test_side_effect`，每次调用 E += 1；
- 真实 CLI `ocr review --max-tools 1`；
- Fake OpenAI 首次 main task 返回 `test_side_effect`，工具结果返回后再返回 `task_done FAILED`；
- 目标：工具副作用已发生，但 Item 走真实 `Fail` 路径，Session 正常关闭并写 manifest。

## 2. Gate 1：自然失败路径

| 指标 | 结果 |
|---|---|
| Fake OpenAI hits | 有（全部本地，无真实 API） |
| Fake MCP calls | **1** |
| Tool Result | persisted 1/1 |
| Review Item | `review_item_failed`：`main_task did not complete before stopping (round 1/2)` |
| Session | `session_end` + manifest，terminal **failed** |
| Resume admission | **通过**（新 Session `resumedFrom` 旧 ID） |

Gate 1 通过：失败来自真实 `task_done FAILED` / Fail 路径，不是手工伪造。

**Harness 修正**：早期版本用空响应制造失败，触发了 `llmloop` 的 `len(calls)==0` 重试路径（154 次 Fake OpenAI hits），不是预期的 grace/retry。改成 `task_done FAILED` 后，请求数降到 4：
`main_first=2, main_after_tool=2, non_mcp=0`，并有 **10 次**请求硬上限与 CLI 超时。

## 3. Stage 2A：Resume 重试与副作用

在 Gate 1 的 failed Session 上再次执行真实 CLI Resume：

- Fake OpenAI 先返回 `test_side_effect`；
- Fake MCP 第二次执行，E 从 1 变 **2**；
- Fake OpenAI 随后返回 `task_done`；
- Resume 后 Item checkpoint 变为 **done**。

| 指标 | 结果 |
|---|---|
| Resume admission | passed |
| Fake MCP calls after resume | **2** |
| Side-effect delta | **+1** |
| Resume checkpoint | done |
| Real API requests | **0** |
| LLM requests | **4**（`main_first=2, main_after_tool=2, non_mcp=0`） |
| Tool calls | **2**（等于 Fake MCP 调用数） |
| Request budget | **10**（超过即 fail；正常为 4） |

## 4. 结论

在**上游支持的 clean partial/failed resume** 路径中：

> failed Item 会重新进入 Agent 执行，并再次调用已经执行过的 Tool Call；Runtime 没有为这个合成非幂等工具提供跨进程去重保证。

但这**不是生产事故证据**：

- 工具是合成的非幂等测试工具；
- 没有出现重复用户可见 comments（本实验 comments 为空）；
- 只能证明当前 Runtime 没有替该工具保证 exactly-once/幂等；
- 真实 MCP 是否重复副作用，取决于具体工具的幂等性和业务语义。

## 5. 边界

- Fixture repo、单文件、`--max-tools 1` 强制失败；
- Fake OpenAI 固定响应，不代表真实模型行为；
- 早期 154 hits 是空响应循环的 Harness 缺陷，已修正；当前 4 hits 才符合预期执行路径；
- Resume 使用 fake provider；manifest/输入身份是 fake 运行，但走真实 CLI/applyResume 路径；
- Crash Recovery 仍然不支持（中断 Session 无 manifest）；
- Fake MCP 计数在 Controller 进程内存中；本实验没有 OCR SIGKILL，所以不存在计数进程一起消失的问题；
- 没有验证真实业务评论/外部评论系统的重复提交。

## 6. 下一步决策

Phase 2 仍未批准。现在有三条可选：

1. **停止**：把结论定位为“失败项重试会重复执行非幂等工具；Runtime 不提供跨进程去重”，保留 Harness；
2. **Capability Model（P1-C）**：给工具声明 idempotent / queryable / unknown，决定 retry 策略；
3. **最小 Phase 2 修复**：只对 `unknown` 副作用工具做保守重试/禁止自动重试，或引入幂等键；需另行批准。

在没有用户可见评论重复或真实 MCP 证据前，不把 E=2 写成生产 Bug。
